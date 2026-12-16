package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestGenerateSecret(t *testing.T) {
	a, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GenerateSecret()
	raw, err := base64.StdEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Fatalf("secret %q decodes to %d bytes (err %v), want 32", a, len(raw), err)
	}
	if a == b {
		t.Fatal("two secrets are equal")
	}
}

func TestIsSecureSetsCookieFlag(t *testing.T) {
	for _, secure := range []bool{false, true} {
		m := NewManager([]byte("k"), secure)
		if m.IsSecure() != secure {
			t.Fatalf("IsSecure() = %v, want %v", m.IsSecure(), secure)
		}
		w := httptest.NewRecorder()
		if err := m.SetSession(w, 1, "u", "admin", "", ""); err != nil {
			t.Fatal(err)
		}
		if c := w.Result().Cookies()[0]; c.Secure != secure {
			t.Fatalf("cookie Secure = %v, want %v", c.Secure, secure)
		}
	}
}

func TestSetLoginURL(t *testing.T) {
	m := newManager()
	m.SetLoginURL("/yaamon/login")
	h := m.RequirePermission("readonly")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler reached without a session")
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/yaamon/dashboard", nil))
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/yaamon/login?next=") {
		t.Fatalf("Location %q, want /yaamon/login?next=...", loc)
	}
}

// signedToken signs an arbitrary payload the way SetSession does.
func signedToken(m *Manager, encoded string) string {
	return encoded + "." + m.sign(encoded)
}

func TestParseTokenRejects(t *testing.T) {
	m := newManager()
	expired, _ := json.Marshal(Session{UserID: 1, Username: "u", Expires: time.Now().Add(-time.Minute).Unix()})
	tests := map[string]string{
		"no separator":       "abc",
		"bad signature":      "abc.def",
		"signed bad base64":  signedToken(m, "!!!"),
		"signed bad json":    signedToken(m, base64.RawURLEncoding.EncodeToString([]byte("{"))),
		"signed but expired": signedToken(m, base64.RawURLEncoding.EncodeToString(expired)),
	}
	for name, token := range tests {
		if s := m.parseToken(token); s != nil {
			t.Errorf("%s: parsed %+v, want nil", name, s)
		}
	}
	valid, _ := json.Marshal(Session{UserID: 2, Username: "v", Expires: time.Now().Add(time.Minute).Unix()})
	if s := m.parseToken(signedToken(m, base64.RawURLEncoding.EncodeToString(valid))); s == nil || s.Username != "v" {
		t.Fatalf("valid token parsed as %+v", s)
	}
}

func TestMiddleware(t *testing.T) {
	m := newManager()
	var got *Session
	h := m.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = FromContext(r.Context())
	}))

	// Cookie session is injected.
	h.ServeHTTP(httptest.NewRecorder(), sessionRequest(t, m, 5, "cookie", "readonly"))
	if got == nil || got.Username != "cookie" {
		t.Fatalf("session %+v, want the cookie user", got)
	}

	// A session already in the context (proxy auth) is kept.
	r := sessionRequest(t, m, 5, "cookie", "readonly")
	r = r.WithContext(WithSession(r.Context(), &Session{Username: "proxy"}))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got == nil || got.Username != "proxy" {
		t.Fatalf("session %+v, want the proxy user", got)
	}

	// No cookie, no session.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if got != nil {
		t.Fatalf("session %+v, want nil", got)
	}
}

// The login redirect carries the whole original URI, query included, as
// one escaped next parameter.
func TestLoginRedirectEscapesNext(t *testing.T) {
	m := newManager()
	h := m.RequirePermission("readonly")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler reached without a session")
	}))
	const orig = "/graph/2000?from=a&to=b"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", orig, nil))
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	if got := q.Get("next"); got != orig || len(q) != 1 {
		t.Fatalf("Location %q: next %q, params %v", w.Header().Get("Location"), got, q)
	}
}
