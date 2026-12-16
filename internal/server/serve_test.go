package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"allstar-yaamon/internal/config"
	"allstar-yaamon/internal/db"
)

// newRealServer builds a Server with New, reading templates and static
// files from the source tree.
func newRealServer(t *testing.T, cfg *config.Config) *Server {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	s, err := New(cfg, database, os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.amiMgr.Shutdown)
	return s
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w
}

func TestHandler(t *testing.T) {
	cfg := &config.Config{}
	cfg.TLS.Mode = "disabled"
	s := newRealServer(t, cfg)
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}

	if w := get(t, h, "/health"); w.Code != http.StatusOK {
		t.Errorf("/health: %d", w.Code)
	}
	if w := get(t, h, "/static/app.css"); w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "css") {
		t.Errorf("/static/app.css: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	// No users yet, so pages send the browser to /setup.
	if w := get(t, h, "/dashboard"); w.Code/100 != 3 || w.Header().Get("Location") != "/setup" {
		t.Errorf("/dashboard: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := get(t, h, "/setup"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<html") {
		t.Errorf("/setup: %d", w.Code)
	}

	seedUser(t, s.db, "alice", "password123", db.PermAdmin)
	if w := get(t, h, "/favicon.ico"); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/x-icon" {
		t.Errorf("/favicon.ico: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(t, h, "/dashboard"); w.Code/100 != 3 || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("/dashboard signed out: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := get(t, h, "/login"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<form") {
		t.Errorf("/login: %d", w.Code)
	}
}

func TestHandlerBasePath(t *testing.T) {
	cfg := &config.Config{}
	cfg.TLS.Mode = "disabled"
	cfg.Server.BasePath = "/ym"
	s := newRealServer(t, cfg)
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/health", "/ym/static/app.js"} {
		if w := get(t, h, p); w.Code != http.StatusOK {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if w := get(t, h, "/ym/dashboard"); w.Header().Get("Location") != "/ym/setup" {
		t.Errorf("/ym/dashboard: %d to %q", w.Code, w.Header().Get("Location"))
	}
	seedUser(t, s.db, "alice", "password123", db.PermAdmin)
	if w := get(t, h, "/ym/health"); w.Code != http.StatusOK {
		t.Errorf("/ym/health: %d", w.Code)
	}
}

// serveFor runs serve until it returns or d passes, then cancels it.
func serveFor(t *testing.T, s *Server, d time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.serve(ctx, http.NotFoundHandler()) }()
	select {
	case err := <-done:
		return err
	case <-time.After(d + 20*time.Second):
		t.Fatal("serve did not shut down")
		return nil
	}
}

func TestServe(t *testing.T) {
	for name, set := range map[string]func(*config.Config){
		"http": func(c *config.Config) {
			c.TLS.Mode = "disabled"
		},
		"https": func(c *config.Config) {
			c.TLS.Mode = "self_signed"
			c.Server.RedirectHTTP = true
			c.Server.QUIC = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.BindAddress = "127.0.0.1"
			set(cfg)
			if err := serveFor(t, newRealServer(t, cfg), 300*time.Millisecond); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestServeRefuses(t *testing.T) {
	for name, set := range map[string]func(*config.Config){
		"public plaintext": func(c *config.Config) {
			c.TLS.Mode = "disabled"
			c.Server.BindAddress = "8.8.8.8"
		},
		"missing certificate": func(c *config.Config) {
			c.TLS.Mode = "provided"
			c.TLS.CertFile = filepath.Join(t.TempDir(), "none.pem")
		},
		"bad bind address": func(c *config.Config) {
			c.TLS.Mode = "self_signed"
			c.Server.BindAddress = "256.0.0.1"
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			set(cfg)
			if err := serveFor(t, newRealServer(t, cfg), 5*time.Second); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestLoginLimiterPrune(t *testing.T) {
	now := time.Now()
	l := &loginLimiter{records: map[string]*ipRecord{
		"old": {failures: 3, resetAt: now.Add(-time.Minute)},
		"new": {failures: 1, resetAt: now.Add(time.Minute)},
	}}
	l.prune(now)
	if _, ok := l.records["old"]; ok {
		t.Error("expired record kept")
	}
	if _, ok := l.records["new"]; !ok {
		t.Error("live record removed")
	}
}

func TestResolveBindIPs(t *testing.T) {
	for _, bind := range []string{"", "0.0.0.0", "::", "127.0.0.1", "localhost"} {
		ips, err := resolveBindIPs(bind)
		if err != nil || len(ips) == 0 {
			t.Errorf("resolveBindIPs(%q) = %v, %v", bind, ips, err)
		}
	}
	if _, err := resolveBindIPs("no-such-host.invalid"); err == nil {
		t.Error("want an error for an unknown host")
	}
}
