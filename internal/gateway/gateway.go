// Package gateway is the network of a sandbox. The sentry's eth0 is a Unix
// socket that ends here, in a userspace TCP/IP stack: the gateway accepts each
// connection as if it were the destination, applies the policy, then dials out
// from the Job. The sandbox never owns a host socket, so nothing it does as
// root (routes, iptables, raw packets) goes around the policy.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// The addresses of every sandbox (gvisor/patches/0002). They can all be the
// same because each sandbox has its own link and its own Gateway.
var (
	Guest = netip.MustParseAddr("192.0.2.2")
	Gate  = netip.MustParseAddr("192.0.2.1")
)

const (
	nic        = 1
	crowd      = 64   // from here on, connections get small buffers
	maxConns   = 1024 // TCP connections and UDP flows of one sandbox
	maxAskers  = 1024 // sockets of one sandbox that ask the DNS
	maxQueries = 64   // DNS queries at once
	udpIdle    = 60 * time.Second
)

// Gateway is the network of one sandbox.
type Gateway struct {
	stack    *stack.Stack
	listener *net.UnixListener
	linked   chan struct{} // closed once the sandbox is attached
	ctx      context.Context
	cancel   context.CancelFunc
	queries  chan struct{} // slots
	askers   chan struct{} // slots

	resolvers []netip.AddrPort
	search    []string
	local     map[netip.Addr]bool // addresses of the Job itself: its daemon and its ports
	dial      dialFunc            // to destinations
	dialDNS   dialFunc            // to resolvers
	archive   *Archive            // nil: the live package archives
	ca        *authority          // of the archive

	mu    sync.Mutex
	rules *rules
	pins  pins
	flows map[*flow]struct{}
}

// flow is one connection of the sandbox to the outside.
type flow struct {
	udp bool
	dst netip.AddrPort
	// inspected flows were allowed by host name; name is what the client proved.
	inspected bool
	small     bool // buffers
	name      string
	ctx       context.Context
	cancel    context.CancelFunc
}

// New makes the network of one sandbox, and listens on socketPath for it:
//
//	RUNSC_NO_NS=1 runsc --network=sandbox --network-proxy-path=<socketPath> … run|restore …
//
// The first connection takes the link, and the socket file goes away. When the
// sandbox ends, the gateway closes itself.
//
// A non-zero packages date replaces the package archives, see Archive.
func New(p Policy, packages time.Time, socketPath string) (*Gateway, error) {
	g, err := configure(p)
	if err != nil {
		return nil, err
	}
	if !packages.IsZero() {
		g.archive = NewArchive(packages)
		if g.ca, err = newAuthority(); err != nil {
			return nil, err
		}
	}
	if err := g.listen(socketPath); err != nil {
		return nil, err
	}
	return g, nil
}

func configure(p Policy) (*Gateway, error) {
	servers, search := hostDNS("/etc/resolv.conf")
	r, err := compile(p, search)
	if err != nil {
		return nil, err
	}
	g := &Gateway{
		linked: make(chan struct{}), queries: make(chan struct{}, maxQueries), askers: make(chan struct{}, maxAskers),
		search: search, local: map[netip.Addr]bool{}, dial: dialer(30 * time.Second), dialDNS: dialer(2 * time.Second),
		rules: r, pins: pins{}, flows: map[*flow]struct{}{},
	}
	for _, ip := range servers {
		g.resolvers = append(g.resolvers, netip.AddrPortFrom(ip, 53))
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP); ok {
				g.local[ip.Unmap()] = true
			}
		}
	}
	return g, nil
}

func (g *Gateway) listen(socketPath string) (err error) {
	g.listener, err = net.ListenUnix("unixpacket", &net.UnixAddr{Name: socketPath, Net: "unixpacket"})
	if err != nil {
		return err
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		g.listener.Close()
		return err
	}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.stack = newStack()
	g.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(g.stack, 0, 512, g.handleTCP).HandlePacket)
	g.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(g.stack, g.handleUDP).HandlePacket)
	go g.attach()
	return nil
}

