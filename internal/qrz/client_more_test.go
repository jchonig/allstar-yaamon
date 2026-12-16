package qrz

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfigured(t *testing.T) {
	if New("", "").Configured() || New("u", "").Configured() || New("", "p").Configured() {
		t.Fatal("Configured() true without both username and password")
	}
	if !New("u", "p").Configured() {
		t.Fatal("Configured() false with credentials")
	}
}

func TestClearCache(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(successXML))
	}))
	defer srv.Close()
	c := newTestClient(srv)
	if _, err := c.Lookup(context.Background(), "W1AW", nil); err != nil {
		t.Fatal(err)
	}
	before := hits
	c.ClearCache()
	if _, err := c.Lookup(context.Background(), "W1AW", nil); err != nil {
		t.Fatal(err)
	}
	if hits == before {
		t.Fatal("lookup after ClearCache was served from the cache")
	}
}

func TestEnsureSessionErrors(t *testing.T) {
	tests := map[string]string{
		"auth error": `<QRZDatabase><Session><Error>Username/password incorrect</Error></Session></QRZDatabase>`,
		"no key":     `<QRZDatabase><Session></Session></QRZDatabase>`,
		"bad xml":    `<QRZDatabase><Session>`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			_, err := newTestClient(srv).Lookup(context.Background(), "W1AW", nil)
			if err == nil || !strings.Contains(err.Error(), "qrz auth") {
				t.Fatalf("err = %v, want a qrz auth error", err)
			}
		})
	}
}

func TestDoGetBadURL(t *testing.T) {
	c := New("u", "p")
	c.baseURL = "http://bad host/"
	if _, err := c.Lookup(context.Background(), "W1AW", nil); err == nil {
		t.Fatal("no error for an invalid URL")
	}
}

func TestSplitName(t *testing.T) {
	tests := map[string][2]string{
		"":                  {"", ""},
		"MAXIM":             {"", "MAXIM"},
		"HIRAM PERCY MAXIM": {"HIRAM PERCY", "MAXIM"},
	}
	for in, want := range tests {
		if f, l := splitName(in); f != want[0] || l != want[1] {
			t.Errorf("splitName(%q) = %q, %q; want %q, %q", in, f, l, want[0], want[1])
		}
	}
}
