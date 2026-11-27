package server

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// hostGuard rejects requests whose Host header is not one the server answers
// to. This blocks DNS rebinding: a page on another domain that resolves to an
// address of this Mac still sends its own domain name as Host. The rule is in
// hostAllowed.
func (m *Manager) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !m.hostAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "host not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostRefresh is how long the computed host list is trusted before a miss
// recomputes it (interface addresses change with the network).
const hostRefresh = 30 * time.Second

// hostRule is the set of non-loopback Host values the server answers to while
// it listens on a network address.
type hostRule struct {
	mu    sync.Mutex
	names map[string]bool
	built time.Time
}

// hostAllowed is the Host header rule:
//   - A loopback name (localhost, 127.0.0.0/8, ::1) is always allowed.
//   - While the active listen address is loopback, nothing else is.
//   - While it is not, also allowed: the host part of the listen address (when
//     it is not a wildcard), every IP address of this Mac's interfaces, and
//     this Mac's hostname, its short form and the short form with ".local".
//
// Names compare without case and without the port. Anything else is refused.
func (m *Manager) hostAllowed(hostport string) bool {
	if isLoopbackHost(hostport) {
		return true
	}
	if !listenExposed(m.listen) {
		return false
	}
	host := hostOnly(hostport)
	if host == "" {
		return false
	}
	if m.hosts.has(host) {
		return true
	}
	// A miss: the network may have changed since the list was built.
	if m.hosts.stale() {
		m.refreshHosts()
		return m.hosts.has(host)
	}
	return false
}

// refreshHosts rebuilds the allowed host list from the active listen address,
// the interfaces and the hostname. ListenAndServe calls it at start.
func (m *Manager) refreshHosts() {
	names := map[string]bool{}
	if host, _, err := net.SplitHostPort(m.listen); err == nil && host != "" {
		if ip := net.ParseIP(host); ip == nil || !ip.IsUnspecified() {
			names[normalizeHost(host)] = true
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				names[normalizeHost(n.IP.String())] = true
			}
		}
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		short, _, _ := strings.Cut(h, ".")
		names[h] = true
		names[short] = true
		names[short+".local"] = true
	}
	m.hosts.mu.Lock()
	m.hosts.names, m.hosts.built = names, time.Now()
	m.hosts.mu.Unlock()
}

func (h *hostRule) has(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.names[normalizeHost(host)]
}

func (h *hostRule) stale() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return time.Since(h.built) > hostRefresh
}

// hostOnly returns the host part of a Host header value, without the port or
// the brackets of an IPv6 literal.
func hostOnly(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	return host
}

// normalizeHost lower-cases a name and writes an IP in its canonical form.
func normalizeHost(host string) string {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return strings.ToLower(host)
}

// originGuard rejects state-changing requests whose Origin header differs from
// the Host header, which is what a cross-site form or script sends. Requests
// with no Origin (curl, scripts) pass.
func originGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			// Safe methods change no state.
		default:
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(u.Host, r.Host) {
					writeError(w, http.StatusForbidden, "cross-origin request forbidden")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether a Host header value (name, name:port,
// ip, or [ip]:port) names the loopback interface.
func isLoopbackHost(hostport string) bool {
	return isLoopbackName(hostOnly(hostport))
}

// isLoopbackName reports whether host is "localhost" or a loopback IP literal.
func isLoopbackName(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
