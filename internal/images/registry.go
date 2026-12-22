package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback" // small images have no CA certificates
)

const (
	maxManifest = 8 << 20
	partSize    = 8 << 20
	userAgent   = "sbx-images/1"
)

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// ---- references

type reference struct{ host, repo, tag, digest string }

var (
	repoRE   = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)
	tagRE    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	hostRE   = regexp.MustCompile(`^(?:[A-Za-z0-9.-]+|\[[0-9a-fA-F:]+\])(?::[0-9]{1,5})?$`)
)

// parseRef follows Docker's rules: the first component is a host only when it
// holds a dot or a port, or is localhost; Docker Hub is the default.
func parseRef(s string) (reference, error) {
	r := reference{host: "docker.io"}
	rest := s
	if name, d, ok := strings.Cut(rest, "@"); ok {
		rest, r.digest = name, d
		if !digestRE.MatchString(d) {
			return r, fmt.Errorf("image %q: only sha256 digests are supported", s)
		}
	}
	if h, p, ok := strings.Cut(rest, "/"); ok && (strings.ContainsAny(h, ".:") || h == "localhost") {
		r.host, rest = h, p
	}
	if i := strings.LastIndexByte(rest, ':'); i >= 0 {
		rest, r.tag = rest[:i], rest[i+1:]
		if !tagRE.MatchString(r.tag) {
			return r, fmt.Errorf("image %q: invalid tag", s)
		}
	}
	if r.host == "index.docker.io" || r.host == "registry-1.docker.io" {
		r.host = "docker.io"
	}
	if r.host == "docker.io" && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	r.repo = rest
	if len(rest) > 255 || !repoRE.MatchString(rest) || !hostRE.MatchString(r.host) {
		return r, fmt.Errorf("image %q: invalid reference", s)
	}
	if r.tag == "" && r.digest == "" {
		r.tag = "latest"
	}
	return r, nil
}

func (r reference) String() string {
	s := r.host + "/" + r.repo
	if r.digest != "" {
		return s + "@" + r.digest // a digest wins over a tag
	}
	return s + ":" + r.tag
}

// ---- client

// StatusError is an HTTP error answered by a registry. The body is left out:
// it comes from an untrusted server.
type StatusError struct {
	Code       int
	Host       string
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	s := fmt.Sprintf("registry %s answered %d %s", e.Host, e.Code, http.StatusText(e.Code))
	if e.Code == http.StatusTooManyRequests {
		s += " (pull rate limit: use credentials or a mirror)"
	}
	return s
}

func statusErr(resp *http.Response) error {
	sec, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return &StatusError{resp.StatusCode, resp.Request.URL.Host, time.Duration(sec) * time.Second}
}

// publicOnly refuses connections to addresses that are not on the public
// internet: the registry host, its token realm and its redirects are all
// chosen by whoever wrote the image reference.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := ap.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() || cgnat.Contains(ip) || nat64.Contains(ip) {
		return fmt.Errorf("refusing to connect to non-public address %s", ip)
	}
	return nil
}

var cgnat, nat64 = netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("64:ff9b::/96")

func newHTTPClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = publicOnly
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           d.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       30 * time.Second,
			DisableCompression:    true,
			// HTTP/2 would put every part on one connection, and CDNs
			// limit the throughput of a connection.
			TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
				return errors.New("refusing a redirect from https to " + req.URL.Scheme)
			}
			return nil
		},
	}
}

// source is one place that serves a repository: the registry or a mirror.
type source struct {
	http       *http.Client
	base       string // https://host
	repo       string
	user, pass string

	mu   sync.Mutex
	auth string
}

func (s *source) get(ctx context.Context, method, path string, h http.Header) (*http.Response, error) {
	s.mu.Lock()
	auth := s.auth
	s.mu.Unlock()
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, s.base+"/v2/"+s.repo+path, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range h {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", userAgent)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 == 2 {
			return resp, nil
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || try > 0 {
			return nil, statusErr(resp)
		}
		if auth, err = s.login(ctx, resp.Header.Get("WWW-Authenticate"), auth); err != nil {
			return nil, err
		}
	}
}

var challengeRE = regexp.MustCompile(`([a-zA-Z_]+)="([^"]*)"`)

