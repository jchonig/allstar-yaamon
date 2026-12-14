package qrz

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const successXML = `<?xml version="1.0" ?>
<QRZDatabase version="1.34">
  <Session>
    <Key>abc123</Key>
    <Count>1</Count>
  </Session>
  <Callsign>
    <call>W1AW</call>
    <fname>Hiram Percy</fname>
    <name>Maxim</name>
    <addr2>Newington, CT</addr2>
    <state>CT</state>
    <country>USA</country>
    <email>info@arrl.org</email>
    <class>A</class>
  </Callsign>
</QRZDatabase>`

const authXML = `<?xml version="1.0" ?>
<QRZDatabase version="1.34">
  <Session>
    <Key>abc123</Key>
  </Session>
</QRZDatabase>`

const errorXML = `<?xml version="1.0" ?>
<QRZDatabase version="1.34">
  <Session>
    <Error>Not found: KK9XXX</Error>
  </Session>
</QRZDatabase>`

func newTestClient(srv *httptest.Server) *Client {
	c := New("user", "pass")
	c.baseURL = srv.URL + "/"
	c.http = srv.Client()
	return c
}

func TestLookup_Success(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if q.Get("username") != "" {
			// auth request
			_, _ = w.Write([]byte(authXML))
			return
		}
		_, _ = w.Write([]byte(successXML))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	rec, err := c.Lookup(context.Background(), "W1AW", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Callsign != "W1AW" {
		t.Errorf("Callsign = %q, want W1AW", rec.Callsign)
	}
	if rec.FirstName != "Hiram Percy" {
		t.Errorf("FirstName = %q, want Hiram Percy", rec.FirstName)
	}
	if rec.State != "CT" {
		t.Errorf("State = %q, want CT", rec.State)
	}
	if calls != 2 {
		t.Errorf("HTTP calls = %d, want 2 (auth + lookup)", calls)
	}
}

func TestLookup_CacheHit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(authXML))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	c.cache["W1AW"] = Record{Callsign: "W1AW", FetchedAt: time.Now()}

	rec, err := c.Lookup(context.Background(), "W1AW", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Callsign != "W1AW" {
		t.Errorf("Callsign = %q, want W1AW", rec.Callsign)
	}
	if calls != 0 {
		t.Errorf("HTTP calls = %d, want 0 (should be served from cache)", calls)
	}
}

func TestLookup_Error(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("username") != "" {
			_, _ = w.Write([]byte(authXML))
			return
		}
		_, _ = w.Write([]byte(errorXML))
	}))
	defer srv.Close()

	c := newTestClient(srv)
	_, err := c.Lookup(context.Background(), "KK9XXX", nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestSeed_SkipsStale(t *testing.T) {
	c := New("user", "pass")
	fresh := Record{Callsign: "W1AW", FetchedAt: time.Now()}
	stale := Record{Callsign: "K1ZZ", FetchedAt: time.Now().Add(-60 * 24 * time.Hour)}
	c.Seed(map[string]Record{
		"W1AW": fresh,
		"K1ZZ": stale,
	})
	if _, ok := c.cache["W1AW"]; !ok {
		t.Error("fresh record should be in cache")
	}
	if _, ok := c.cache["K1ZZ"]; ok {
		t.Error("stale record should not be seeded into cache")
	}
}

func TestLookup_PersistsRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("username") != "" {
			_, _ = w.Write([]byte(authXML))
			return
		}
		_, _ = w.Write([]byte(successXML))
	}))
	defer srv.Close()

	saved := map[string]json.RawMessage{}
	saver := &mockSaver{saved: saved}

	c := newTestClient(srv)
	_, err := c.Lookup(context.Background(), "W1AW", saver)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := saved["W1AW"]; !ok {
		t.Error("expected record to be persisted via Saver")
	}
}

type mockSaver struct {
	saved map[string]json.RawMessage
}

func (m *mockSaver) SaveQRZRecord(_ context.Context, callsign string, record json.RawMessage, _ time.Time) error {
	m.saved[callsign] = record
	return nil
}

const notFoundXML = `<?xml version="1.0" ?>
<QRZDatabase version="1.34">
  <Session>
    <Error>Not found: KK9XXX</Error>
    <Key>abc123</Key>
  </Session>
</QRZDatabase>`

const timeoutXML = `<?xml version="1.0" ?>
<QRZDatabase version="1.34">
  <Session>
    <Error>Session Timeout</Error>
  </Session>
</QRZDatabase>`

// A "Not found" answer still carries the session key: it is a data error,
// so the client must not log in again and repeat the lookup.
func TestLookup_NotFoundDoesNotReauthenticate(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("username") != "" {
			_, _ = w.Write([]byte(authXML))
			return
		}
		_, _ = w.Write([]byte(notFoundXML))
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Lookup(context.Background(), "KK9XXX", nil)
	if err == nil || !strings.Contains(err.Error(), "Not found") {
		t.Fatalf("err = %v, want Not found", err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("requests = %d, want 2 (login + lookup)", n)
	}
}

// A response without a session key means the session expired: log in
// again once and repeat the lookup.
func TestLookup_SessionTimeoutReauthenticates(t *testing.T) {
	var logins, lookups atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("username") != "" {
			logins.Add(1)
			_, _ = w.Write([]byte(authXML))
			return
		}
		if lookups.Add(1) == 1 {
			_, _ = w.Write([]byte(timeoutXML))
			return
		}
		_, _ = w.Write([]byte(successXML))
	}))
	defer srv.Close()

	rec, err := newTestClient(srv).Lookup(context.Background(), "W1AW", nil)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if rec.Callsign != "W1AW" {
		t.Errorf("Callsign = %q, want W1AW", rec.Callsign)
	}
	if logins.Load() != 2 || lookups.Load() != 2 {
		t.Errorf("logins = %d, lookups = %d, want 2 and 2", logins.Load(), lookups.Load())
	}
}

func TestLookup_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>down for maintenance</html>", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	_, err := newTestClient(srv).Lookup(context.Background(), "W1AW", nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("err = %v, want HTTP 503", err)
	}
}

func TestLookupCallook_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "oops", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := New("", "")
	c.callookURL = srv.URL + "/"
	_, err := c.LookupCallook(context.Background(), "W1AW", nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("err = %v, want HTTP 500", err)
	}
}

func TestNewSetsHTTPTimeout(t *testing.T) {
	if c := New("", ""); c.http.Timeout == 0 {
		t.Error("client has no HTTP timeout; callook and QRZ requests could hang")
	}
}
