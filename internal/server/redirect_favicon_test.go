package server

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"allstar-yaamon/internal/db"
)

func TestLocalPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/nodes": true, "/": true, "/a//b": true,
		"": false, "nodes": false, "http://evil.example/": false,
		"//evil.example": false, `/\evil.example`: false,
	} {
		if got := localPath(p); got != want {
			t.Errorf("localPath(%q) = %v, want %v", p, got, want)
		}
	}
}

// After logging in, next may only send the user somewhere on this site.
func TestLoginNextStaysLocal(t *testing.T) {
	s, database, _ := newProfileTestServer(t)
	s.loginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	seedUser(t, database, "alice", "password123", db.PermReadOnly)

	for next, want := range map[string]string{
		"/nodes":               "/nodes",
		"":                     "/dashboard",
		"http://evil.example/": "/dashboard",
		"//evil.example/":      "/dashboard",
		`/\evil.example/`:      "/dashboard",
	} {
		vals := url.Values{"username": {"alice"}, "password": {"password123"}, "next": {next}}
		r := httptest.NewRequest("POST", "/login", strings.NewReader(vals.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.handleLoginPost(w, r)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("next %q: %d to %q, want %q", next, w.Code, w.Header().Get("Location"), want)
		}
	}
}

func TestFaviconContentType(t *testing.T) {
	s, database, _ := newProfileTestServer(t)
	serve := s.serveFavicon("favicon.ico", "image/x-icon")
	for img, want := range map[string]string{
		"\x89PNG\r\n\x1a\n": "image/png",
		"\x00\x00\x01\x00":  "image/x-icon",
		"\xff\xd8\xff\xe0":  "image/jpeg",
	} {
		if err := database.SetConfig(t.Context(), configKeyFavicon, base64.StdEncoding.EncodeToString([]byte(img))); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		serve(w, httptest.NewRequest("GET", "/favicon.ico", nil))
		if got := w.Header().Get("Content-Type"); got != want {
			t.Errorf("Content-Type %q, want %q", got, want)
		}
	}
}