// login answers a 401 challenge. refused is the Authorization that got it:
// when another goroutine has replaced it since, that newer one is used.
func (s *source) login(ctx context.Context, challenge, refused string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auth != refused {
		return s.auth, nil
	}
	scheme, params, _ := strings.Cut(challenge, " ")
	if strings.EqualFold(scheme, "Basic") && s.user != "" {
		r := http.Request{Header: http.Header{}}
		r.SetBasicAuth(s.user, s.pass)
		s.auth = r.Header.Get("Authorization")
		return s.auth, nil
	}
	if !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("%s: authentication required", s.base)
	}
	p := map[string]string{}
	for _, m := range challengeRE.FindAllStringSubmatch(params, -1) {
		p[strings.ToLower(m[1])] = m[2]
	}
	u, err := url.Parse(p["realm"])
	if err != nil || u.Host == "" || (u.Scheme != "https" && strings.HasPrefix(s.base, "https:")) {
		return "", fmt.Errorf("%s: invalid token realm", s.base)
	}
	q := u.Query()
	q.Set("scope", "repository:"+s.repo+":pull")
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	if s.user != "" {
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", statusErr(resp)
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return "", fmt.Errorf("%s: bad token answer: %w", s.base, err)
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	if t.Token == "" {
		return "", fmt.Errorf("%s: empty token", s.base)
	}
	s.auth = "Bearer " + t.Token
	return s.auth, nil
}

// remote is a repository with its sources in order of preference.
type remote struct {
	sources []*source
	conns   chan struct{} // bounds the downloads of the whole Store
}

func retryable(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == 429 || se.Code >= 500 || se.Code == 408 || se.Code == 403
	}
	return true
}