// ResolvConf is the /etc/resolv.conf for the sandboxes. The Job's search
// domains make the bare aliases of a network group work. (The gateway also
// answers in place of the Job's own resolvers, so the Job's file works too.)
var ResolvConf = func() string {
	_, search := hostDNS("/etc/resolv.conf")
	return resolvConf(search)
}()

func resolvConf(search []string) string {
	s := "nameserver " + Gate.String() + "\n"
	if len(search) > 0 {
		s += "search " + strings.Join(search, " ") + "\n"
	}
	return s
}

func newStack() *stack.Stack {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
	})
	sack := tcpip.TCPSACKEnabled(true)
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	// The round trip to the sandbox is short, so small buffers are enough. They
	// bound what a hostile sandbox makes us hold: 2 MB for each of maxConns.
	rcv := tcpip.TCPReceiveBufferSizeRangeOption{Min: 4 << 10, Default: 512 << 10, Max: 1 << 20}
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &rcv)
	snd := tcpip.TCPSendBufferSizeRangeOption{Min: 4 << 10, Default: 512 << 10, Max: 1 << 20}
	s.SetTransportProtocolOption(tcp.ProtocolNumber, &snd)
	return s
}

// plug gives the stack its only interface.
func plug(s *stack.Stack, l *link, addr netip.Addr) error {
	l.conn.SetReadBuffer(4 << 20)
	l.conn.SetWriteBuffer(4 << 20)
	if err := s.CreateNIC(nic, l); err != nil {
		return errors.New(err.String())
	}
	err := s.AddProtocolAddress(nic, tcpip.ProtocolAddress{
		Protocol: ipv4.ProtocolNumber, AddressWithPrefix: netip.PrefixFrom(addr, 30),
	}, stack.AddressProperties{})
	if err != nil {
		return errors.New(err.String())
	}
	s.SetRouteTable([]tcpip.Route{{Destination: netip.MustParsePrefix("0.0.0.0/0"), NIC: nic}})
	return nil
}

func (g *Gateway) attach() {
	conn, err := g.listener.AcceptUnix()
	g.listener.Close() // also removes the socket file
	if err != nil {
		return
	}
	// Answer for every address: the sandbox believes it talks to them.
	l := &link{conn: conn, accept: fromGuest, closed: g.Close}
	if err := plug(g.stack, l, Gate); err != nil {
		conn.Close()
		return
	}
	g.stack.SetPromiscuousMode(nic, true)
	g.stack.SetSpoofing(nic, true)
	close(g.linked)
}

// Close cuts every connection and the link.
func (g *Gateway) Close() {
	g.cancel()
	g.listener.Close()
	g.stack.Destroy()
}

// SetPolicy replaces the policy, and cuts the connections that it no longer
// allows. A connection opened under a broader rule and now allowed only by host
// name is cut too: nothing proved its name.
func (g *Gateway) SetPolicy(p Policy) error {
	r, err := compile(p, g.search)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rules = r
	for f := range g.flows {
		switch g.decide(f.udp, f.dst) {
		case allow:
			continue
		case inspect:
			if f.inspected && (f.name == "" || r.nameAllowed(f.name, f.dst.Port(), isPrivate(f.dst.Addr()))) {
				continue
			}
		}
		f.cancel()
	}
	return nil
}

// decide needs g.mu.
func (g *Gateway) decide(udp bool, dst netip.AddrPort) verdict {
	if g.local[dst.Addr()] {
		return deny
	}
	return g.rules.decide(udp, dst, g.pins.names(dst.Addr()))
}

// open decides on a new flow and registers it in one step, so that SetPolicy
// misses none.
func (g *Gateway) open(udp bool, dst netip.AddrPort) *flow {
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.decide(udp, dst)
	if v == deny || len(g.flows) >= maxConns {
		return nil
	}
	f := &flow{udp: udp, dst: dst, inspected: v == inspect, small: len(g.flows) >= crowd}
	f.ctx, f.cancel = context.WithCancel(g.ctx)
	g.flows[f] = struct{}{}
	return f
}

