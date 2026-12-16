package mdns

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// responder points Resolve at a local UDP socket and answers each query
// with the packets reply returns.
func responder(t *testing.T, reply func(query []byte) [][]byte) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	old := dest
	dest = conn.LocalAddr().(*net.UDPAddr)
	t.Cleanup(func() {
		dest = old
		_ = conn.Close()
	})
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			for _, p := range reply(buf[:n]) {
				_, _ = conn.WriteTo(p, from)
			}
		}
	}()
}

func TestResolve(t *testing.T) {
	want := net.IP{192, 168, 1, 20}
	responder(t, func([]byte) [][]byte {
		// An answer for another host and junk come first and are skipped.
		return [][]byte{
			buildFakeResponse(t, "other.local.", net.IP{10, 0, 0, 1}),
			[]byte("junk"),
			buildFakeResponse(t, "node.local.", want),
		}
	})
	ip, err := Resolve(t.Context(), "Node.Local.")
	if err != nil {
		t.Fatal(err)
	}
	if !ip.Equal(want) {
		t.Errorf("Resolve = %v, want %v", ip, want)
	}
}

func TestResolveNoAnswer(t *testing.T) {
	responder(t, func([]byte) [][]byte { return nil })
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Resolve(ctx, "node.local"); err == nil || !strings.Contains(err.Error(), "no response") {
		t.Fatalf("err = %v, want no response", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v; the context deadline should cut the wait short", d)
	}
}

func TestResolveBadName(t *testing.T) {
	if _, err := Resolve(t.Context(), strings.Repeat("a", 64)+".local"); err == nil {
		t.Fatal("want an error for a label over 63 bytes")
	}
}
