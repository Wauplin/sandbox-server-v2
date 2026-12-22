package gateway

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"time"
)

var errBlocked = errors.New("blocked by the network policy")

// helloTimeout bounds the wait for a TLS hello or the first HTTP request.
const helloTimeout = 30 * time.Second

// inspectClient copies client to up, as long as the client names an allowed
// host. TLS: the SNI. HTTP: the Host of every request. On 80 and 443 anything
// else is refused; on other ports it passes, held by the DNS pin alone.
func inspectClient(client net.Conn, up net.Conn, port uint16, allowed func(string) bool) error {
	if webPort(port) {
		client.SetReadDeadline(time.Now().Add(helloTimeout))
	}
	limited := &io.LimitedReader{R: client, N: math.MaxInt64}
	br := bufio.NewReaderSize(limited, 64<<10)
	first, err := br.Peek(1)
	if err != nil {
		return err
	}
	switch {
	case first[0] == 0x16:
		return inspectTLS(client, br, up, port, allowed)
	case port == 443:
		return errBlocked
	case port == 80 || looksHTTP(br):
		return inspectHTTP(client, br, limited, up, allowed)
	}
	return splice(up, br, true)
}

func inspectTLS(client net.Conn, br *bufio.Reader, up net.Conn, port uint16, allowed func(string) bool) error {
	var hello bytes.Buffer
	name, isTLS := "", false
	// crypto/tls parses the hello, then we stop its handshake.
	tls.Server(helloConn{Conn: client, r: io.TeeReader(br, &hello)}, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			name, isTLS = h.ServerName, true
			return nil, errBlocked
		},
	}).Handshake()
	if !isTLS && !webPort(port) {
		// Some other protocol whose first byte is 0x16.
		client.SetReadDeadline(time.Time{})
		if _, err := up.Write(hello.Bytes()); err != nil {
			return err
		}
		return splice(up, br, true)
	}
	if name == "" || !allowed(name) {
		client.Write([]byte{0x15, 3, 1, 0, 2, 2, 49}) // alert: fatal, access_denied
		return errBlocked
	}
	client.SetReadDeadline(time.Time{})
	if _, err := up.Write(hello.Bytes()); err != nil {
		return err
	}
	return splice(up, br, true)
}

// helloConn reads from r and swallows what the TLS server answers.
type helloConn struct {
	net.Conn
	r io.Reader
}

func (c helloConn) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c helloConn) Write(b []byte) (int, error) { return len(b), nil }
func (c helloConn) Close() error                { return nil }

var httpMethods = []string{"GET ", "HEAD ", "POST ", "PUT ", "DELETE ", "CONNECT ", "OPTIONS ", "TRACE ", "PATCH ", "PRI "}

func looksHTTP(br *bufio.Reader) bool {
	for n := 1; ; n++ {
		b, err := br.Peek(n)
		if err != nil {
			return false
		}
		candidate := false
		for _, m := range httpMethods {
			if m == string(b) {
				return true
			}
			candidate = candidate || strings.HasPrefix(m, string(b))
		}
		if !candidate {
			return false
		}
	}
}

const maxRequestHeader = 1 << 20

// inspectHTTP parses and rewrites each request, so that the server sees the
// same requests as we do (no smuggling, no second Host on a kept connection).
// Upgrades are dropped because what follows them could not be checked.
func inspectHTTP(client net.Conn, br *bufio.Reader, limited *io.LimitedReader, up net.Conn, allowed func(string) bool) error {
	for {
		limited.N = maxRequestHeader
		req, err := http.ReadRequest(br)
		limited.N = math.MaxInt64
		if err != nil {
			return err
		}
		client.SetReadDeadline(time.Time{})
		host := req.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if req.Method == http.MethodConnect || !allowed(host) {
			io.WriteString(client, "HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain\r\nConnection: close\r\nContent-Length: 47\r\n\r\nThis host is blocked by the sandbox's network.\n")
			return errBlocked
		}
		for _, h := range []string{"Upgrade", "Http2-Settings"} {
			if req.Header.Get(h) != "" {
				req.Header.Del(h)
				req.Header.Del("Connection")
			}
		}
		if strings.EqualFold(req.Header.Get("Expect"), "100-continue") {
			req.Header.Del("Expect")
			io.WriteString(client, "HTTP/1.1 100 Continue\r\n\r\n")
		}
		if _, ok := req.Header["User-Agent"]; !ok {
			req.Header["User-Agent"] = []string{""} // else Go adds its own
		}
		if err := req.Write(up); err != nil {
			return err
		}
	}
}
