package gateway

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// pinTime is how long a resolved address stays tied to its name, at least.
// Longer than most TTLs: programs keep addresses longer than they should.
const pinTime = time.Hour

const maxPins = 8192 // addresses

type pins map[netip.Addr]map[string]time.Time

func (p pins) add(ip netip.Addr, name string, ttl time.Duration) {
	now := time.Now()
	if len(p) >= maxPins && p[ip] == nil {
		for old, names := range p {
			for n, end := range names {
				if now.After(end) {
					delete(names, n)
				}
			}
			if len(names) == 0 {
				delete(p, old)
			}
		}
		for old := range p { // still full: forget any
			if len(p) < maxPins {
				break
			}
			delete(p, old)
		}
	}
	names := p[ip]
	if names == nil {
		names = map[string]time.Time{}
		p[ip] = names
	}
	for old := range names {
		if len(names) < 64 {
			break
		}
		delete(names, old)
	}
	names[name] = now.Add(max(ttl, pinTime))
}

func (p pins) names(ip netip.Addr) []string {
	var out []string
	for name, end := range p[ip] {
		if time.Now().Before(end) {
			out = append(out, name)
		}
	}
	return out
}

// hostDNS reads the resolvers and search domains of the Job.
func hostDNS(path string) (servers []netip.Addr, search []string) {
	b, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "nameserver":
			if ip, err := netip.ParseAddr(f[1]); err == nil {
				servers = append(servers, ip.Unmap())
			}
		case "search":
			search = nil
			for _, d := range f[1:] {
				if d = normalize(d); d != "" {
					search = append(search, d)
				}
			}
		}
	}
	return servers, search
}

// answerDNS answers one query of the sandbox; nil means no answer.
func (g *Gateway) answerDNS(ctx context.Context, query []byte, tcp bool) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || h.Response || h.OpCode != 0 {
		return nil
	}
	questions, err := p.AllQuestions()
	if err != nil || len(questions) != 1 {
		return reply(h, questions, dnsmessage.RCodeFormatError)
	}
	q := questions[0]
	name := normalize(q.Name.String())
	g.mu.Lock()
	rules := g.rules
	g.mu.Unlock()
	if q.Class != dnsmessage.ClassINET || !rules.resolvable(name) {
		return reply(h, questions, dnsmessage.RCodeNameError)
	}
	answer, err := g.exchange(ctx, query, tcp)
	if err != nil {
		return reply(h, questions, dnsmessage.RCodeServerFailure)
	}
	var a dnsmessage.Parser
	ah, err := a.Start(answer)
	if err != nil {
		return reply(h, questions, dnsmessage.RCodeServerFailure)
	}
	aq, err := a.AllQuestions()
	if err != nil || len(aq) != 1 || !strings.EqualFold(aq[0].Name.String(), q.Name.String()) || aq[0].Type != q.Type {
		return reply(h, questions, dnsmessage.RCodeServerFailure)
	}
	switch q.Type {
	case dnsmessage.TypeAAAA:
		// The sandbox has no IPv6. Keep the code: "no such name" must stay so.
		return reply(h, questions, ah.RCode)
	case 64, 65: // SVCB, HTTPS
		if rules.mode != "all" {
			// They carry other addresses, and the keys that hide the SNI.
			return reply(h, questions, ah.RCode)
		}
	case dnsmessage.TypeA:
		g.mu.Lock()
		for {
			rr, err := a.Answer()
			if err != nil {
				break
			}
			if body, ok := rr.Body.(*dnsmessage.AResource); ok {
				g.pins.add(netip.AddrFrom4(body.A), name, time.Duration(rr.Header.TTL)*time.Second)
			}
		}
		g.mu.Unlock()
	}
	return answer
}

func reply(h dnsmessage.Header, q []dnsmessage.Question, code dnsmessage.RCode) []byte {
	m := dnsmessage.Message{Header: dnsmessage.Header{
		ID: h.ID, Response: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true, RCode: code,
	}, Questions: q}
	b, _ := m.Pack()
	return b
}

// exchange asks the resolvers of the Job, under an ID of our own.
func (g *Gateway) exchange(ctx context.Context, query []byte, tcp bool) ([]byte, error) {
	network := "udp"
	if tcp {
		network = "tcp"
	}
	id := query[:2:2]
	err := errors.New("no resolver")
	for range 2 {
		for _, server := range g.resolvers {
			var answer []byte
			if answer, err = g.exchangeOne(ctx, network, server, query); err == nil {
				copy(answer, id)
				return answer, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}
	return nil, err
}

func (g *Gateway) exchangeOne(ctx context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
	c, err := g.dialDNS(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	q := append([]byte(nil), query...)
	rand.Read(q[:2])
	if network == "tcp" {
		if err := writeFrame(c, q); err != nil {
			return nil, err
		}
		b, err := readFrame(c)
		if err == nil && (len(b) < 12 || b[0] != q[0] || b[1] != q[1]) {
			err = errors.New("bad DNS answer")
		}
		return b, err
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 1<<16)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 12 && buf[0] == q[0] && buf[1] == q[1] {
			return append([]byte(nil), buf[:n]...), nil
		}
	}
}

func readFrame(r io.Reader) ([]byte, error) {
	var n [2]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(n[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeFrame(w io.Writer, b []byte) error {
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
	return err
}
