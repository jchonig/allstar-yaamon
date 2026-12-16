package ami

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"allstar-yaamon/internal/db"
)

// fakeAMI is a minimal AMI server on 127.0.0.1. Each accepted connection
// gets a banner and an "Authentication accepted" reply to its Login, and
// is then handed to session (nil closes the connection straight away).
type fakeAMI struct {
	ln       net.Listener
	accepted atomic.Int32
	session  func(conn net.Conn, r *bufio.Reader)
	wg       sync.WaitGroup
}

func newFakeAMI(t *testing.T, session func(conn net.Conn, r *bufio.Reader)) *fakeAMI {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAMI{ln: ln, session: session}
	f.wg.Add(1)
	go f.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		f.wg.Wait()
	})
	return f
}

func (f *fakeAMI) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeAMI) serve() {
	defer f.wg.Done()
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.accepted.Add(1)
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			defer func() { _ = conn.Close() }()
			conn.Write([]byte("Asterisk Call Manager/1.3\r\n")) //nolint:errcheck
			r := bufio.NewReader(conn)
			if _, err := readBlock(r); err != nil {
				return
			}
			conn.Write([]byte("Response: Success\r\nActionID: auth-1\r\n" + //nolint:errcheck
				"Message: Authentication accepted\r\n\r\n"))
			if f.session != nil {
				f.session(conn, r)
			}
		}()
	}
}

// readBlock reads one blank-line-terminated AMI block.
func readBlock(r *bufio.Reader) (map[string]string, error) {
	h := make(map[string]string)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return h, nil
		}
		if k, v, ok := strings.Cut(line, ": "); ok {
			h[k] = v
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// shortBackoff shrinks a client's reconnect backoff; call before Start.
func shortBackoff(c *Client, initial, max time.Duration) {
	c.backoffMin, c.backoffMax = initial, max
}

// A session that authenticates and then drops must reset the backoff, so
// the client reconnects promptly every time instead of waiting longer
// after each drop.
func TestReconnectBackoffResetsAfterAuthenticatedSession(t *testing.T) {
	// Authenticate, then drop the connection shortly after.
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		time.Sleep(5 * time.Millisecond)
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", f.port(), "u", "p")
	shortBackoff(c, 20*time.Millisecond, 10*time.Second)
	c.Start(context.Background())
	defer c.Stop()

	// With the reset every retry waits 20ms, so 10 sessions take ~0.3s.
	// Without it the waits double (20ms, 40ms, ... 10s) and the 10th
	// session would come after more than 10s.
	deadline := time.Now().Add(3 * time.Second)
	for f.accepted.Load() < 10 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d sessions in 3s; backoff did not reset after authenticated sessions",
				f.accepted.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReconnectBackoffGrowsWhileFailing(t *testing.T) {
	// Accept and close immediately: no banner, so no session authenticates.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var accepted atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = conn.Close()
		}
	}()

	c := NewClient(1, "n", "1000", "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "u", "p")
	shortBackoff(c, 20*time.Millisecond, 10*time.Second)
	c.Start(context.Background())
	time.Sleep(500 * time.Millisecond)
	c.Stop()

	// Waits of 20+40+80+160ms fit in 500ms but 320ms more does not:
	// at most 5 attempts.
	if n := accepted.Load(); n < 2 || n > 5 {
		t.Errorf("attempts in 500ms = %d, want 2..5 (doubling backoff)", n)
	}
}

func TestEventsClosedAfterStop(t *testing.T) {
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		readBlock(r) //nolint:errcheck // block until the client goes away
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", f.port(), "u", "p")
	c.Start(context.Background())
	waitFor(t, "authentication", c.IsConnected)
	c.Stop()

	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-c.Events():
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("Events() not closed after Stop; consumers ranging over it leak")
		}
	}
}

func TestManagerRemoveEndsFanOut(t *testing.T) {
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		readBlock(r) //nolint:errcheck
	})
	m := NewManager()
	defer m.Shutdown()

	m.Add(db.Node{ID: 7, Name: "n", NodeNumber: "1000", Enabled: true,
		AMIHost: "127.0.0.1", AMIPort: f.port(), AMIUser: "u", AMIPass: "p"})
	m.mu.RLock()
	c := m.clients[7]
	m.mu.RUnlock()
	waitFor(t, "authentication", func() bool { return m.IsConnected(7) })

	m.Remove(7)
	select {
	case _, ok := <-c.Events():
		for ok {
			_, ok = <-c.Events()
		}
	case <-time.After(5 * time.Second):
		t.Fatal("client events channel still open after Remove")
	}
}

func TestSendActionWaitDoesNotModifyHeaders(t *testing.T) {
	c := NewClient(1, "n", "1000", "127.0.0.1", 1, "u", "p")
	headers := map[string]string{"Action": "Command", "Command": "core show uptime"}
	if _, err := c.SendActionWait(headers, 10*time.Millisecond); err == nil {
		t.Fatal("expected not-connected error")
	}
	if _, ok := headers["ActionID"]; ok || len(headers) != 2 {
		t.Errorf("caller's headers modified: %v", headers)
	}
}

func TestSendActionWaitRoutesConcurrentResponses(t *testing.T) {
	// Echo each action's ActionID and Command back as the response.
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		for {
			h, err := readBlock(r)
			if err != nil {
				return
			}
			conn.Write([]byte("Response: Success\r\nActionID: " + h["ActionID"] + //nolint:errcheck
				"\r\nOutput: " + h["Command"] + "\r\n\r\n"))
		}
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", f.port(), "u", "p")
	c.Start(context.Background())
	defer c.Stop()
	waitFor(t, "authentication", c.IsConnected)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := "cmd-" + string(rune('A'+i%26)) + strings.Repeat("x", i)
			evt, err := c.SendActionWait(map[string]string{"Action": "Command", "Command": cmd}, 5*time.Second)
			if err != nil {
				t.Errorf("SendActionWait %d: %v", i, err)
				return
			}
			if got := evt.Get("Output"); got != cmd {
				t.Errorf("call %d got response for %q, want %q", i, got, cmd)
			}
		}(i)
	}
	wg.Wait()
}

func TestNextActionIDUnique(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 10000; i++ {
		id := nextActionID()
		if seen[id] {
			t.Fatalf("duplicate ActionID %q", id)
		}
		seen[id] = true
	}
}

func TestWriteActionRejectsLineBreaks(t *testing.T) {
	for _, h := range []map[string]string{
		{"Action": "Command", "Command": "rpt cmd 1000 ilink 3 2000\r\n\r\nAction: Originate"},
		{"Action": "Command", "Command": "x\nAction: Originate"},
		{"Action": "Command\r\nOriginate"},
		{"Action": "Ping", "X\r\nAction": "Originate"},
	} {
		// The check runs before anything is written, so no connection is
		// needed.
		if err := writeAction(nil, h); err == nil {
			t.Errorf("writeAction(%q) succeeded", h)
		}
	}
}
