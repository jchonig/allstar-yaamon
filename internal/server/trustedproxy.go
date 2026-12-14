package server

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"

	"allstar-yaamon/internal/config"
)

// forwardedHeaders are the headers a reverse proxy uses to describe the
// original request. They are only meaningful when a trusted proxy set them.
var forwardedHeaders = []string{
	"X-Forwarded-For",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"X-Real-IP",
	"True-Client-IP",
}

func isTrusted(trusted []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// peerAddr returns the IP of the TCP peer from r.RemoteAddr.
func peerAddr(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// forwardedClient finds the original client address in headers set by a
// trusted proxy. X-Forwarded-For is read right to left, skipping trusted
// proxies, so a client cannot choose its address by sending its own
// X-Forwarded-For through the proxy. X-Real-IP is the fallback.
func forwardedClient(h http.Header, trusted []netip.Prefix) (netip.Addr, bool) {
	var hops []string
	for _, v := range h.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}, false // malformed chain: don't guess
		}
		a = a.Unmap()
		if i == 0 || !isTrusted(trusted, a) {
			return a, true
		}
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(h.Get("X-Real-IP"))); err == nil {
		return a.Unmap(), true
	}
	return netip.Addr{}, false
}

// identityHeaders returns the configured proxy-auth and Tailscale headers,
// which carry a user identity and must only be accepted from a trusted proxy.
func identityHeaders(p config.ProxyAuthConfig, t config.TailscaleAuthConfig) []string {
	var out []string
	for _, h := range []string{p.UsernameHeader, p.GroupsHeader, t.UserHeader, t.NameHeader, t.AvatarHeader} {
		if h != "" {
			out = append(out, h)
		}
	}
	return out
}

// trustedProxyMiddleware replaces chi's RealIP. For requests from a trusted
// proxy it sets r.RemoteAddr to the forwarded client address. For anyone
// else it removes the forwarded and identity headers, so a client that
// reaches YAAMon directly can neither choose the address the login rate
// limiter sees nor log in as someone else through proxy or Tailscale auth.
func trustedProxyMiddleware(trusted []netip.Prefix, identity []string) func(http.Handler) http.Handler {
	var warned atomic.Bool
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			peer := peerAddr(r.RemoteAddr)
			if peer.IsValid() && isTrusted(trusted, peer) {
				if client, ok := forwardedClient(r.Header, trusted); ok {
					r.RemoteAddr = net.JoinHostPort(client.String(), "0")
				}
				next.ServeHTTP(w, r)
				return
			}

			for _, h := range forwardedHeaders {
				r.Header.Del(h)
			}
			for _, h := range identity {
				if r.Header.Get(h) == "" {
					continue
				}
				r.Header.Del(h)
				if warned.CompareAndSwap(false, true) {
					slog.Warn("ignoring identity header from a peer that is not a trusted proxy; "+
						"if this is your reverse proxy, add its address to server.trusted_proxies",
						"header", h, "peer", peer)
				} else {
					slog.Debug("ignoring identity header from untrusted peer", "header", h, "peer", peer)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
