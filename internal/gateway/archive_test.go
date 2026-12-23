package gateway

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeWeb map[string]string // URL → body

func (f fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := f[r.URL.String()]
	code := 200
	if !ok {
		code = 404
	} else if body == "busy" {
		code, f[r.URL.String()] = 429, "at last"
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const pypiJSON = `{"name":"x","files":[
{"filename":"x-1.tar.gz","url":"https://files/x-1.tar.gz","hashes":{"sha256":"aa"},"requires-python":">=3.8","upload-time":"2025-01-01T00:00:00.5Z","core-metadata":{"sha256":"bb"},"yanked":false},
{"filename":"x-2.tar.gz","url":"https://files/x-2.tar.gz","hashes":{},"upload-time":"2025-02-01T00:00:00Z","core-metadata":false,"yanked":"broken"},
{"filename":"x-3.tar.gz","url":"https://files/x-3.tar.gz","hashes":{},"upload-time":"2025-12-01T00:00:00Z","yanked":false}]}`

func archiveWorld(t *testing.T, p Policy) (*world, *Archive) {
	w := newWorld(t, p)
	a := NewArchive(time.Date(2025, 10, 31, 0, 0, 0, 0, time.UTC))
	a.pause = 0
	a.client.Transport = fakeWeb{
		"https://snapshot.debian.org/archive/debian/20251031T000000Z/dists/x/InRelease": "old index",
		"http://deb.debian.org/debian/pool/late.deb":                                    "live file",
		"http://deb.debian.org/debian/dists/new/InRelease":                              "live index",
		"https://snapshot.ubuntu.com/ubuntu/20251031T000000Z/dists/a?q=1":               "busy",
		"https://packagemanager.posit.co/cran/2025-10-31/src/contrib/PACKAGES":          "old CRAN",
		"https://pypi.org/simple/x/":                                                    pypiJSON,
	}
	ca, err := newAuthority()
	if err != nil {
		t.Fatal(err)
	}
	w.g.archive, w.g.ca = a, ca
	return w, a
}

func TestArchive(t *testing.T) {
	w, _ := archiveWorld(t, Policy{Mode: "all"})
	for _, h := range []string{"deb.debian.org", "archive.ubuntu.com", "pypi.org", "cran.r-project.org", "other.org"} {
		w.zone.set(h, "151.101.0.1") // all on one address, as on a CDN
	}
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(live, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { io.WriteString(rw, "live "+r.Host) }))
	w.servers.set("151.101.0.1:80", live.Addr().String())
	w.servers.set("151.101.0.1:443", live.Addr().String())
	get := func(host, path string) (int, string) {
		t.Helper()
		c, err := w.connect(host, 80)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return ask(t, c, host, path)
	}
	if c, err := w.dial("151.101.0.1:80"); err != nil { // an address that no lookup gave
		t.Fatal(err)
	} else if code, body := ask(t, c, "deb.debian.org", "/debian/dists/x/InRelease"); code != 200 || body != "old index" {
		t.Errorf("by address: %d %q", code, body)
	}
	for _, c := range []struct {
		host, path string
		code       int
		body       string
	}{
		{"deb.debian.org", "/debian/dists/x/InRelease", 200, "old index"},
		{"deb.debian.org", "/debian/pool/late.deb", 200, "live file"},
		{"deb.debian.org", "/debian/dists/new/InRelease", 404, ""}, // never a live index
		{"archive.ubuntu.com", "/ubuntu/dists/a?q=1", 200, "at last"},
		{"other.org", "/", 200, "live other.org"},
	} {
		if code, body := get(c.host, c.path); code != c.code || body != c.body {
			t.Errorf("%s%s: %d %q", c.host, c.path, code, body)
		}
	}
	_, page := get("pypi.org", "/simple/x/")
	for text, want := range map[string]bool{"x-1.tar.gz#sha256=aa": true, "&gt;=3.8": true, `data-core-metadata="sha256=bb"`: true, "x-2.tar.gz": true, "data-yanked": true, "x-3": false} {
		if strings.Contains(page, text) != want {
			t.Errorf("%q in the listing: want %v\n%s", text, want, page)
		}
	}

	pool := x509.NewCertPool()
	pool.AddCert(w.g.ca.cert)
	c, err := w.connect("cran.r-project.org", 443)
	if err != nil {
		t.Fatal(err)
	}
	s := tls.Client(c, &tls.Config{ServerName: "cran.r-project.org", RootCAs: pool})
	if code, body := ask(t, s, "cran.r-project.org", "/src/contrib/PACKAGES"); code != 200 || body != "old CRAN" {
		t.Errorf("CRAN: %d %q", code, body)
	}
}

func TestArchiveObeysPolicy(t *testing.T) {
	w, _ := archiveWorld(t, Policy{Mode: "allow", Allow: []string{"other.org", "deb.debian.org"}})
	w.zone.set("deb.debian.org", "151.101.0.1")
	w.zone.set("pypi.org", "151.101.0.1")
	live, _ := net.Listen("tcp", "127.0.0.1:0")
	w.servers.set("151.101.0.1:80", live.Addr().String())
	for host, want := range map[string]int{"deb.debian.org": 200, "pypi.org": 403} {
		c, err := w.connect("deb.debian.org", 80)
		if err != nil {
			t.Fatal(err)
		}
		path := "/debian/dists/x/InRelease"
		if host == "pypi.org" {
			path = "/simple/x/"
		}
		if code, _ := ask(t, c, host, path); code != want {
			t.Errorf("%s: %d, want %d", host, code, want)
		}
		c.Close()
	}
}

func (w *world) connect(host string, port int) (net.Conn, error) {
	ip, _ := w.lookup(host)
	return w.dial(fmt.Sprintf("%s:%d", ip, port))
}

func ask(t *testing.T, c net.Conn, host, path string) (int, string) {
	t.Helper()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: "+host+"\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(host, err)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		return resp.StatusCode, ""
	}
	return 200, string(b)
}
