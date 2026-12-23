package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Archive answers in place of package archives with what they held at a date.
// Old images pin versions that the live archives have dropped, or break on
// newer ones. Debian, Ubuntu and CRAN publish dated copies; PyPI says when each
// file was uploaded. Every other site is untouched.
type Archive struct {
	date   time.Time
	client *http.Client
	pause  time.Duration // between tries
}

func NewArchive(date time.Time) *Archive {
	return &Archive{date: date.UTC(), client: &http.Client{Timeout: 10 * time.Minute}, pause: 2 * time.Second}
}

var cranHosts = []string{"cloud.r-project.org", "cran.r-project.org", "cran.rstudio.com"}

func archiveHost(h string) bool {
	switch h {
	case "deb.debian.org", "security.debian.org", "ftp.debian.org", "httpredir.debian.org",
		"archive.ubuntu.com", "security.ubuntu.com", "pypi.org":
		return true
	}
	if slices.Contains(cranHosts, h) {
		return true
	}
	country, rest, _ := strings.Cut(h, ".")
	return len(country) == 2 && rest == "archive.ubuntu.com" || strings.HasPrefix(h, "ftp.") && strings.HasSuffix(h, ".debian.org")
}

// upstream gives the dated addresses of a file, then the live one if it may
// stand in: an index may not, since it would name other files than its date does.
func (a *Archive) upstream(host, path string) (dated []string, live string) {
	stamp := a.date.Format("20060102T150405Z")
	if strings.Contains(path, "/pool/") {
		live = "http://" + host + path
	}
	debian := func(name, rest string) []string {
		p := "/archive/" + name + "/" + stamp + "/" + rest
		return []string{"https://snapshot.debian.org" + p, "https://snapshot-cloudflare.debian.org" + p}
	}
	switch {
	case slices.Contains(cranHosts, host):
		return []string{"https://packagemanager.posit.co/cran/" + a.date.Format(time.DateOnly) + path}, ""
	case strings.HasSuffix(host, ".debian.org"):
		for _, name := range []string{"debian-security", "debian"} {
			if rest, ok := strings.CutPrefix(path, "/"+name+"/"); ok {
				return debian(name, rest), live
			}
		}
		if host == "security.debian.org" {
			return debian("debian-security", strings.TrimPrefix(path, "/")), live
		}
	case strings.HasSuffix(host, ".ubuntu.com"):
		if rest, ok := strings.CutPrefix(path, "/ubuntu/"); ok {
			return []string{"https://snapshot.ubuntu.com/ubuntu/" + stamp + "/" + rest}, live
		}
	}
	return nil, "https://" + host + path
}

