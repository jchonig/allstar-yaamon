package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"allstar-yaamon/internal/aslstats"
	"allstar-yaamon/internal/astdb"
)

func TestFavoritesCRUD(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)

	// Create fills blanks from the stats cache and defaults the group.
	e.s.statsCache.update(map[string]aslstats.NodeStats{
		"2000": {NodeNumber: "2000", Callsign: "W1AW", Description: "ARRL", Location: "CT", FetchedAt: time.Now()},
	})
	w := call(e.s.handleAPICreateFavorite, e.req("readwrite", "POST", "/", map[string]any{"node_number": "2000"}, "id", id))
	wantStatus(t, w, http.StatusCreated)
	var created favoriteJSON
	decode(t, w, &created)
	if created.Callsign != "W1AW" || created.Description != "ARRL" || created.Location != "CT" || created.GroupName != "default" {
		t.Fatalf("created %+v", created)
	}

	// A second favorite with its own callsign keeps it.
	w = call(e.s.handleAPICreateFavorite, e.req("readwrite", "POST", "/",
		map[string]any{"node_number": "3000", "callsign": "K1ABC", "group_name": "club"}, "id", id))
	wantStatus(t, w, http.StatusCreated)
	var second favoriteJSON
	decode(t, w, &second)

	// List fills blanks from the AllStar node database.
	e.s.nodeDB = &stubAstDB{nodes: map[string]astdb.Node{"3000": {Description: "Club repeater", Location: "Boston"}}}
	w = call(e.s.handleAPIListFavorites, e.req("readonly", "GET", "/", nil, "id", id))
	wantStatus(t, w, http.StatusOK)
	var list []favoriteJSON
	decode(t, w, &list)
	if len(list) != 2 || list[1].Callsign != "K1ABC" || list[1].Description != "Club repeater" || list[1].Location != "Boston" {
		t.Fatalf("list %+v", list)
	}

	// Update.
	w = call(e.s.handleAPIUpdateFavorite, e.req("readwrite", "PUT", "/",
		map[string]any{"node_number": "3000", "callsign": "K1NEW"}, "id", id, "fid", itoa(second.ID)))
	wantStatus(t, w, http.StatusOK)
	var updated favoriteJSON
	decode(t, w, &updated)
	if updated.Callsign != "K1NEW" || updated.GroupName != "default" {
		t.Fatalf("updated %+v", updated)
	}

	// Reorder.
	w = call(e.s.handleAPIReorderFavorites, e.req("readwrite", "PUT", "/",
		map[string]any{"order": []int64{second.ID, created.ID}}, "id", id))
	wantStatus(t, w, http.StatusNoContent)
	favs, _ := e.db.ListFavoritesByNode(context.Background(), n.ID)
	if favs[0].ID != second.ID {
		t.Fatalf("order after reorder: %d first, want %d", favs[0].ID, second.ID)
	}

	// Copy to another node.
	other := e.node("Other", "1001")
	w = call(e.s.handleAPICopyFavorites, e.req("readwrite", "POST", "/",
		map[string]any{"source_node_id": n.ID, "ids": []int64{created.ID}}, "id", itoa(other.ID)))
	wantStatus(t, w, http.StatusOK)
	var copied map[string]int
	decode(t, w, &copied)
	if copied["copied"] != 1 {
		t.Fatalf("copied %v", copied)
	}

	// Delete.
	w = call(e.s.handleAPIDeleteFavorite, e.req("readwrite", "DELETE", "/", nil, "id", id, "fid", itoa(created.ID)))
	wantStatus(t, w, http.StatusNoContent)
	favs, _ = e.db.ListFavoritesByNode(context.Background(), n.ID)
	if len(favs) != 1 {
		t.Fatalf("%d favorites after delete, want 1", len(favs))
	}
}

