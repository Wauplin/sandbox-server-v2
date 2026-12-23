package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// world is a gateway, a sandbox on its link and a fake internet: every dial of
// the gateway lands on a local server chosen by "ip:port".
type world struct {
	*testing.T
	g       *Gateway
	guest   *stack.Stack
	servers table // "ip:port" → address of a real local server
	zone    table // name → IPv4
}

type table struct{ sync.Map }

func (t *table) set(k, v string) { t.Store(k, v) }
func (t *table) get(k string) (string, bool) {
	v, ok := t.Load(k)
	if !ok {
		return "", false
	}
	return v.(string), true
}

func newWorld(t *testing.T, p Policy) *world {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	g, err := configure(p)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{T: t, g: g}
	g.search = []string{"svc.cluster.local"}
	g.rules.search = g.search
	g.resolvers = []netip.AddrPort{netip.MustParseAddrPort("172.20.0.10:53")}
	g.dialDNS = func(context.Context, string, netip.AddrPort) (net.Conn, error) {
		ours, theirs := net.Pipe()
		go w.answerZone(theirs)
		return ours, nil
	}
	g.dial = func(ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error) {
		if network == "udp4" {
			ours, theirs := net.Pipe()
			go splice(theirs, theirs, false)
			return ours, nil
		}
		real, ok := w.servers.get(dst.String())
		if !ok {
			return nil, fmt.Errorf("connection refused")
		}
		return new(net.Dialer).DialContext(ctx, network, real)
	}
	if err := g.listen(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	c, err := net.DialUnix("unixpacket", nil, &net.UnixAddr{Name: path, Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	w.guest = newStack()
	if err := plug(w.guest, &link{conn: c, accept: func(header.IPv4) bool { return true }}, Guest); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.guest.Destroy)
	<-g.linked
	if _, err := os.Stat(path); err == nil {
		t.Error("the socket file is still there")
	}
	return w
}

func (w *world) policy(mode string, allow ...string) {
	w.Helper()
	if err := w.g.SetPolicy(Policy{mode, allow}); err != nil {
		w.Fatal(err)
	}
}

// answerZone is the resolver of the Job, for one query.
func (w *world) answerZone(c net.Conn) {
	b := make([]byte, 1500)
	n, err := c.Read(b)
	var m dnsmessage.Message
	if err != nil || m.Unpack(b[:n]) != nil {
		return
	}
	q := m.Questions[0]
	m.Response = true
	if ip, ok := w.zone.get(normalize(q.Name.String())); !ok {
		m.RCode = dnsmessage.RCodeNameError
	} else if q.Type == dnsmessage.TypeA {
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 5},
			Body:   &dnsmessage.AResource{A: netip.MustParseAddr(ip).As4()},
		}}
	}
	out, _ := m.Pack()
	c.Write(out)
}

func (w *world) dial(addr string) (*gonet.TCPConn, error) {
	ap := netip.MustParseAddrPort(addr)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return gonet.DialContextTCP(ctx, w.guest, tcpip.FullAddress{NIC: nic, Addr: ap.Addr(), Port: ap.Port()}, ipv4.ProtocolNumber)
}

func (w *world) udp(addr string) *gonet.UDPConn {
	ap := netip.MustParseAddrPort(addr)
	c, err := gonet.DialUDP(w.guest, nil, &tcpip.FullAddress{NIC: nic, Addr: ap.Addr(), Port: ap.Port()}, ipv4.ProtocolNumber)
	if err != nil {
		w.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(2 * time.Second))
	return c
}

func (w *world) lookup(name string) (string, dnsmessage.RCode) {
	w.Helper()
	q, _ := (&dnsmessage.Message{
		Header:    dnsmessage.Header{ID: 77, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
	}).Pack()
	c := w.udp("192.0.2.1:53")
	defer c.Close()
	c.Write(q)
	b := make([]byte, 1500)
	n, err := c.Read(b)
	if err != nil {
		w.Fatalf("DNS %s: %v", name, err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(b[:n]); err != nil || m.ID != 77 {
		w.Fatalf("DNS %s: id %d, %v", name, m.ID, err)
	}
	if len(m.Answers) == 0 {
		return "", m.RCode
	}
	return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A).String(), m.RCode
}

// site is a web server for name at ip, on 80 and 443, that answers "<host> <path>".
func (w *world) site(name, ip string) {
	h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(rw, "%s %s %s", r.Host, r.URL.Path, body)
	})
	plain, secure := httptest.NewServer(h), httptest.NewTLSServer(h)
	w.Cleanup(plain.Close)
	w.Cleanup(secure.Close)
	w.zone.set(name, ip)
	w.servers.set(ip+":80", plain.Listener.Addr().String())
	w.servers.set(ip+":443", secure.Listener.Addr().String())
}

