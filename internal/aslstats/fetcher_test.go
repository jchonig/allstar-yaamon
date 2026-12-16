package aslstats

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestFetcher(srv *httptest.Server) *Fetcher {
	return &Fetcher{
		baseURL: srv.URL,
		client:  srv.Client(),
		limiter: newRateLimiter(100),
	}
}

func TestFetchParsesAPIResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Matches the real stats.allstarlink.org/api/stats/{node} shape.
		_, _ = w.Write([]byte(`{
			"node": {
				"callsign": "W1AW",
				"access_webtransceiver": "1",
				"node_frequency": "ARRL HQ"
			},
			"stats": {
				"data": {
					"keyed": true,
					"totaltxtime": "123",
					"totalkeyups": "7",
					"links": ["12345", "67890"]
				}
			}
		}`))
	}))
	defer srv.Close()

	f := newTestFetcher(srv)
	s := f.Fetch(context.Background(), "99999")

	if s.Error != "" {
		t.Fatalf("unexpected error: %s", s.Error)
	}
	if s.Callsign != "W1AW" {
		t.Errorf("Callsign = %q, want W1AW", s.Callsign)
	}
	if s.Description != "ARRL HQ" {
		t.Errorf("Description = %q, want ARRL HQ (from node_frequency)", s.Description)
	}
	if !s.Keyed {
		t.Error("Keyed = false, want true")
	}
	if s.TotalTxTime != 123 {
		t.Errorf("TotalTxTime = %v, want 123 (parsed from string)", s.TotalTxTime)
	}
	if s.TotalKeyups != 7 {
		t.Errorf("TotalKeyups = %d, want 7 (parsed from string)", s.TotalKeyups)
	}
	if s.ConnectedLinks != 2 {
		t.Errorf("ConnectedLinks = %d, want 2", s.ConnectedLinks)
	}
	if len(s.LinkedNodes) != 2 || s.LinkedNodes[0] != "12345" || s.LinkedNodes[1] != "67890" {
		t.Errorf("LinkedNodes = %v, want [12345 67890]", s.LinkedNodes)
	}
}

func TestFetchHandlesHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	s := newTestFetcher(srv).Fetch(context.Background(), "00000")
	if s.Error == "" {
		t.Error("expected error for 404 response, got none")
	}
}

func TestFetchHandlesEmptyLinks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"node": {"callsign": "N0CALL", "access_webtransceiver": "0", "node_frequency": ""},
			"stats": {"data": {"keyed": false, "totaltxtime": "0", "totalkeyups": "0", "links": []}}
		}`))
	}))
	defer srv.Close()

	s := newTestFetcher(srv).Fetch(context.Background(), "55555")
	if s.Error != "" {
		t.Fatalf("unexpected error: %s", s.Error)
	}
	if s.ConnectedLinks != 0 {
		t.Errorf("ConnectedLinks = %d, want 0", s.ConnectedLinks)
	}
	if len(s.LinkedNodes) != 0 {
		t.Errorf("LinkedNodes = %v, want empty", s.LinkedNodes)
	}
}

func TestFetchNodeNumberPreserved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"node": {}, "stats": {"data": {}}}`))
	}))
	defer srv.Close()

	s := newTestFetcher(srv).Fetch(context.Background(), "42042")
	if s.NodeNumber != "42042" {
		t.Errorf("NodeNumber = %q, want 42042", s.NodeNumber)
	}
}