func (a *Archive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := normalize(hostOnly(r.Host))
	if !archiveHost(host) {
		http.Error(w, "one connection is for one host", http.StatusMisdirectedRequest)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "this archive is read-only", http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.EscapedPath()
	var resp *http.Response
	var err error
	if project, ok := strings.CutPrefix(path, "/simple/"); ok && host == "pypi.org" && strings.Trim(project, "/") != "" {
		a.pypi(w, r, strings.Trim(project, "/"))
		return
	}
	dated, live := a.upstream(host, path)
	if len(dated) > 0 {
		resp, err = a.get(r, dated)
	}
	if live != "" && (resp == nil || resp.StatusCode == http.StatusNotFound) {
		if resp != nil {
			resp.Body.Close()
		}
		resp, err = a.get(r, []string{live})
	}
	if err != nil {
		http.Error(w, "package archive: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "Etag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		panic(http.ErrAbortHandler) // not a short answer that looks complete
	}
}

// get asks each mirror in turn, and again while they are busy.
func (a *Archive) get(r *http.Request, mirrors []string) (resp *http.Response, err error) {
	for try := range 4 * len(mirrors) {
		if n := try / len(mirrors); n > 0 && try%len(mirrors) == 0 {
			select {
			case <-time.After(time.Duration(n) * a.pause):
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		if resp != nil {
			resp.Body.Close()
		}
		resp, err = a.getOne(r, mirrors[try%len(mirrors)])
		if err == nil && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			break
		}
	}
	return resp, err
}

func (a *Archive) getOne(r *http.Request, url string) (*http.Response, error) {
	if r.URL.RawQuery != "" {
		url += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, url, nil)
	if err != nil {
		return nil, err
	}
	for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match", "User-Agent", "Accept"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("Accept-Encoding", "identity") // the bytes that the archive signs
	return a.client.Do(req)
}

// pypi lists the files of a project that existed at the date.
func (a *Archive) pypi(w http.ResponseWriter, r *http.Request, project string) {
	ask := r.Clone(r.Context())
	ask.Method = http.MethodGet
	ask.Header = http.Header{"Accept": {"application/vnd.pypi.simple.v1+json"}}
	resp, err := a.get(ask, []string{"https://pypi.org/simple/" + project + "/"})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, resp.Status, resp.StatusCode)
		return
	}
	page, err := a.listing(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}

func (a *Archive) listing(r io.Reader) ([]byte, error) {
	var project struct {
		Name  string
		Files []struct {
			Filename string
			URL      string
			Hashes   map[string]string
			Requires string          `json:"requires-python"`
			Metadata json.RawMessage `json:"core-metadata"` // false, true or hashes
			Yanked   json.RawMessage // false, true or a reason
			Uploaded time.Time       `json:"upload-time"`
		}
	}
	if err := json.NewDecoder(r).Decode(&project); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "<!DOCTYPE html><html><head><meta name=\"pypi:repository-version\" content=\"1.0\"><title>%s</title></head><body>\n", html.EscapeString(project.Name))
	for _, f := range project.Files {
		if f.Uploaded.IsZero() || f.Uploaded.After(a.date) {
			continue
		}
		link := f.URL
		if h := f.Hashes["sha256"]; h != "" {
			link += "#sha256=" + h
		}
		fmt.Fprintf(&b, "<a href=\"%s\"", html.EscapeString(link))
		if f.Requires != "" {
			fmt.Fprintf(&b, " data-requires-python=\"%s\"", html.EscapeString(f.Requires))
		}
		var hashes map[string]string
		if json.Unmarshal(f.Metadata, &hashes) == nil && hashes["sha256"] != "" {
			fmt.Fprintf(&b, " data-core-metadata=\"sha256=%s\"", html.EscapeString(hashes["sha256"]))
		}
		if y := string(f.Yanked); y != "" && y != "false" && y != "null" {
			b.WriteString(" data-yanked=\"\"")
		}
		fmt.Fprintf(&b, ">%s</a><br>\n", html.EscapeString(f.Filename))
	}
	b.WriteString("</body></html>\n")
	return b.Bytes(), nil
}

// ---- certificates

// authority signs for the hosts of CRAN, which R reaches by HTTPS. Its
// certificate says so: it is worth nothing for any other host. The other
// archives are asked over HTTP: apt checks signatures, and that HTTP never
// leaves this machine.
type authority struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	leaf tls.Certificate
	pem  string
}

