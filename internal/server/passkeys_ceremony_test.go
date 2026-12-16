package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	wawebauthn "github.com/go-webauthn/webauthn/webauthn"

	"allstar-yaamon/internal/config"
	"allstar-yaamon/internal/db"
)

// passkeyEnv is an apiEnv with WebAuthn on and user 1 ("alice").
func passkeyEnv(t *testing.T) *apiEnv {
	t.Helper()
	e := newAPIEnv(t)
	e.s.initWebAuthn()
	if e.s.webAuthn == nil {
		t.Fatal("WebAuthn not initialised")
	}
	seedUser(t, e.db, "alice", "password123", db.PermReadOnly)
	return e
}

// waCookie returns the WebAuthn ceremony cookie w set.
func waCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == waCookieName && c.Value != "" {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", waCookieName, w.Result().Cookies())
	return nil
}

func TestPasskeyLoginCeremony(t *testing.T) {
	e := passkeyEnv(t)
	begin := httptest.NewRequest("POST", "/", nil)
	begin.Header.Set("Origin", "https://yaamon.example:8443")
	w := call(e.s.handleAPIPasskeysLoginBegin, begin)
	wantStatus(t, w, http.StatusOK)
	var opts map[string]map[string]any
	decode(t, w, &opts)
	if opts["publicKey"]["rpId"] != "yaamon.example" || opts["publicKey"]["challenge"] == "" {
		t.Fatalf("options %v", opts)
	}
	cookie := waCookie(t, w)

	// A bogus assertion fails; the session is used up either way.
	finish := func(body string, c *http.Cookie) int {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if c != nil {
			r.AddCookie(c)
		}
		return call(e.s.handleAPIPasskeysLoginFinish, r).Code
	}
	if code := finish("{}", cookie); code != http.StatusUnauthorized {
		t.Fatalf("bogus assertion: %d", code)
	}
	if code := finish("{}", cookie); code != http.StatusBadRequest {
		t.Fatalf("reused session: %d", code)
	}
	if code := finish("{}", nil); code != http.StatusBadRequest {
		t.Fatalf("no cookie: %d", code)
	}
}

func TestPasskeyRegistrationCeremony(t *testing.T) {
	e := passkeyEnv(t)
	w := call(e.s.handleAPIPasskeysRegisterBegin, e.req("readonly", "POST", "/", nil))
	wantStatus(t, w, http.StatusOK)
	var opts map[string]map[string]any
	decode(t, w, &opts)
	if user, _ := opts["publicKey"]["user"].(map[string]any); user["name"] != "alice" {
		t.Fatalf("options %v", opts)
	}
	cookie := waCookie(t, w)

	// A registration session can't finish a login.
	r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	r.AddCookie(cookie)
	wantStatus(t, call(e.s.handleAPIPasskeysLoginFinish, r), http.StatusBadRequest)

	w = call(e.s.handleAPIPasskeysRegisterBegin, e.req("readonly", "POST", "/", nil))
	r = e.req("readonly", "POST", "/", "{}")
	r.AddCookie(waCookie(t, w))
	wantStatus(t, call(e.s.handleAPIPasskeysRegisterFinish, r), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIPasskeysRegisterFinish, e.req("readonly", "POST", "/", "{}")), http.StatusBadRequest)

	// A session for a deleted user can't begin.
	if err := e.db.DeleteUser(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(e.s.handleAPIPasskeysRegisterBegin, e.req("readonly", "POST", "/", nil)), http.StatusInternalServerError)
}

