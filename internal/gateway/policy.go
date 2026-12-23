package gateway

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Policy says what a sandbox may reach.
//
//   - "all": the internet. Private ranges stay closed, except the Hub and what
//     Allow lists.
//   - "none": nothing, not even DNS.
//   - "allow": only what Allow lists.
//
// Allow entries:
//   - "host" or "*.host": TCP 80 and 443. The wildcard does not match host itself.
//   - "host:port", "*.host:port": that TCP port.
//   - "1.2.3.4", "10.0.0.0/8", with an optional ":port": TCP and UDP.
type Policy struct {
	Mode  string   `json:"mode"`
	Allow []string `json:"allow,omitempty"`
}

// Validate reports the first error of the policy.
func (p Policy) Validate() error {
	_, err := compile(p, nil)
	return err
}

type hostRule struct {
	name     string // lower case, without "*." and the final dot
	wildcard bool
	port     uint16 // 0: 80 and 443
}

type cidrRule struct {
	prefix netip.Prefix
	port   uint16 // 0: any
}

type rules struct {
	mode   string
	hosts  []hostRule
	cidrs  []cidrRule
	search []string // DNS search domains of the host: names private to the cluster
}

func compile(p Policy, search []string) (*rules, error) {
	r := &rules{mode: p.Mode, search: search}
	switch p.Mode {
	case "all", "none", "allow":
	default:
		b, _ := json.Marshal(p.Mode)
		return nil, fmt.Errorf("network policy: unknown mode %s (all, none or allow)", b)
	}
	for _, entry := range p.Allow {
		if err := r.add(strings.TrimSpace(entry)); err != nil {
			return nil, fmt.Errorf("network policy: %q: %w", entry, err)
		}
	}
	return r, nil
}

func (r *rules) add(entry string) error {
	target, port := entry, uint16(0)
	if strings.Count(entry, ":") > 1 {
		return fmt.Errorf("IPv6 is not supported, and URLs are not hosts")
	}
	if host, s, ok := strings.Cut(entry, ":"); ok {
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil || n == 0 {
			return fmt.Errorf("invalid port %q", s)
		}
		target, port = host, uint16(n)
	}
	if prefix, err := netip.ParsePrefix(target); err == nil {
		r.cidrs = append(r.cidrs, cidrRule{prefix.Masked(), port})
		return nil
	}
	if addr, err := netip.ParseAddr(target); err == nil {
		r.cidrs = append(r.cidrs, cidrRule{netip.PrefixFrom(addr, addr.BitLen()), port})
		return nil
	}
	name, wildcard := strings.CutPrefix(target, "*.")
	name = normalize(name)
	if !validHost(name) {
		return fmt.Errorf("not a host, *.host, IPv4 address or CIDR")
	}
	r.hosts = append(r.hosts, hostRule{name, wildcard, port})
	return nil
}

func validHost(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	// All-numeric names are mistyped addresses ("10.0.0").
	return strings.Trim(s, "0123456789.") != ""
}

func normalize(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

// hubDomains answer with private addresses inside a Job, so they are the one
// built-in exception to the closed private ranges.
var hubDomains = []string{"huggingface.co", "hf.co"}

func under(name, domain string) bool {
	return name == domain || strings.HasSuffix(name, "."+domain)
}

func isHub(name string) bool {
	for _, d := range hubDomains {
		if under(name, d) {
			return true
		}
	}
	return false
}

// internal reports whether name only exists in the cluster of the Job.
func (r *rules) internal(name string) bool {
	for _, d := range r.search {
		if under(name, d) {
			return true
		}
	}
	return false
}

func webPort(port uint16) bool { return port == 80 || port == 443 }

// hostAllowed reports whether a rule covers name on port (0: on any port).
// exact is true when a rule without a wildcard does.
func (r *rules) hostAllowed(name string, port uint16) (ok, exact bool) {
	name = normalize(name)
	for _, h := range r.hosts {
		if port != 0 && h.port != port && !(h.port == 0 && webPort(port)) {
			continue
		}
		switch {
		case h.wildcard:
			ok = ok || strings.HasSuffix(name, "."+h.name)
		case name == h.name:
			return true, true
		default:
			// A network group alias: "master" is asked as "master.<search domain>".
			for _, d := range r.search {
				if name == h.name+"."+d {
					return true, true
				}
			}
		}
	}
	return ok, false
}

// resolvable reports whether the sandbox may ask for name.
func (r *rules) resolvable(name string) bool {
	switch ok, _ := r.hostAllowed(name, 0); {
	case r.mode == "none":
		return false
	case ok:
		return true
	default:
		return r.mode == "all" && !r.internal(normalize(name))
	}
}

// nameAllowed reports whether a connection to port may use name, given that it
// goes to a private address or not.
func (r *rules) nameAllowed(name string, port uint16, private bool) bool {
	if r.mode == "none" {
		return false
	}
	ok, exact := r.hostAllowed(name, port)
	hub := isHub(normalize(name))
	if r.mode == "all" && hub && webPort(port) {
		return true
	}
	// Whoever owns a zone under a wildcard chooses its addresses: only an exact
	// name opens a private one.
	return ok && (!private || exact || hub)
}

type verdict int

const (
	deny    verdict = iota
	inspect         // allowed because of a host name: the client must prove it
	allow
)

func (v verdict) String() string { return [...]string{"deny", "inspect", "allow"}[v] }

// decide applies the policy to a destination. names are the names that the
// gateway itself resolved to dst.
func (r *rules) decide(udp bool, dst netip.AddrPort, names []string) verdict {
	ip := dst.Addr()
	if r.mode == "none" || neverReachable(ip) {
		return deny
	}
	for _, c := range r.cidrs {
		if c.prefix.Contains(ip) && (c.port == 0 || c.port == dst.Port()) {
			return allow
		}
	}
	private := isPrivate(ip)
	if r.mode == "all" && !private {
		return allow
	}
	if udp {
		return deny
	}
	for _, name := range names {
		if r.nameAllowed(name, dst.Port(), private) {
			return inspect
		}
	}
	return deny
}

func prefixes(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

var (
	// No policy opens these: "this host" (Linux connects 0.0.0.0/8 to
	// loopback), loopback, link-local (cloud metadata, node agents), the
	// sandbox's own link, multicast and reserved.
	never = prefixes("0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "192.0.2.0/24", "224.0.0.0/4", "240.0.0.0/4")
	// Closed unless the policy names them: other tenants, cluster services.
	private = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "198.18.0.0/15", "192.0.0.0/24")
)

func in(list []netip.Prefix, ip netip.Addr) bool {
	for _, p := range list {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func neverReachable(ip netip.Addr) bool { return !ip.Is4() || in(never, ip) }
func isPrivate(ip netip.Addr) bool      { return in(private, ip) }
