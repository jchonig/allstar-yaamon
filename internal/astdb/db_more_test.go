package astdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func bigDB() string {
	var sb strings.Builder
	for i := 1000; i < 1030; i++ {
		fmt.Fprintf(&sb, "%d|W%dXY|Node %d|City, ST\n", i, i, i)
	}
	return sb.String()
}

// Start downloads at once and again on every tick until ctx ends.
func TestStartRefreshesOnInterval(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(bigDB()))
	}))
	defer srv.Close()

	db := New(filepath.Join(t.TempDir(), "astdb.txt"), true)
	db.client = &http.Client{Transport: rewriteHost(srv.URL)}
	ctx, cancel := context.WithCancel(context.Background())
	db.Start(ctx, 20*time.Millisecond)
	if db.Len() != 30 {
		t.Fatalf("%d nodes after Start, want 30", db.Len())
	}
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("%d downloads, want at least 3", hits.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
}

func TestRefreshFailures(t *testing.T) {
	status := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	defer srv.Close()

	db := New("", true)
	db.client = &http.Client{Transport: rewriteHost(srv.URL)}
	db.refresh(context.Background())
	if db.Len() != 0 {
		t.Fatal("loaded nodes from an error response")
	}

	// Connection refused.
	srv.Close()
	db.refresh(context.Background())

	// A cancelled context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	db.refresh(ctx)
	if db.Len() != 0 {
		t.Fatal("loaded nodes after failed fetches")
	}
}

func TestSaveFileFailures(t *testing.T) {
	dir := t.TempDir()

	// The directory doesn't exist: no temp file.
	New(filepath.Join(dir, "missing", "astdb.txt"), true).saveFile([]byte("x"))

	// The target is a directory: the rename fails and the temp file goes.
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	New(target, true).saveFile([]byte("x"))
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".astdb-") {
			t.Fatalf("temp file %s left behind", e.Name())
		}
	}

	// No path: nothing to do.
	New("", true).saveFile([]byte("x"))
}

func TestLoadFileUnreadable(t *testing.T) {
	// A directory opens but can't be read as a file.
	db := New(t.TempDir(), false)
	db.loadFile()
	if db.Len() != 0 {
		t.Fatal("loaded nodes from a directory")
	}
}