// each runs f on every source until one answers, with a second and a third
// round for errors that may pass.
func (r *remote) each(ctx context.Context, f func(*source) error) error {
	var first error
	for round := range 3 {
		again := false
		for i, s := range r.sources {
			err := f(s)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if first == nil {
				first = err // the registry's own error says more than a mirror's
			}
			if retryable(err) {
				again = true
			} else if i == 0 {
				return err // a clear answer (404, 401): a mirror has nothing to add
			}
		}
		if !again || round == 2 {
			break
		}
		select {
		case <-time.After(time.Duration(300<<(2*round)) * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return first
}

func digestOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// manifest fetches a manifest by tag or digest and returns it with its digest.
func (r *remote) manifest(ctx context.Context, ref string) (body []byte, digest string, err error) {
	err = r.each(ctx, func(s *source) error {
		resp, err := s.get(ctx, "GET", "/manifests/"+ref, http.Header{"Accept": {manifestTypes}})
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if body, err = readMax(resp.Body, maxManifest); err != nil {
			return err
		}
		digest = digestOf(body)
		want := ref
		if !strings.HasPrefix(ref, "sha256:") {
			want = resp.Header.Get("Docker-Content-Digest")
		}
		if strings.HasPrefix(want, "sha256:") && want != digest {
			return fmt.Errorf("manifest %s: digest mismatch, got %s", want, digest)
		}
		return nil
	})
	return body, digest, err
}

// head resolves a tag without downloading: Docker Hub does not count it as a pull.
func (r *remote) head(ctx context.Context, tag string) (digest string, err error) {
	err = r.each(ctx, func(s *source) error {
		resp, err := s.get(ctx, "HEAD", "/manifests/"+tag, http.Header{"Accept": {manifestTypes}})
		if err != nil {
			return err
		}
		resp.Body.Close()
		if digest = resp.Header.Get("Docker-Content-Digest"); !digestRE.MatchString(digest) {
			return errors.New("no digest in the answer")
		}
		return nil
	})
	return digest, err
}

func readMax(r io.Reader, n int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, n+1))
	if err == nil && int64(len(b)) > n {
		err = fmt.Errorf("answer larger than %d bytes", n)
	}
	return b, err
}

func (r *remote) smallBlob(ctx context.Context, d descriptor) (b []byte, err error) {
	if d.Size > maxManifest {
		return nil, fmt.Errorf("blob %s: too large (%d bytes)", d.Digest, d.Size)
	}
	err = r.each(ctx, func(s *source) error {
		resp, err := s.get(ctx, "GET", "/blobs/"+d.Digest, nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if b, err = readMax(resp.Body, maxManifest); err == nil && digestOf(b) != d.Digest {
			err = fmt.Errorf("blob %s: digest mismatch", d.Digest)
		}
		return err
	})
	return b, err
}

// ---- layers: one ordered stream made of parts fetched in parallel

// blob streams a layer. Parts of partSize are fetched with Range requests by up
// to `parallel` goroutines and handed over in order. Digest and size are
// checked at the end: Read returns io.EOF only for the right content.
func (r *remote) blob(ctx context.Context, d descriptor, parallel int) *blobReader {
	ctx, cancel := context.WithCancel(ctx)
	b := &blobReader{ctx: ctx, cancel: cancel, want: d.Digest, h: sha256.New()}
	n := int((d.Size + partSize - 1) / partSize)
	b.parts = make(chan chan part, max(parallel-1, 0)) // with the one being read: the window
	go func() {
		defer close(b.parts)
		for i := range n {
			c := make(chan part, 1)
			select {
			case b.parts <- c:
			case <-ctx.Done():
				return
			}
			go func() {
				off := int64(i) * partSize
				buf, err := r.part(ctx, d, off, min(partSize, d.Size-off))
				c <- part{buf, err}
			}()
		}
	}()
	return b
}

type part struct {
	b   []byte
	err error
}

type hashWriter interface {
	io.Writer
	Sum([]byte) []byte
}

type blobReader struct {
	ctx    context.Context
	cancel context.CancelFunc
	parts  chan chan part
	cur    []byte
	buf    []byte
	h      hashWriter
	want   string
	err    error
}

var partPool = sync.Pool{New: func() any { return make([]byte, partSize) }}

func (b *blobReader) Read(p []byte) (int, error) {
	for len(b.cur) == 0 {
		if b.err != nil {
			return 0, b.err
		}
		if b.buf != nil {
			partPool.Put(b.buf[:cap(b.buf)]) //nolint:staticcheck
			b.buf = nil
		}
		c, ok := <-b.parts
		if !ok {
			if b.err = b.ctx.Err(); b.err != nil {
				continue
			}
			b.err = io.EOF
			if got := "sha256:" + hex.EncodeToString(b.h.Sum(nil)); got != b.want {
				b.err = fmt.Errorf("blob %s: digest mismatch, got %s", b.want, got)
			}
			continue
		}
		pt := <-c
		if pt.err != nil {
			b.err = pt.err
			continue
		}
		b.h.Write(pt.b)
		b.cur, b.buf = pt.b, pt.b
	}
	n := copy(p, b.cur)
	b.cur = b.cur[n:]
	return n, nil
}

func (b *blobReader) Close() { b.cancel() }

func (r *remote) part(ctx context.Context, d descriptor, off, size int64) ([]byte, error) {
	select {
	case r.conns <- struct{}{}:
		defer func() { <-r.conns }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	buf := partPool.Get().([]byte)[:size]
	err := r.each(ctx, func(s *source) error {
		h := http.Header{}
		if size < d.Size {
			h.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+size-1))
		}
		resp, err := s.get(ctx, "GET", "/blobs/"+d.Digest, h)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && off > 0 { // no Range support: skip to our part
			if _, err := io.CopyN(io.Discard, resp.Body, off); err != nil {
				return err
			}
		}
		// A stalled CDN connection must not hang the pull.
		t := time.AfterFunc(60*time.Second, func() { resp.Body.Close() })
		defer t.Stop()
		_, err = io.ReadFull(resp.Body, buf)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", d.Digest, err)
	}
	return buf, nil
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	} `json:"platform"`
}

func (d descriptor) check() error {
	if !digestRE.MatchString(d.Digest) || d.Size < 0 || d.Size > 1<<40 {
		return fmt.Errorf("invalid descriptor %.80q (%d bytes)", d.Digest, d.Size)
	}
	return nil
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        descriptor   `json:"config"`
	Layers        []descriptor `json:"layers"`
	Manifests     []descriptor `json:"manifests"`
}

func parseManifest(b []byte) (m manifest, err error) {
	if err = json.NewDecoder(bytes.NewReader(b)).Decode(&m); err != nil {
		return m, fmt.Errorf("bad manifest: %w", err)
	}
	if m.SchemaVersion != 2 {
		return m, fmt.Errorf("manifest schema %d is not supported", m.SchemaVersion)
	}
	if len(m.Layers) > 1000 || len(m.Manifests) > 1000 {
		return m, errors.New("manifest has too many entries")
	}
	for _, d := range append(append([]descriptor{}, m.Layers...), m.Manifests...) {
		if err = d.check(); err != nil {
			return m, err
		}
	}
	if len(m.Manifests) == 0 {
		err = m.Config.check()
	}
	return m, err
}
