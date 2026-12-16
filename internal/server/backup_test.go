package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"allstar-yaamon/internal/backup"
)

func TestBackupCreateAndInspect(t *testing.T) {
	e := newAPIEnv(t)
	e.node("Home", "1000")

	w := call(e.s.handleAPIBackup, e.req("admin", "POST", "/", map[string]any{"passphrase": "pw"}))
	wantStatus(t, w, http.StatusOK)
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, ".owbackup") {
		t.Fatalf("Content-Disposition %q", cd)
	}
	file := w.Body.String()

	w = call(e.s.handleAPIBackupInspect, e.req("admin", "POST", "/", file))
	wantStatus(t, w, http.StatusOK)
	var m backup.Manifest
	decode(t, w, &m)
	if !m.Encrypted {
		t.Fatalf("manifest %+v, want encrypted", m)
	}

	wantStatus(t, call(e.s.handleAPIBackupInspect, e.req("admin", "POST", "/", "not a backup")), http.StatusBadRequest)
}

func TestBackupDatabaseError(t *testing.T) {
	e := newAPIEnv(t)
	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIBackup, e.req("admin", "POST", "/", nil)), http.StatusInternalServerError)
}

// Restore failures that leave the database open must not exit the process.
func TestBackupRestoreRejected(t *testing.T) {
	e := newAPIEnv(t)
	wantStatus(t, call(e.s.handleAPIBackupRestore, e.req("admin", "POST", "/", "junk")), http.StatusInternalServerError)

	w := call(e.s.handleAPIBackup, e.req("admin", "POST", "/", map[string]any{"passphrase": "pw"}))
	wantStatus(t, w, http.StatusOK)
	r := e.req("admin", "POST", "/", w.Body.String())
	r.Header.Set("X-Backup-Passphrase", "wrong")
	wantStatus(t, call(e.s.handleAPIBackupRestore, r), http.StatusInternalServerError)
	if err := e.db.SQL().PingContext(context.Background()); err != nil {
		t.Fatalf("database closed after a rejected restore: %v", err)
	}
}

func TestFavoritesINIRoundTrip(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)
	ini := "[node_2000]\nlabel=W1AW ARRL\n[node_3000]\n[general]\nkey=v\n"

	w := call(e.s.handleAPIFavoritesImportPreview, e.req("readwrite", "POST", "/", ini, "id", id))
	wantStatus(t, w, http.StatusOK)
	var preview map[string]int
	decode(t, w, &preview)
	if preview["total"] != 2 || preview["will_add"] != 2 || preview["will_skip"] != 0 {
		t.Fatalf("preview %v", preview)
	}

	w = call(e.s.handleAPIFavoritesImport, e.req("readwrite", "POST", "/", ini, "id", id))
	wantStatus(t, w, http.StatusOK)
	var res map[string]int
	decode(t, w, &res)
	if res["added"] != 2 || res["skipped"] != 0 {
		t.Fatalf("import %v", res)
	}

	// A second import skips what exists.
	w = call(e.s.handleAPIFavoritesImportPreview, e.req("readwrite", "POST", "/", ini, "id", id))
	decode(t, w, &preview)
	if preview["will_add"] != 0 || preview["will_skip"] != 2 {
		t.Fatalf("second preview %v", preview)
	}
	w = call(e.s.handleAPIFavoritesImport, e.req("readwrite", "POST", "/", ini, "id", id))
	decode(t, w, &res)
	if res["added"] != 0 || res["skipped"] != 2 {
		t.Fatalf("second import %v", res)
	}

	w = call(e.s.handleAPIFavoritesExport, e.req("readonly", "GET", "/", nil, "id", id))
	wantStatus(t, w, http.StatusOK)
	if !strings.Contains(w.Header().Get("Content-Disposition"), "favorites-1000-") ||
		!strings.Contains(w.Body.String(), "2000") || !strings.Contains(w.Body.String(), "3000") {
		t.Fatalf("export %q", w.Body.String())
	}
}

func TestFavoritesINIBadRequests(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)
	for name, h := range map[string]http.HandlerFunc{
		"preview": e.s.handleAPIFavoritesImportPreview,
		"import":  e.s.handleAPIFavoritesImport,
		"export":  e.s.handleAPIFavoritesExport,
	} {
		t.Run(name, func(t *testing.T) {
			wantStatus(t, call(h, e.req("readwrite", "POST", "/", "", "id", "x")), http.StatusBadRequest)
		})
	}
	wantStatus(t, call(e.s.handleAPIFavoritesExport, e.req("readonly", "GET", "/", nil, "id", "99")), http.StatusNotFound)

	big := strings.Repeat("x", 2<<20)
	wantStatus(t, call(e.s.handleAPIFavoritesImportPreview, e.req("readwrite", "POST", "/", big, "id", id)), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIFavoritesImport, e.req("readwrite", "POST", "/", big, "id", id)), http.StatusBadRequest)
}

func TestImportAllmon3(t *testing.T) {
	e := newAPIEnv(t)
	e.node("Existing", "1000")
	ini := "[general]\nx=y\n[1000]\nhost=10.0.0.1\nport=5039\nuser=a\npass=b\n[2000]\nuser=c\npass=d\n"

	w := call(e.s.handleAPIImportAllmon3Preview, e.req("admin", "POST", "/", ini))
	wantStatus(t, w, http.StatusOK)
	var preview []struct {
		backup.AllmonNode
		Exists bool `json:"exists"`
	}
	decode(t, w, &preview)
	if len(preview) != 2 || !preview[0].Exists || preview[1].Exists || preview[0].AMIPort != 5039 {
		t.Fatalf("preview %+v", preview)
	}

	wantStatus(t, call(e.s.handleAPIImportAllmon3Preview, e.req("admin", "POST", "/", "[general]\n")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIImportAllmon3Preview, e.req("admin", "POST", "/", strings.Repeat("x", 2<<20))), http.StatusBadRequest)

	// Defaults fill a missing host and port.
	w = call(e.s.handleAPIImportAllmon3, e.req("admin", "POST", "/",
		[]map[string]any{{"node_number": "2000", "ami_user": "c", "ami_pass": "d"}}))
	wantStatus(t, w, http.StatusOK)
	var res map[string]int
	decode(t, w, &res)
	if res["added"] != 1 {
		t.Fatalf("import %v", res)
	}
	n, err := e.db.GetNodeByNumber(context.Background(), "2000")
	if err != nil {
		t.Fatal(err)
	}
	if n.AMIHost != "localhost" || n.AMIPort != 5038 || !n.Enabled {
		t.Fatalf("imported node %+v", n)
	}

	wantStatus(t, call(e.s.handleAPIImportAllmon3, e.req("admin", "POST", "/", "{")), http.StatusBadRequest)

	_ = e.db.Close()
	w = call(e.s.handleAPIImportAllmon3, e.req("admin", "POST", "/", []map[string]any{{"node_number": "3000"}}))
	decode(t, w, &res)
	if res["added"] != 0 {
		t.Fatalf("import with a closed database added %d", res["added"])
	}
}