func (g *Gateway) done(f *flow) {
	f.cancel()
	g.mu.Lock()
	delete(g.flows, f)
	g.mu.Unlock()
}

// prove records the name that the client gave, if the policy allows it.
func (g *Gateway) prove(f *flow, name string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if f.ctx.Err() != nil || !g.rules.nameAllowed(name, f.dst.Port(), isPrivate(f.dst.Addr())) {
		return false
	}
	f.name = name
	return true
}

type dialFunc func(ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error)

func dialer(timeout time.Duration) dialFunc {
	d := net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error) {
		return d.DialContext(ctx, network, dst.String())
	}
}

// isDNS: queries to the gateway or to the Job's resolvers, which programs find
// in the Job's /etc/resolv.conf.
func (g *Gateway) isDNS(dst netip.AddrPort) bool {
	if dst.Port() != 53 {
		return false
	}
	for _, r := range g.resolvers {
		if r.Addr() == dst.Addr() {
			return true
		}
	}
	return dst.Addr() == Gate
}

func (g *Gateway) handleTCP(r *tcp.ForwarderRequest) {
	dst := r.ID().Local
	if g.isDNS(dst) {
		select {
		case g.askers <- struct{}{}:
			defer func() { <-g.askers }()
			if c, _ := accept(r); c != nil {
				g.serveDNSOverTCP(c)
			}
		default:
			r.Complete(true)
		}
		return
	}
	f := g.open(false, dst)
	if f == nil {
		r.Complete(true)
		return
	}
	defer g.done(f)
	// Dial first: the sandbox then sees a refused connection as such.
	up, err := g.dial(f.ctx, "tcp4", dst)
	if err != nil {
		r.Complete(true)
		return
	}
	defer up.Close()
	client, ep := accept(r)
	if client == nil {
		return
	}
	stop := context.AfterFunc(f.ctx, func() {
		if t, ok := up.(*net.TCPConn); ok {
			t.SetLinger(0)
		}
		up.Close()
		ep.Abort()
	})
	defer client.Close()
	defer stop()

	if f.small {
		ep.SocketOptions().SetReceiveBufferSize(smallBuffer, true)
		ep.SocketOptions().SetSendBufferSize(smallBuffer, true)
		if t, ok := up.(*net.TCPConn); ok {
			t.SetReadBuffer(smallBuffer)
			t.SetWriteBuffer(smallBuffer)
		}
	}

	var from net.Conn = client
	if g.archive != nil && webPort(dst.Port()) {
		if from, err = g.serveArchive(f, client); from == nil {
			return
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := splice(client, up, f.small); err != nil {
			f.cancel()
		}
		client.CloseWrite()
	})
	if f.inspected {
		err = inspectClient(from, up, dst.Port(), func(name string) bool { return g.prove(f, name) })
	} else {
		err = splice(up, from, f.small)
	}
	switch {
	case errors.Is(err, errBlocked):
		// Let the alert or the 403 leave before the end of the connection.
		up.Close()
		wg.Wait()
	case err == nil || errors.Is(err, io.EOF):
		if t, ok := up.(interface{ CloseWrite() error }); ok {
			t.CloseWrite()
		}
		wg.Wait()
	default:
		f.cancel()
		wg.Wait()
	}
}

