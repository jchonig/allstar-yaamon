package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"allstar-yaamon/internal/db"
	"allstar-yaamon/internal/qrz"
)

// qrzEnv is an apiEnv with QRZ clients and user 1 ("alice"), the user
// e.req's sessions belong to.
func qrzEnv(t *testing.T) (*apiEnv, *db.User) {
	t.Helper()
	e := newAPIEnv(t)
	e.s.callookClient = qrz.New("", "")
	e.s.qrzClients = make(map[int64]*qrz.Client)
	e.s.cipherKey = deriveQRZKey(make([]byte, 32))
	u := seedUser(t, e.db, "alice", "password123", db.PermReadOnly)
	if u.ID != 1 {
		t.Fatalf("user ID %d, want 1", u.ID)
	}
	return e, u
}

// fresh returns a cached record that won't be fetched again.
func fresh(source string) map[string]qrz.Record {
	return map[string]qrz.Record{"W1AW": {Callsign: "W1AW", Source: source, FetchedAt: time.Now()}}
}

func (e *apiEnv) lookup(callsign string) (int, qrz.Record) {
	w := call(e.s.handleAPIQRZLookup, e.req("readonly", "GET", "/", nil, "callsign", callsign))
	var rec qrz.Record
	if w.Code == http.StatusOK {
		decode(e.t, w, &rec)
	}
	return w.Code, rec
}

func TestQRZLookupSources(t *testing.T) {
	e, u := qrzEnv(t)
	ctx := context.Background()
	e.s.callookClient.Seed(fresh("callook"))

	if code, _ := e.lookup("not-a-call"); code != http.StatusBadRequest {
		t.Fatalf("invalid callsign: %d", code)
	}

	// auto without QRZ credentials uses callook.
	if code, rec := e.lookup("W1AW"); code != http.StatusOK || rec.Source != "callook" {
		t.Fatalf("auto: %d %+v", code, rec)
	}
	if err := e.db.UpdateUserLookupSource(ctx, u.ID, "callook"); err != nil {
		t.Fatal(err)
	}
	if code, rec := e.lookup("W1AW"); code != http.StatusOK || rec.Source != "callook" {
		t.Fatalf("callook: %d %+v", code, rec)
	}

	// qrz without credentials is unavailable.
	if err := e.db.UpdateUserLookupSource(ctx, u.ID, "qrz"); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.lookup("W1AW"); code != http.StatusServiceUnavailable {
		t.Fatalf("qrz unconfigured: %d", code)
	}

	// With stored credentials the client is rebuilt on demand.
	enc, err := encryptQRZPassword(e.s.cipherKey, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.UpdateUserQRZ(ctx, u.ID, "alice", enc); err != nil {
		t.Fatal(err)
	}
	u, _ = e.db.GetUserByID(ctx, u.ID)
	c := e.s.userQRZClient(u)
	if c == nil || e.s.userQRZClient(u) != c {
		t.Fatal("QRZ client not created once and reused")
	}
	c.Seed(fresh("qrz"))
	if code, rec := e.lookup("W1AW"); code != http.StatusOK || rec.Source != "qrz" {
		t.Fatalf("qrz: %d %+v", code, rec)
	}
	if err := e.db.UpdateUserLookupSource(ctx, u.ID, "auto"); err != nil {
		t.Fatal(err)
	}
	if code, rec := e.lookup("W1AW"); code != http.StatusOK || rec.Source != "qrz" {
		t.Fatalf("auto with QRZ: %d %+v", code, rec)
	}

	// Credentials that don't decrypt give no client.
	if e.s.userQRZClient(&db.User{ID: 9, QRZUsername: "x", QRZPasswordEnc: "garbage"}) != nil {
		t.Fatal("client from undecryptable credentials")
	}

	// A session for a deleted user.
	if err := e.db.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.lookup("W1AW"); code != http.StatusNotFound {
		t.Fatalf("deleted user: %d", code)
	}
}

func TestQRZCacheAndInit(t *testing.T) {
	e, u := qrzEnv(t)
	ctx := context.Background()
	raw, _ := json.Marshal(qrz.Record{Callsign: "K1ABC", Source: "callook", FetchedAt: time.Now()})
	if err := e.db.SaveQRZRecord(ctx, "K1ABC", raw, time.Now()); err != nil {
		t.Fatal(err)
	}
	enc, _ := encryptQRZPassword(e.s.cipherKey, "secret")
	if err := e.db.UpdateUserQRZ(ctx, u.ID, "alice", enc); err != nil {
		t.Fatal(err)
	}
	bad := seedUser(t, e.db, "bob", "password123", db.PermReadOnly)
	if err := e.db.UpdateUserQRZ(ctx, bad.ID, "bob", "garbage"); err != nil {
		t.Fatal(err)
	}

	e.s.initQRZ(ctx)
	if _, ok := e.s.qrzClients[u.ID]; !ok || len(e.s.qrzClients) != 1 {
		t.Fatalf("clients %v, want only alice's", e.s.qrzClients)
	}
	// The DB cache was seeded into callook: no network needed.
	if err := e.db.UpdateUserLookupSource(ctx, u.ID, "callook"); err != nil {
		t.Fatal(err)
	}
	if code, rec := e.lookup("K1ABC"); code != http.StatusOK || rec.Callsign != "K1ABC" {
		t.Fatalf("seeded lookup: %d %+v", code, rec)
	}

	w := call(e.s.handleAPIClearQRZCache, e.req("admin", "DELETE", "/", nil))
	wantStatus(t, w, http.StatusOK)
	if rows, _ := e.db.LoadQRZCache(ctx); len(rows) != 0 {
		t.Fatalf("%d cached rows after clear", len(rows))
	}

	e.s.callookClient = nil
	e.s.seedQRZCache(ctx) // no client: nothing to do

	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIClearQRZCache, e.req("admin", "DELETE", "/", nil)), http.StatusInternalServerError)
}