func TestFetchStringEncodedNumbers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"node": {"callsign": "W6XYZ", "access_webtransceiver": "0", "node_frequency": ""},
			"stats": {"data": {"totaltxtime": "9999", "totalkeyups": "42", "links": []}}
		}`))
	}))
	defer srv.Close()

	s := newTestFetcher(srv).Fetch(context.Background(), "77777")
	if s.Error != "" {
		t.Fatalf("unexpected error: %s", s.Error)
	}
	if s.TotalTxTime != 9999 {
		t.Errorf("TotalTxTime = %v, want 9999 (API returns string)", s.TotalTxTime)
	}
	if s.TotalKeyups != 42 {
		t.Errorf("TotalKeyups = %d, want 42 (API returns string)", s.TotalKeyups)
	}
}

func TestFetchBulkParsesAllNodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/stats/" {
			t.Errorf("unexpected path %q, want /api/stats/", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"11111": {
				"node": {"callsign": "W1AW", "access_webtransceiver": "1", "node_frequency": "ARRL HQ"},
				"stats": {"data": {"keyed": true, "totaltxtime": "10", "totalkeyups": "3", "links": ["22222"]}}
			},
			"22222": {
				"node": {"callsign": "N0CALL", "access_webtransceiver": "0", "node_frequency": "Test"},
				"stats": {"data": {"keyed": false, "totaltxtime": "0", "totalkeyups": "0", "links": 0}}
			}
		}`))
	}))
	defer srv.Close()

	results, err := newTestFetcher(srv).FetchBulk(context.Background())
	if err != nil {
		t.Fatalf("FetchBulk error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}

	n1, ok := results["11111"]
	if !ok {
		t.Fatal("missing node 11111")
	}
	if n1.Callsign != "W1AW" {
		t.Errorf("11111 Callsign = %q, want W1AW", n1.Callsign)
	}
	if !n1.Keyed {
		t.Error("11111 Keyed = false, want true")
	}
	if n1.ConnectedLinks != 1 || len(n1.LinkedNodes) != 1 || n1.LinkedNodes[0] != "22222" {
		t.Errorf("11111 links = %v, want [22222]", n1.LinkedNodes)
	}

	n2, ok := results["22222"]
	if !ok {
		t.Fatal("missing node 22222")
	}
	if n2.Callsign != "N0CALL" {
		t.Errorf("22222 Callsign = %q, want N0CALL", n2.Callsign)
	}
	if n2.ConnectedLinks != 0 {
		t.Errorf("22222 ConnectedLinks = %d, want 0 (links is integer 0)", n2.ConnectedLinks)
	}
}

func TestFetchBulkHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	_, err := newTestFetcher(srv).FetchBulk(context.Background())
	if err == nil {
		t.Error("expected error for 429 response, got nil")
	}
}