func accept(r *tcp.ForwarderRequest) (*gonet.TCPConn, tcpip.Endpoint) {
	var wq waiter.Queue
	ep, err := r.CreateEndpoint(&wq)
	if err != nil {
		r.Complete(true)
		return nil, nil
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	return gonet.NewTCPConn(&wq, ep), ep
}

const smallBuffer = 64 << 10

var buffers = sync.Pool{New: func() any { b := make([]byte, 256<<10); return &b }}

// splice copies until the end of src. It hides ReadFrom and WriteTo, which
// would use small buffers.
func splice(dst io.Writer, src io.Reader, small bool) error {
	var b []byte
	if small {
		b = make([]byte, 32<<10)
	} else {
		p := buffers.Get().(*[]byte)
		defer buffers.Put(p)
		b = *p
	}
	_, err := io.CopyBuffer(struct{ io.Writer }{dst}, struct{ io.Reader }{src}, b)
	return err
}

func (g *Gateway) handleUDP(r *udp.ForwarderRequest) bool {
	dst := r.ID().Local
	dns := g.isDNS(dst)
	var f *flow
	if dns {
		select {
		case g.askers <- struct{}{}:
		default:
			return true // lost: the client asks again
		}
	} else if f = g.open(true, dst); f == nil {
		return false // the stack answers "port unreachable"
	}
	var wq waiter.Queue
	ep, err := r.CreateEndpoint(&wq)
	if err != nil {
		if dns {
			<-g.askers
		} else {
			g.done(f)
		}
		return true
	}
	client := gonet.NewUDPConn(&wq, ep)
	if dns {
		go g.serveDNS(client)
	} else {
		go g.relayUDP(f, client)
	}
	return true
}

func (g *Gateway) relayUDP(f *flow, client *gonet.UDPConn) {
	defer g.done(f)
	defer client.Close()
	up, err := g.dial(f.ctx, "udp4", f.dst)
	if err != nil {
		return
	}
	defer up.Close()
	stop := context.AfterFunc(f.ctx, func() { up.Close(); client.Close() })
	defer stop()
	// Any packet, either way, keeps the flow.
	idle := time.AfterFunc(udpIdle, f.cancel)
	defer idle.Stop()
	pump := func(dst, src net.Conn) {
		b := buffers.Get().(*[]byte)
		defer buffers.Put(b)
		for {
			n, err := src.Read(*b)
			if err != nil {
				return
			}
			idle.Reset(udpIdle)
			dst.Write((*b)[:n])
		}
	}
	go func() { pump(client, up); f.cancel() }()
	pump(up, client)
}

// serveDNS answers one UDP socket of the sandbox. Clients take a new port for
// each lookup, so it ends soon after the last query.
func (g *Gateway) serveDNS(c *gonet.UDPConn) {
	var wg sync.WaitGroup
	defer func() { <-g.askers }()
	defer c.Close()
	defer wg.Wait()
	b := make([]byte, 4096)
	for {
		c.SetReadDeadline(time.Now().Add(time.Second))
		n, err := c.Read(b)
		if err != nil {
			return
		}
		query := append([]byte(nil), b[:n]...)
		select {
		case g.queries <- struct{}{}:
		default:
			continue // too many: the client asks again
		}
		wg.Go(func() {
			defer func() { <-g.queries }()
			if a := g.answerDNS(g.ctx, query, false); a != nil {
				c.Write(a)
			}
		})
	}
}

func (g *Gateway) serveDNSOverTCP(c *gonet.TCPConn) {
	defer c.Close()
	for {
		c.SetDeadline(time.Now().Add(10 * time.Second))
		q, err := readFrame(c)
		if err != nil {
			return
		}
		select {
		case g.queries <- struct{}{}:
		case <-g.ctx.Done():
			return
		}
		a := g.answerDNS(g.ctx, q, true)
		<-g.queries
		if a == nil || writeFrame(c, a) != nil {
			return
		}
	}
}

// Dial connects to a port of the sandbox, whatever the policy. The server must
// listen on 0.0.0.0 or eth0: like on any machine, 127.0.0.1 stays private.
func (g *Gateway) Dial(ctx context.Context, port int) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	select {
	case <-g.linked:
	case <-g.ctx.Done():
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return gonet.DialTCPWithBind(ctx, g.stack, tcpip.FullAddress{NIC: nic, Addr: Gate},
		tcpip.FullAddress{NIC: nic, Addr: Guest, Port: uint16(port)}, ipv4.ProtocolNumber)
}
