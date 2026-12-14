package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"allstar-yaamon/internal/auth"
	"allstar-yaamon/internal/config"
	"allstar-yaamon/internal/db"
)

func prefixes(t *testing.T, list ...string) []netip.Prefix {
	t.Helper()
	p, err := config.ServerConfig{TrustedProxies: list}.TrustedProxyPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// serveVia runs req through trustedProxyMiddleware and returns the request
// the next handler saw.
func serveVia(t *testing.T, trusted []netip.Prefix, identity []string, req *http.Request) *http.Request {
	t.Helper()
	var got *http.Request
	trustedProxyMiddleware(trusted, identity)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
	})).ServeHTTP(httptest.NewRecorder(), req)
	return got
}

func TestForwardedClient(t *testing.T) {
	trusted := prefixes(t, "127.0.0.0/8", "10.0.0.0/8")
	tests := []struct {
		name string
		xff  []string
		xrip string
		want string // "" = none
	}{
		{"single hop", []string{"198.51.100.7"}, "", "198.51.100.7"},
		{"client-supplied prefix is ignored", []string{"203.0.113.9, 198.51.100.7"}, "", "198.51.100.7"},
		{"trusted hops skipped", []string{"198.51.100.7, 10.1.2.3, 127.0.0.1"}, "", "198.51.100.7"},
		{"multiple header lines", []string{"203.0.113.9", "198.51.100.7"}, "", "198.51.100.7"},
		{"all trusted uses leftmost", []string{"10.0.0.5, 10.0.0.6"}, "", "10.0.0.5"},
		{"malformed entry", []string{"198.51.100.7, bogus"}, "", ""},
		{"X-Real-IP fallback", nil, "198.51.100.8", "198.51.100.8"},
		{"IPv6", []string{"2001:db8::7"}, "", "2001:db8::7"},
		{"nothing", nil, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tt.xff {
				h.Add("X-Forwarded-For", v)
			}
			if tt.xrip != "" {
				h.Set("X-Real-IP", tt.xrip)
			}
			got, ok := forwardedClient(h, trusted)
			if tt.want == "" {
				if ok {
					t.Errorf("got %v, want none", got)
				}
				return
			}
			if !ok || got.String() != tt.want {
				t.Errorf("got %v (ok=%v), want %s", got, ok, tt.want)
			}
		})
	}
}

func TestTrustedProxyMiddleware_TrustedPeer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	req.Header.Set("Tailscale-User-Login", "alice@github")

	got := serveVia(t, prefixes(t, "127.0.0.1"), []string{"Tailscale-User-Login"}, req)
	if got.RemoteAddr != "198.51.100.7:0" {
		t.Errorf("RemoteAddr = %q, want 198.51.100.7:0", got.RemoteAddr)
	}
	if got.Header.Get("Tailscale-User-Login") != "alice@github" {
		t.Error("identity header removed from a trusted proxy's request")
	}
}

func TestTrustedProxyMiddleware_UntrustedPeer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.50:5555"
	for _, h := range forwardedHeaders {
		req.Header.Set(h, "198.51.100.7")
	}
	req.Header.Set("Tailscale-User-Login", "alice@github")
	req.Header.Set("X-Auth-Request-Preferred-Username", "jch")

	got := serveVia(t, prefixes(t, "127.0.0.0/8"),
		[]string{"Tailscale-User-Login", "X-Auth-Request-Preferred-Username"}, req)
	if got.RemoteAddr != "192.0.2.50:5555" {
		t.Errorf("RemoteAddr = %q, want the TCP peer 192.0.2.50:5555", got.RemoteAddr)
	}
	for _, h := range append([]string{"Tailscale-User-Login", "X-Auth-Request-Preferred-Username"}, forwardedHeaders...) {
		if v := got.Header.Get(h); v != "" {
			t.Errorf("%s = %q passed through from an untrusted peer", h, v)
		}
	}
}

func TestTrustedProxyMiddleware_IPv4MappedPeer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "[::ffff:127.0.0.1]:5555"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	got := serveVia(t, prefixes(t, "127.0.0.1"), nil, req)
	if got.RemoteAddr != "198.51.100.7:0" {
		t.Errorf("RemoteAddr = %q; IPv4-mapped loopback not treated as trusted", got.RemoteAddr)
	}
}

// A forged Tailscale header sent straight to YAAMon must not log anyone in.
func TestTrustedProxyMiddleware_BlocksForgedTailscaleLogin(t *testing.T) {
	database := newProxyTestDB(t)
	u, err := database.CreateUser(context.Background(), "alice", "hash", db.PermAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetTailscaleLogins(context.Background(), u.ID, []string{"alice@github"}); err != nil {
		t.Fatal(err)
	}
	tsCfg := config.TailscaleAuthConfig{Enabled: true, UserHeader: "Tailscale-User-Login"}

	login := func(peer string) *auth.Session {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("Tailscale-User-Login", "alice@github")
		var sess *auth.Session
		h := trustedProxyMiddleware(prefixes(t, "127.0.0.0/8"), identityHeaders(config.ProxyAuthConfig{}, tsCfg))(
			proxyAuthMiddleware(config.ProxyAuthConfig{}, tsCfg, database)(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					sess = auth.FromContext(r.Context())
				})))
		h.ServeHTTP(httptest.NewRecorder(), req)
		return sess
	}

	if s := login("192.0.2.50:5555"); s != nil {
		t.Errorf("untrusted peer logged in as %q", s.Username)
	}
	if s := login("127.0.0.1:5555"); s == nil || s.Username != "alice" {
		t.Errorf("trusted proxy: session = %+v, want alice", s)
	}
}

func TestIdentityHeaders(t *testing.T) {
	got := identityHeaders(
		config.ProxyAuthConfig{UsernameHeader: "X-U", GroupsHeader: "X-G"},
		config.TailscaleAuthConfig{UserHeader: "T-U", NameHeader: "T-N"})
	want := []string{"X-U", "X-G", "T-U", "T-N"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}