func TestFetchBulkConsistentTimestamp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"11111": {"node": {}, "stats": {"data": {}}},
			"22222": {"node": {}, "stats": {"data": {}}}
		}`))
	}))
	defer srv.Close()

	results, err := newTestFetcher(srv).FetchBulk(context.Background())
	if err != nil {
		t.Fatalf("FetchBulk error: %v", err)
	}
	t1 := results["11111"].FetchedAt
	t2 := results["22222"].FetchedAt
	if !t1.Equal(t2) {
		t.Errorf("FetchedAt not consistent across bulk results: %v vs %v", t1, t2)
	}
}

func TestRateLimiterReserve(t *testing.T) {
	rl := newRateLimiter(60) // capacity 60, burst 15, one token per second
	start := rl.last

	for i := 0; i < 15; i++ {
		if d := rl.reserve(start); d != 0 {
			t.Fatalf("burst token %d: wait %v, want 0", i, d)
		}
	}
	if d := rl.reserve(start); d != time.Second {
		t.Fatalf("after burst: wait %v, want 1s", d)
	}
	if d := rl.reserve(start.Add(1500 * time.Millisecond)); d != 0 {
		t.Fatalf("after 1.5s: wait %v, want 0 (one token refilled)", d)
	}
	if d := rl.reserve(start.Add(1500 * time.Millisecond)); d != 500*time.Millisecond {
		t.Fatalf("second take at 1.5s: wait %v, want 500ms", d)
	}

	// A long idle period refills only up to capacity.
	later := start.Add(time.Hour)
	for i := 0; i < 60; i++ {
		if d := rl.reserve(later); d != 0 {
			t.Fatalf("after idle, token %d: wait %v, want 0", i, d)
		}
	}
	if d := rl.reserve(later); d == 0 {
		t.Fatal("took more than capacity after idle")
	}
}

func TestRateLimiterWaitHonoursContext(t *testing.T) {
	rl := newRateLimiter(1) // burst 1, then one token per minute
	if err := rl.Wait(context.Background()); err != nil {
		t.Fatalf("first Wait: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := rl.Wait(ctx); err != context.DeadlineExceeded {
		t.Fatalf("Wait with no tokens = %v, want DeadlineExceeded", err)
	}
}

func TestRateLimiterStartsNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	for i := 0; i < 50; i++ {
		newRateLimiter(10)
	}
	if after := runtime.NumGoroutine(); after > before+5 {
		t.Errorf("goroutines %d -> %d after creating 50 limiters; each one leaks a goroutine",
			before, after)
	}
}

// statsServer answers /api/stats/{node} with a callsign derived from the
// node number and counts the requests it serves.
func statsServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		node := strings.TrimPrefix(r.URL.Path, "/api/stats/")
		if r.Header.Get("User-Agent") != "YAAMon/1.0" {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		_, _ = fmt.Fprintf(w, `{"node":{"callsign":"C%s"},"stats":{"data":{"links":0}}}`, node)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNewDefaults(t *testing.T) {
	f := New("")
	if f.baseURL != DefaultBaseURL {
		t.Errorf("baseURL %q, want %q", f.baseURL, DefaultBaseURL)
	}
	if f.client.Timeout == 0 || f.limiter == nil {
		t.Error("New left the client timeout or limiter unset")
	}
	if g := New("http://example.test"); g.baseURL != "http://example.test" {
		t.Errorf("baseURL %q", g.baseURL)
	}
}

func TestStale(t *testing.T) {
	if (NodeStats{FetchedAt: time.Now()}).Stale() {
		t.Error("fresh stats reported stale")
	}
	if !(NodeStats{FetchedAt: time.Now().Add(-2 * time.Minute)}).Stale() {
		t.Error("two-minute-old stats not reported stale")
	}
}

func TestFetchAll(t *testing.T) {
	var hits atomic.Int32
	f := newTestFetcher(statsServer(t, &hits))
	if got := f.FetchAll(context.Background(), nil); got != nil {
		t.Fatalf("FetchAll(nil) = %v, want nil", got)
	}
	got := f.FetchAll(context.Background(), []string{"1001", "1002", "1003"})
	if len(got) != 3 {
		t.Fatalf("%d results, want 3", len(got))
	}
	for _, n := range []string{"1001", "1002", "1003"} {
		if got[n].Callsign != "C"+n {
			t.Errorf("node %s callsign %q", n, got[n].Callsign)
		}
	}
}

func TestFetchAllStopsWhenContextDone(t *testing.T) {
	var hits atomic.Int32
	f := newTestFetcher(statsServer(t, &hits))
	f.limiter = newRateLimiter(1) // one token, then a minute's wait
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	got := f.FetchAll(ctx, []string{"1", "2", "3"})
	if len(got) != 1 || hits.Load() != 1 {
		t.Fatalf("%d results and %d requests, want 1 and 1", len(got), hits.Load())
	}
}

func TestFetchDirect(t *testing.T) {
	var hits atomic.Int32
	f := newTestFetcher(statsServer(t, &hits))
	if got := f.FetchDirect(context.Background(), nil, 5, 2); got != nil {
		t.Fatalf("FetchDirect(nil) = %v, want nil", got)
	}
	got := f.FetchDirect(context.Background(), []string{"1", "2", "3", "4"}, 3, 2)
	if len(got) != 3 || hits.Load() != 3 {
		t.Fatalf("%d results and %d requests, want 3 and 3 (maxNodes)", len(got), hits.Load())
	}
	for _, n := range []string{"1", "2", "3"} {
		if got[n].Callsign != "C"+n {
			t.Errorf("node %s callsign %q", n, got[n].Callsign)
		}
	}
}

func TestFetchDecodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	if s := newTestFetcher(srv).Fetch(context.Background(), "1"); s.Error == "" {
		t.Fatal("no error for an undecodable response")
	}
}

func TestFetchConnectionError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	f := newTestFetcher(srv)
	srv.Close()
	s := f.Fetch(context.Background(), "1")
	if s.Error == "" || s.NodeNumber != "1" || s.FetchedAt.IsZero() {
		t.Fatalf("got %+v, want an error result for node 1", s)
	}
}

func TestFetchBadURL(t *testing.T) {
	f := &Fetcher{baseURL: "http://bad host", client: http.DefaultClient, limiter: newRateLimiter(10)}
	if s := f.Fetch(context.Background(), "1"); s.Error == "" {
		t.Fatal("no error for an invalid URL")
	}
	if _, err := f.FetchBulk(context.Background()); err == nil {
		t.Fatal("FetchBulk: no error for an invalid URL")
	}
}

func TestFetchBulkErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("[1,2]"))
	}))
	defer srv.Close()
	if _, err := newTestFetcher(srv).FetchBulk(context.Background()); err == nil {
		t.Fatal("no error for an undecodable bulk response")
	}
	f := newTestFetcher(srv)
	srv.Close()
	if _, err := f.FetchBulk(context.Background()); err == nil {
		t.Fatal("no error when the server is down")
	}
}
