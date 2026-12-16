package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

// file builds a .owbackup file from its parts.
func file(flags byte, manifest string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString(fileMagic)
	b.WriteByte(1)
	b.WriteByte(flags)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(manifest)))
	b.WriteString(manifest)
	b.Write(body)
	return b.Bytes()
}

// tarGz returns a gzip'd tar holding one file.
func tarGz(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestRestoreRejectsBadFiles(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	encrypted, _, err := Create(ctx, database, "test", CreateOptions{Passphrase: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, passphrase string
		data             []byte
		want             string
	}{
		{"bad manifest", "", file(0, "{", nil), "corrupt manifest"},
		{"manifest too long", "", append(file(0, "{}", nil)[:6], 0, 0, 1, 0), "manifest length"},
		{"no passphrase", "", encrypted, "passphrase required"},
		{"wrong passphrase", "nope", encrypted, ""},
		{"not gzip", "", file(0, "{}", []byte("plain")), "extract archive"},
		{"no database", "", file(0, "{}", tarGz(t, "other.txt", []byte("x"))), "yaamon.db not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Restore(ctx, database, "test", tt.data, RestoreOptions{Passphrase: tt.passphrase})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
	// None of those touched the live database.
	if err := database.SQL().PingContext(ctx); err != nil {
		t.Fatalf("database closed by a rejected restore: %v", err)
	}
}

func TestRestoreLeavesNoJournals(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	data, _, err := Create(ctx, database, "test", CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	path := database.Path()
	pre, err := Restore(ctx, database, "test", data, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pre); err != nil {
		t.Fatalf("pre-restore backup: %v", err)
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("%s still exists: %v", suffix, err)
		}
	}
}

func TestRestoreClosedDatabase(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	data, _, err := Create(ctx, database, "test", CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = database.Close()
	if _, err := Restore(ctx, database, "test", data, RestoreOptions{}); err == nil ||
		!strings.Contains(err.Error(), "schema version") {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := Create(ctx, database, "test", CreateOptions{}); err == nil {
		t.Fatal("Create succeeded on a closed database")
	}
}