var newAuthority = sync.OnceValues(func() (*authority, error) {
	template := func(serial int64, name string) *x509.Certificate {
		return &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour),
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	root := template(1, "sbx dated CRAN of this host")
	root.IsCA, root.BasicConstraintsValid, root.KeyUsage = true, true, x509.KeyUsageCertSign
	root.PermittedDNSDomainsCritical, root.PermittedDNSDomains = true, cranHosts
	der, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	a := &authority{key: key, pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
	if a.cert, err = x509.ParseCertificate(der); err != nil {
		return nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leaf := template(2, cranHosts[0])
	leaf.DNSNames, leaf.KeyUsage, leaf.ExtKeyUsage = cranHosts, x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err = x509.CreateCertificate(rand.Reader, leaf, a.cert, &leafKey.PublicKey, key)
	if err != nil {
		return nil, err
	}
	a.leaf = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey}
	return a, nil
})

// ArchiveFiles adds the files that make a sandbox use the archives of a date.
// A path after ">>" is added to if it exists, a path after "?" is kept.
func ArchiveFiles(date time.Time, files map[string]string) error {
	ca, err := newAuthority()
	if err != nil {
		return err
	}
	// An old index is out of date by nature. Signatures are still checked.
	files["/etc/apt/apt.conf.d/99sbx-packages"] = "Acquire::Check-Valid-Until \"false\";\n"
	files["?/etc/pip.conf"] = "[global]\nindex-url = http://pypi.org/simple\ntrusted-host = pypi.org\ndisable-pip-version-check = true\n"
	files["?/etc/uv/uv.toml"] = "exclude-newer = \"" + date.UTC().Format(time.RFC3339) + "\"\n"
	files["/usr/local/share/ca-certificates/sbx-packages.crt"] = ca.pem
	files[">>/etc/ssl/certs/ca-certificates.crt"] = ca.pem
	return nil
}

// ---- connections

func hostOnly(h string) string {
	if name, _, err := net.SplitHostPort(h); err == nil {
		return name
	}
	return h
}

// replayed is a connection some bytes of which were read already.
type replayed struct {
	net.Conn
	r io.Reader
}

func (c replayed) Read(b []byte) (int, error) { return c.r.Read(b) }

// firstName reads the name that a client asks for, and keeps what it read.
func firstName(client net.Conn) (name string, secure bool, all net.Conn, err error) {
	client.SetReadDeadline(time.Now().Add(helloTimeout))
	defer client.SetReadDeadline(time.Time{})
	var seen bytes.Buffer
	tee := io.TeeReader(io.LimitReader(client, maxRequestHeader), &seen)
	br := bufio.NewReader(tee)
	first, err := br.Peek(1)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "", false, client, nil // a protocol where the server speaks first
	}
	if err != nil {
		return "", false, nil, err
	}
	if secure = first[0] == 0x16; secure {
		tls.Server(helloConn{Conn: client, r: br}, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			name = h.ServerName
			return nil, errBlocked
		}}).Handshake()
	} else if req, err := http.ReadRequest(br); err == nil {
		name = hostOnly(req.Host)
	}
	return normalize(name), secure, replayed{client, io.MultiReader(&seen, client)}, nil
}

// serveArchive answers a connection for an archive. If it is for another site,
// it gives it back with all its bytes. What the client asks for decides, not the
// address: archives share theirs with other sites, and apt finds it by SRV.
func (g *Gateway) serveArchive(f *flow, client net.Conn) (net.Conn, error) {
	name, secure, conn, err := firstName(client)
	if err != nil {
		return nil, err
	}
	if !archiveHost(name) || secure && !slices.Contains(cranHosts, name) {
		return conn, nil
	}
	if secure {
		conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{g.ca.leaf}, NextProtos: []string{"http/1.1"}})
	}
	served := make(chan struct{})
	l := &oneConn{conn: conn, closed: served}
	srv := &http.Server{ReadHeaderTimeout: helloTimeout, IdleTimeout: time.Minute, MaxHeaderBytes: 64 << 10,
		BaseContext: func(net.Listener) context.Context { return f.ctx },
		ConnState: func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed {
				l.once.Do(func() { close(served) })
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.inspected && !g.prove(f, normalize(hostOnly(r.Host))) {
				http.Error(w, "This host is blocked by the sandbox's network.", http.StatusForbidden)
				return
			}
			g.archive.ServeHTTP(w, r)
		})}
	srv.Serve(l)
	select {
	case <-served:
	case <-f.ctx.Done():
	}
	srv.Close()
	return nil, nil
}

// oneConn is a listener that gives one connection.
type oneConn struct {
	conn   net.Conn
	closed chan struct{}
	once   sync.Once
	given  bool
}

func (l *oneConn) Accept() (net.Conn, error) {
	if l.given {
		return nil, errors.New("only one")
	}
	l.given = true
	return l.conn, nil
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.conn.LocalAddr() }