func TestPasskeyStoredSessions(t *testing.T) {
	e := passkeyEnv(t)
	ctx := context.Background()
	sd, _ := json.Marshal(wawebauthn.SessionData{Challenge: "x"})
	store := func(id, rpid, origin, sessionJSON string, exp time.Time) *http.Cookie {
		if err := e.db.CreateWebAuthnSession(ctx, id, "login", rpid, origin, nil, sessionJSON, exp); err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: waCookieName, Value: id}
	}
	finish := func(c *http.Cookie) int {
		r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
		r.AddCookie(c)
		return call(e.s.handleAPIPasskeysLoginFinish, r).Code
	}

	if code := finish(store("expired", "localhost", "http://localhost", string(sd), time.Now().Add(-time.Minute))); code != http.StatusBadRequest {
		t.Fatalf("expired: %d", code)
	}
	if code := finish(store("badjson", "localhost", "http://localhost", "{", time.Now().Add(time.Minute))); code != http.StatusBadRequest {
		t.Fatalf("bad session JSON: %d", code)
	}
	if code := finish(store("noorigin", "", "", string(sd), time.Now().Add(time.Minute))); code != http.StatusInternalServerError {
		t.Fatalf("no origin: %d", code)
	}
}

func TestRequestOriginRPID(t *testing.T) {
	e := newAPIEnv(t)
	tests := []struct {
		name, origin, host string
		tls                bool
		wantOrigin, wantID string
	}{
		{"origin header", "https://a.example:8443", "", false, "https://a.example:8443", "a.example"},
		{"host", "", "b.example:8080", false, "http://b.example:8080", "b.example"},
		{"host over TLS", "", "c.example", true, "https://c.example", "c.example"},
		{"bad origin", "%zz", "", false, "http://localhost", "localhost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Host = tt.host
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}
			if o, id := e.s.requestOriginRPID(r); o != tt.wantOrigin || id != tt.wantID {
				t.Fatalf("got %q %q", o, id)
			}
		})
	}

	// Configured values win, and the pre-built instance is used.
	e.s.cfg.WebAuthn = config.WebAuthnConfig{RPID: "cfg.example", RPOrigins: []string{"https://cfg.example"}}
	e.s.initWebAuthn()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://other.example")
	if o, id := e.s.requestOriginRPID(r); o != "https://cfg.example" || id != "cfg.example" {
		t.Fatalf("configured: %q %q", o, id)
	}
	if wa, err := e.s.webAuthnForRequest(r); err != nil || wa != e.s.webAuthn {
		t.Fatalf("webAuthnForRequest: %v, %v", wa, err)
	}
}

func TestInitWebAuthn(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Config
		want []string
	}{
		{"defaults", config.Config{Server: config.ServerConfig{HTTPPort: 80}, TLS: config.TLSConfig{Mode: "disabled"}}, []string{"http://localhost"}},
		{"http port", config.Config{Server: config.ServerConfig{HTTPPort: 8080}, TLS: config.TLSConfig{Mode: "disabled"}}, []string{"http://localhost:8080"}},
		{"acme", config.Config{Server: config.ServerConfig{HTTPSPort: 443}, TLS: config.TLSConfig{Mode: "acme", ACMEDomain: "n.example"}}, []string{"https://n.example"}},
		{"https port", config.Config{Server: config.ServerConfig{HTTPSPort: 8443}, TLS: config.TLSConfig{Mode: "self_signed"}}, []string{"https://localhost:8443"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{cfg: &tt.cfg}
			s.initWebAuthn()
			if s.webAuthn == nil || strings.Join(s.webAuthn.Config.RPOrigins, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("origins %v, want %v", s.webAuthn.Config.RPOrigins, tt.want)
			}
		})
	}

	// An invalid origin leaves passkeys off.
	s := &Server{cfg: &config.Config{WebAuthn: config.WebAuthnConfig{RPID: "x", RPOrigins: []string{"::bad"}}}}
	s.initWebAuthn()
	if s.webAuthn != nil {
		t.Fatal("WebAuthn enabled with an invalid origin")
	}
}

func TestWebAuthnCredentials(t *testing.T) {
	good, _ := json.Marshal(wawebauthn.Credential{ID: []byte("id1")})
	u := &waUser{user: &db.User{Username: "alice"}, creds: []db.Credential{
		{CredentialJSON: string(good)}, {CredentialJSON: "{"},
	}}
	if got := u.WebAuthnCredentials(); len(got) != 1 || string(got[0].ID) != "id1" {
		t.Fatalf("credentials %+v", got)
	}
	if u.WebAuthnDisplayName() != "alice" {
		t.Fatal("display name without a full name")
	}
}