func TestFavoritesBadRequests(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)
	tests := []struct {
		name string
		h    http.HandlerFunc
		body any
		p    []string
	}{
		{"list bad id", e.s.handleAPIListFavorites, nil, []string{"id", "x"}},
		{"create bad id", e.s.handleAPICreateFavorite, map[string]any{"node_number": "2000"}, []string{"id", "x"}},
		{"create bad json", e.s.handleAPICreateFavorite, "{", []string{"id", id}},
		{"create no number", e.s.handleAPICreateFavorite, map[string]any{}, []string{"id", id}},
		{"update bad id", e.s.handleAPIUpdateFavorite, map[string]any{"node_number": "1"}, []string{"id", "x", "fid", "1"}},
		{"update bad fid", e.s.handleAPIUpdateFavorite, map[string]any{"node_number": "1"}, []string{"id", id, "fid", "x"}},
		{"update bad json", e.s.handleAPIUpdateFavorite, "{", []string{"id", id, "fid", "1"}},
		{"update no number", e.s.handleAPIUpdateFavorite, map[string]any{}, []string{"id", id, "fid", "1"}},
		{"reorder bad id", e.s.handleAPIReorderFavorites, map[string]any{"order": []int{1}}, []string{"id", "x"}},
		{"reorder empty", e.s.handleAPIReorderFavorites, map[string]any{"order": []int{}}, []string{"id", id}},
		{"copy bad id", e.s.handleAPICopyFavorites, map[string]any{}, []string{"id", "x"}},
		{"copy bad json", e.s.handleAPICopyFavorites, "{", []string{"id", id}},
		{"copy missing fields", e.s.handleAPICopyFavorites, map[string]any{"ids": []int{1}}, []string{"id", id}},
		{"delete bad fid", e.s.handleAPIDeleteFavorite, nil, []string{"id", id, "fid", "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := call(tt.h, e.req("readwrite", "POST", "/", tt.body, tt.p...))
			wantStatus(t, w, http.StatusBadRequest)
		})
	}
}

func TestFavoritesDatabaseErrors(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)
	_ = e.db.Close()
	tests := []struct {
		name string
		h    http.HandlerFunc
		body any
		p    []string
	}{
		{"list", e.s.handleAPIListFavorites, nil, []string{"id", id}},
		{"create", e.s.handleAPICreateFavorite, map[string]any{"node_number": "2000"}, []string{"id", id}},
		{"update", e.s.handleAPIUpdateFavorite, map[string]any{"node_number": "2000"}, []string{"id", id, "fid", "1"}},
		{"reorder", e.s.handleAPIReorderFavorites, map[string]any{"order": []int{1}}, []string{"id", id}},
		{"copy", e.s.handleAPICopyFavorites, map[string]any{"source_node_id": 1, "ids": []int{1}}, []string{"id", id}},
		{"delete", e.s.handleAPIDeleteFavorite, nil, []string{"id", id, "fid", "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := call(tt.h, e.req("readwrite", "POST", "/", tt.body, tt.p...))
			wantStatus(t, w, http.StatusInternalServerError)
		})
	}
}

func TestValidNodeNumber(t *testing.T) {
	for s, want := range map[string]bool{
		"1000": true, "1234567890": true, "999": false, "12345678901": false,
		"12a4": false, "": false, " 1234": false,
	} {
		if got := validNodeNumber(s); got != want {
			t.Errorf("validNodeNumber(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestHSTSMiddleware(t *testing.T) {
	w := httptest.NewRecorder()
	hstsMiddleware(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("no Strict-Transport-Security header")
	}
}

func TestCSRFMiddleware(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := csrfMiddleware(ok)
	tests := []struct {
		name, method, origin, fwdHost string
		want                          int
	}{
		{"GET with foreign origin", "GET", "https://evil.example", "", http.StatusOK},
		{"POST without origin", "POST", "", "", http.StatusOK},
		{"POST same origin", "POST", "http://yaamon.test", "", http.StatusOK},
		{"POST foreign origin", "POST", "https://evil.example", "", http.StatusForbidden},
		{"POST bad origin", "POST", "http://%zz", "", http.StatusForbidden},
		{"POST forwarded host", "POST", "https://public.example", "public.example", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://yaamon.test/api/x", nil)
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			if tt.fwdHost != "" {
				r.Header.Set("X-Forwarded-Host", tt.fwdHost)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Fatalf("status %d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestLoginLimiter(t *testing.T) {
	l := &loginLimiter{records: make(map[string]*ipRecord)}
	const ip = "192.0.2.1"
	for i := 0; i < loginMaxFailures; i++ {
		if !l.Allow(ip) {
			t.Fatalf("blocked after %d failures", i)
		}
		l.RecordFailure(ip)
	}
	if l.Allow(ip) {
		t.Fatal("allowed after the maximum number of failures")
	}
	if !l.Allow("192.0.2.2") {
		t.Fatal("another IP was blocked")
	}
	l.RecordSuccess(ip)
	if !l.Allow(ip) {
		t.Fatal("still blocked after a successful login")
	}

	// An expired window starts over.
	l.RecordFailure(ip)
	l.records[ip].resetAt = time.Now().Add(-time.Second)
	l.records[ip].failures = loginMaxFailures
	if !l.Allow(ip) {
		t.Fatal("blocked after the window expired")
	}
	l.RecordFailure(ip)
	if l.records[ip].failures != 1 {
		t.Fatalf("failures %d after the window expired, want 1", l.records[ip].failures)
	}
}