func (w *world) echo(addr string) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		w.Fatal(err)
	}
	w.Cleanup(func() { l.Close() })
	w.servers.set(addr, l.Addr().String())
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
}

func echoes(c net.Conn) bool {
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write([]byte("SSH-2.0-x")); err != nil {
		return false
	}
	b := make([]byte, 9)
	_, err := io.ReadFull(c, b)
	return err == nil && string(b) == "SSH-2.0-x"
}

func (w *world) tls(addr, sni string) error {
	c, err := w.dial(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	t := tls.Client(c, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
	if err := t.Handshake(); err != nil {
		return err
	}
	fmt.Fprintf(t, "GET /x HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", sni)
	b, err := io.ReadAll(t)
	if err == nil && !bytes.Contains(b, []byte(sni+" /x")) {
		return fmt.Errorf("answer %q", b)
	}
	return err
}

func (w *world) http(addr string, raw ...string) string {
	c, err := w.dial(addr)
	if err != nil {
		return err.Error()
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	for i, r := range raw {
		if i > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		io.WriteString(c, r)
	}
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestModeAll(t *testing.T) {
	w := newWorld(t, Policy{Mode: "all"})
	w.site("example.com", "93.184.216.34")
	if ip, _ := w.lookup("Example.com"); ip != "93.184.216.34" {
		t.Fatalf("lookup: %q", ip)
	}
	if err := w.tls("93.184.216.34:443", "example.com"); err != nil {
		t.Fatal(err)
	}
	if got := w.http("93.184.216.34:80", "GET /a HTTP/1.0\r\nHost: b\r\n\r\n"); !strings.Contains(got, "b /a") {
		t.Fatalf("%q", got)
	}
	if _, err := w.dial("93.184.216.34:81"); err == nil {
		t.Fatal("a closed port accepted")
	}
}

func TestNeverReachable(t *testing.T) {
	w := newWorld(t, Policy{Mode: "all", Allow: []string{"0.0.0.0/0", "evil.com", "ok.com"}})
	job := ""
	for ip := range w.g.local {
		if ip.Is4() && !ip.IsLoopback() {
			job = ip.String()
		}
	}
	for _, ip := range []string{"169.254.169.254", "169.254.170.2", "127.0.0.1", "0.0.0.0", "192.0.2.1", "224.0.0.1", "255.255.255.255", job} {
		if ip == "" {
			continue
		}
		w.echo(ip + ":80")
		w.zone.set("evil.com", ip)
		w.lookup("evil.com")
		if c, err := w.dial(ip + ":80"); err == nil {
			t.Errorf("%s accepted", ip)
			c.Close()
		}
		if w.g.open(true, netip.MustParseAddrPort(ip+":80")) != nil {
			t.Errorf("UDP %s accepted", ip)
		}
	}
}

func TestPrivateRanges(t *testing.T) {
	w := newWorld(t, Policy{Mode: "all"})
	w.site("huggingface.co", "10.0.245.97")
	w.site("rebind.com", "10.0.0.5")
	w.site("master.svc.cluster.local", "10.113.1.1")
	w.echo("10.113.1.1:29500")
	for _, n := range []string{"huggingface.co", "rebind.com"} {
		w.lookup(n)
	}
	if err := w.tls("10.0.245.97:443", "huggingface.co"); err != nil {
		t.Errorf("Hub on a private address: %v", err)
	}
	if w.tls("10.0.245.97:443", "internal.corp") == nil {
		t.Error("the Hub's private address serves another name")
	}
	if w.tls("10.0.0.5:443", "rebind.com") == nil {
		t.Error("DNS rebinding to a private address")
	}
	if _, code := w.lookup("master.svc.cluster.local"); code != dnsmessage.RCodeNameError {
		t.Error("cluster names resolve")
	}
	w.policy("all", "master:29500")
	if ip, _ := w.lookup("master.svc.cluster.local"); ip != "10.113.1.1" {
		t.Fatal("allowed alias does not resolve")
	}
	if c, err := w.dial("10.113.1.1:29500"); err != nil || !echoes(c) {
		t.Errorf("allowed alias: %v", err)
	}
	if _, err := w.dial("10.113.1.1:80"); err == nil {
		t.Error("alias opened another port")
	}
	w.policy("all", "10.0.0.0/16")
	if err := w.tls("10.0.0.5:443", "x"); err != nil {
		t.Errorf("allowed CIDR: %v", err)
	}
}

func TestModeNone(t *testing.T) {
	w := newWorld(t, Policy{Mode: "none"})
	w.site("example.com", "93.184.216.34")
	if ip, code := w.lookup("example.com"); ip != "" || code != dnsmessage.RCodeNameError {
		t.Errorf("DNS answered %q %v", ip, code)
	}
	if _, err := w.dial("93.184.216.34:443"); err == nil {
		t.Error("TCP accepted")
	}
	c := w.udp("93.184.216.34:9")
	c.Write([]byte("x"))
	time.Sleep(100 * time.Millisecond)
	if _, err := c.Read(make([]byte, 9)); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Errorf("UDP not refused at once: %v", err)
	}
}

func TestAllowHosts(t *testing.T) {
	w := newWorld(t, Policy{Mode: "allow", Allow: []string{"pypi.org", "*.pythonhosted.org", "git.dev:22", "8.8.0.0/16:853"}})
	w.site("pypi.org", "151.101.0.223")
	w.site("files.pythonhosted.org", "151.101.0.224")
	w.site("pythonhosted.org", "151.101.0.225")
	w.site("evil.com", "151.101.0.226")
	w.zone.set("git.dev", "5.5.5.5")
	w.echo("5.5.5.5:22")
	w.echo("8.8.8.8:853")
	w.echo("8.8.8.8:443")

	if _, err := w.dial("151.101.0.223:443"); err == nil {
		t.Error("connected before the gateway resolved the name")
	}
	for name, want := range map[string]bool{"pypi.org": true, "files.pythonhosted.org": true, "git.dev": true,
		"pythonhosted.org": false, "evil.com": false, "secret.pypi.org": false} {
		if ip, _ := w.lookup(name); (ip != "") != want {
			t.Errorf("lookup %s: %q", name, ip)
		}
	}
	if err := w.tls("151.101.0.223:443", "pypi.org"); err != nil {
		t.Error(err)
	}
	// The same address (a CDN) with another name, or none.
	for _, sni := range []string{"evil.com", "", "pypi.org.evil.com"} {
		if w.tls("151.101.0.223:443", sni) == nil {
			t.Errorf("SNI %q passed", sni)
		}
	}
	if w.tls("151.101.0.226:443", "pypi.org") == nil {
		t.Error("allowed SNI to an address that is not pinned")
	}
	if c, err := w.dial("151.101.0.223:443"); err == nil && echoes(c) {
		t.Error("no TLS on 443 passed")
	}
	if c, err := w.dial("5.5.5.5:22"); err != nil || !echoes(c) {
		t.Errorf("host:22: %v", err)
	}
	if w.tls("5.5.5.5:22", "evil.com") == nil {
		t.Error("TLS with another name on an explicit port")
	}
	if c, err := w.dial("8.8.8.8:853"); err != nil || !echoes(c) {
		t.Errorf("CIDR with port: %v", err)
	}
	if _, err := w.dial("8.8.8.8:443"); err == nil {
		t.Error("CIDR opened another port")
	}
}

func TestHTTPRequests(t *testing.T) {
	w := newWorld(t, Policy{Mode: "allow", Allow: []string{"pypi.org"}})
	w.site("pypi.org", "151.101.0.223")
	w.lookup("pypi.org")
	const addr = "151.101.0.223:80"
	got := w.http(addr, "POST /1 HTTP/1.1\r\nHost: pypi.org\r\nContent-Length: 5\r\nExpect: 100-continue\r\n\r\nhello"+
		"POST /2 HTTP/1.1\r\nHost: PyPI.org:80\r\nTransfer-Encoding: chunked\r\nUpgrade: h2c\r\nConnection: Upgrade\r\n\r\n2\r\nhi\r\n0\r\n\r\n",
		// Later: a blocked request ends the connection, with the answers still on their way.
		"GET /3 HTTP/1.1\r\nHost: evil.com\r\n\r\n")
	if !strings.Contains(got, "/1 hello") || strings.Contains(got, "/3") {
		t.Errorf("pipelined requests: %q", got)
	}
	for _, raw := range []string{
		"GET / HTTP/1.1\r\nHost: evil.com\r\n\r\n",
		"GET http://evil.com/ HTTP/1.1\r\nHost: pypi.org\r\n\r\n",
		"CONNECT pypi.org:443 HTTP/1.1\r\nHost: pypi.org\r\n\r\n",
		"GET / HTTP/1.1\r\nHost: pypi.org\r\nHost: evil.com\r\n\r\n",
		"GET / HTTP/1.0\r\n\r\n",
		"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n",
		"SSH-2.0-x\r\n",
	} {
		if got := w.http(addr, raw); strings.Contains(got, "200 OK") {
			t.Errorf("%q passed: %q", raw, got)
		}
	}
}

func TestSetPolicyCutsConnections(t *testing.T) {
	w := newWorld(t, Policy{Mode: "all"})
	w.zone.set("git.dev", "5.5.5.5")
	w.echo("5.5.5.5:22")
	w.lookup("git.dev")
	open := func() net.Conn {
		t.Helper()
		c, err := w.dial("5.5.5.5:22")
		if err != nil || !echoes(c) {
			t.Fatalf("open: %v", err)
		}
		return c
	}
	cut := func(c net.Conn) bool {
		start := time.Now()
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err := c.Read(make([]byte, 1))
		return err != nil && time.Since(start) < time.Second
	}
	c := open()
	w.policy("allow", "5.5.5.0/24")
	if !echoes(c) {
		t.Error("cut although a CIDR allows it")
	}
	w.policy("allow", "git.dev:22")
	if !cut(c) {
		t.Error("kept although nothing proved its name")
	}
	c = open()
	w.policy("allow", "git.dev:22", "other.com")
	if !echoes(c) {
		t.Error("cut although still allowed by name")
	}
	w.policy("none")
	if !cut(c) {
		t.Error("kept in mode none")
	}
	if w.g.SetPolicy(Policy{Mode: "open"}) == nil {
		t.Error("unknown mode accepted")
	}
}

func TestDialSandbox(t *testing.T) {
	w := newWorld(t, Policy{Mode: "none"})
	l, err := gonet.ListenTCP(w.guest, tcpip.FullAddress{NIC: nic, Addr: Guest, Port: 8000}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := l.Accept()
		if err == nil {
			io.Copy(c, c)
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := w.g.Dial(ctx, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if !echoes(c) {
		t.Fatal("no echo")
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<20)
	go func() { c.Write(big); c.(*gonet.TCPConn).CloseWrite() }()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("%d bytes back, %v", len(got), err)
	}
	if _, err := w.g.Dial(ctx, 8001); err == nil {
		t.Error("closed port accepted")
	}
	w.guest.Destroy() // the sandbox ends
	select {
	case <-w.g.ctx.Done():
	case <-time.After(time.Second):
		t.Error("the gateway did not close with its sandbox")
	}
	if _, err := w.g.Dial(ctx, 8000); err == nil {
		t.Error("closed gateway dialed")
	}
}

func TestUDP(t *testing.T) {
	w := newWorld(t, Policy{Mode: "all"})
	c := w.udp("8.8.8.8:123")
	for _, size := range []int{1, 1400, 60000} {
		c.Write(make([]byte, size))
		b := make([]byte, 1<<16)
		if n, err := c.Read(b); err != nil || n != size {
			t.Fatalf("%d bytes back of %d, %v", n, size, err)
		}
	}
	w.zone.set("a.com", "8.8.8.8")
	w.policy("allow", "a.com:123")
	w.lookup("a.com")
	if c = w.udp("8.8.8.8:123"); echoes(c) {
		t.Error("a host rule opened UDP")
	}
	w.policy("allow", "8.8.8.8:123")
	if c = w.udp("8.8.8.8:123"); !echoes(c) {
		t.Error("a CIDR rule did not open UDP")
	}
}

func TestResolvConf(t *testing.T) {
	if got := resolvConf([]string{"a.local", "local"}); got != "nameserver 192.0.2.1\nsearch a.local local\n" {
		t.Errorf("%q", got)
	}
}

func TestPolicyErrors(t *testing.T) {
	for _, entry := range []string{"", "*", "https://x.com", "x.com:0", "x.com:99999", "::1", "a..b", "10.0.0", "10.0.0.0/33", "a*.com", "x.com/path"} {
		if err := (Policy{"allow", []string{entry}}).Validate(); err == nil {
			t.Errorf("%q accepted", entry)
		}
	}
	if err := (Policy{"allow", []string{"X.com.", "*.x.com:8443", "10.0.0.1", "10.0.0.1/8:22", "master"}}).Validate(); err != nil {
		t.Error(err)
	}
}
