package gateway

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// mtu is the sandbox's (runsc/sandbox/passt.go, passtMTU).
const mtu = 65520

// link is a netstack link endpoint over a SOCK_SEQPACKET socket: one IP packet
// per message.
type link struct {
	conn   *net.UnixConn
	accept func(header.IPv4) bool // filters inbound packets
	closed func()

	mu         sync.RWMutex
	dispatcher stack.NetworkDispatcher
	wg         sync.WaitGroup
}

func (l *link) Attach(d stack.NetworkDispatcher) {
	l.mu.Lock()
	start := l.dispatcher == nil && d != nil
	l.dispatcher = d
	l.mu.Unlock()
	if start {
		l.wg.Add(1)
		go l.readLoop()
	}
}

func (l *link) readLoop() {
	defer l.wg.Done()
	buf := make([]byte, 1<<16)
	for {
		n, err := l.conn.Read(buf)
		if err != nil || n == 0 {
			if l.closed != nil {
				go l.closed()
			}
			return
		}
		ip := header.IPv4(buf[:n])
		if n < header.IPv4MinimumSize || buf[0]>>4 != 4 || !l.accept(ip) {
			continue
		}
		l.mu.RLock()
		d := l.dispatcher
		l.mu.RUnlock()
		if d == nil {
			return
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(buf[:n])})
		d.DeliverNetworkPacket(header.IPv4ProtocolNumber, pkt)
		pkt.DecRef()
	}
}

// writeTimeout bounds how long a sandbox that stopped reading can hold a
// netstack goroutine; the packet is then lost, like on any link.
const writeTimeout = 200 * time.Millisecond

func (l *link) WritePackets(pkts stack.PacketBufferList) (int, tcpip.Error) {
	l.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	n := 0
	for _, pkt := range pkts.AsSlice() {
		bufs := net.Buffers(pkt.AsSlices())
		if _, err := bufs.WriteTo(l.conn); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return n, &tcpip.ErrNoBufferSpace{}
			}
			return n, &tcpip.ErrClosedForSend{}
		}
		n++
	}
	return n, nil
}

func (l *link) IsAttached() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.dispatcher != nil
}

// Capabilities: the socket is host memory, so checksums protect nothing.
func (l *link) Capabilities() stack.LinkEndpointCapabilities {
	return stack.CapabilityRXChecksumOffload | stack.CapabilityTXChecksumOffload
}
func (l *link) MTU() uint32                             { return mtu }
func (l *link) SetMTU(uint32)                           {}
func (l *link) MaxHeaderLength() uint16                 { return 0 }
func (l *link) LinkAddress() tcpip.LinkAddress          { return "" }
func (l *link) SetLinkAddress(tcpip.LinkAddress)        {}
func (l *link) Wait()                                   { l.wg.Wait() }
func (l *link) ARPHardwareType() header.ARPHardwareType { return header.ARPHardwareNone }
func (l *link) AddHeader(*stack.PacketBuffer)           {}
func (l *link) ParseHeader(*stack.PacketBuffer) bool    { return true }
func (l *link) Close()                                  { l.conn.Close() }
func (l *link) SetOnCloseAction(func())                 {}

// fromGuest keeps what the gateway handles. ICMP to other hosts must not pass:
// the stack answers for every address, so ping would always seem to work.
func fromGuest(ip header.IPv4) bool {
	if ip.SourceAddress() != netip.Addr(Guest) {
		return false
	}
	switch ip.TransportProtocol() {
	case header.TCPProtocolNumber, header.UDPProtocolNumber:
		return true
	case header.ICMPv4ProtocolNumber:
		return ip.DestinationAddress() == Gate
	}
	return false
}
