package ami

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"allstar-yaamon/internal/db"
)

// rawServer accepts connections on 127.0.0.1 and hands each one to handle
// with no banner or login exchange.
func rawServer(t *testing.T, handle func(conn net.Conn, r *bufio.Reader)) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = conn.Close() }()
				handle(conn, bufio.NewReader(conn))
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return ln.Addr().(*net.TCPAddr).Port
}

// closedPort returns a local port with nothing listening on it.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestEventAccessors(t *testing.T) {
	e := Event{Headers: map[string]string{"Event": "RPT_LINKS", "Node": "1000"}}
	if e.Type() != "RPT_LINKS" || e.Get("Node") != "1000" || e.IsResponse() {
		t.Fatalf("Type %q, Node %q, IsResponse %v", e.Type(), e.Get("Node"), e.IsResponse())
	}
	if !(Event{Headers: map[string]string{"Response": "Success"}}).IsResponse() {
		t.Fatal("IsResponse false for a response")
	}
}

func TestTestConnection(t *testing.T) {
	login := func(reply string) int {
		return rawServer(t, func(conn net.Conn, r *bufio.Reader) {
			conn.Write([]byte("Asterisk Call Manager/1.3\r\n")) //nolint:errcheck
			h, err := readBlock(r)
			if err != nil || h["Action"] != "Login" || h["Username"] != "u" || h["Secret"] != "p" {
				return
			}
			conn.Write([]byte(reply)) //nolint:errcheck
		})
	}

	if err := TestConnection("127.0.0.1",
		login("\r\nResponse: Success\r\nMessage: Authentication accepted\r\n\r\n"), "u", "p"); err != nil {
		t.Fatalf("success: %v", err)
	}
	err := TestConnection("127.0.0.1",
		login("Response: Error\r\nMessage: Authentication failed\r\n\r\n"), "u", "p")
	if err == nil || err.Error() != "Authentication failed" {
		t.Fatalf("failure: err = %v, want the server's message", err)
	}
	err = TestConnection("127.0.0.1", login("Response: Error\r\n\r\n"), "u", "p")
	if err == nil || err.Error() != "authentication failed" {
		t.Fatalf("failure without message: err = %v", err)
	}
	err = TestConnection("127.0.0.1", login("Response: Su"), "u", "p")
	if err == nil || !strings.Contains(err.Error(), "read response") {
		t.Fatalf("truncated reply: err = %v", err)
	}

	noBanner := rawServer(t, func(net.Conn, *bufio.Reader) {})
	if err := TestConnection("127.0.0.1", noBanner, "u", "p"); err == nil ||
		!strings.Contains(err.Error(), "no AMI banner") {
		t.Fatalf("no banner: err = %v", err)
	}
	if err := TestConnection("127.0.0.1", closedPort(t), "u", "p"); err == nil ||
		!strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("closed port: err = %v", err)
	}
}

func TestAuthFailureIsRetried(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	port := rawServer(t, func(conn net.Conn, r *bufio.Reader) {
		mu.Lock()
		attempts++
		mu.Unlock()
		conn.Write([]byte("Asterisk Call Manager/1.3\r\n")) //nolint:errcheck
		if _, err := readBlock(r); err != nil {
			return
		}
		conn.Write([]byte("Response: Error\r\nMessage: Authentication failed\r\n\r\n")) //nolint:errcheck
		_, _ = readBlock(r)                                                                  // wait for the client to hang up
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", port, "u", "bad")
	shortBackoff(c, 10*time.Millisecond, 20*time.Millisecond)
	c.Start(context.Background())
	defer c.Stop()
	waitFor(t, "a second login attempt", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts >= 2
	})
	if c.IsConnected() {
		t.Fatal("connected after a failed login")
	}
}

func TestBannerReadFailureIsRetried(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	port := rawServer(t, func(net.Conn, *bufio.Reader) {
		mu.Lock()
		attempts++
		mu.Unlock()
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", port, "u", "p")
	shortBackoff(c, 10*time.Millisecond, 20*time.Millisecond)
	c.Start(context.Background())
	defer c.Stop()
	waitFor(t, "a second connection", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts >= 2
	})
}

func TestEventsAndCommandOutput(t *testing.T) {
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		conn.Write([]byte("\r\nEvent: RPT_LINKS\r\nNode: 1000\r\n\r\n")) //nolint:errcheck
		for {
			h, err := readBlock(r)
			if err != nil {
				return
			}
			switch h["Command"] {
			case "multi":
				// Asterisk 13+: repeated Output headers.
				conn.Write([]byte("Response: Success\r\nActionID: " + h["ActionID"] + //nolint:errcheck
					"\r\nOutput: line 1\r\nOutput: line 2\r\n\r\n"))
			case "follows":
				// Older Asterisk: raw lines after Response: Follows.
				conn.Write([]byte("Response: Follows\r\nActionID: " + h["ActionID"] + //nolint:errcheck
					"\r\nline a\r\nline b\r\n--END COMMAND--\r\n\r\n"))
			case "fail":
				conn.Write([]byte("Response: Error\r\nActionID: " + h["ActionID"] + //nolint:errcheck
					"\r\nMessage: No such command\r\n\r\n"))
			case "silent":
			}
		}
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", f.port(), "u", "p")
	c.Start(context.Background())
	defer c.Stop()

	deadline := time.After(5 * time.Second)
	for got := false; !got; {
		select {
		case evt := <-c.Events():
			got = evt.Type() == "RPT_LINKS" && evt.Get("Node") == "1000"
		case <-deadline:
			t.Fatal("RPT_LINKS event not delivered")
		}
	}
	waitFor(t, "authentication", c.IsConnected)

	send := func(cmd string, timeout time.Duration) (Event, error) {
		return c.SendActionWait(map[string]string{"Action": "Command", "Command": cmd}, timeout)
	}
	if evt, err := send("multi", 5*time.Second); err != nil || evt.Get("Output") != "line 1\nline 2" {
		t.Fatalf("multi: %q, %v", evt.Get("Output"), err)
	}
	if evt, err := send("follows", 5*time.Second); err != nil || evt.Get("Output") != "line a\nline b" {
		t.Fatalf("follows: %q, %v", evt.Get("Output"), err)
	}
	if _, err := send("fail", 5*time.Second); err == nil || !strings.Contains(err.Error(), "No such command") {
		t.Fatalf("fail: err = %v", err)
	}
	if _, err := send("silent", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("silent: err = %v", err)
	}
}

func TestSendAction(t *testing.T) {
	got := make(chan map[string]string, 1)
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		h, err := readBlock(r)
		if err == nil {
			got <- h
		}
		_, _ = readBlock(r)
	})
	c := NewClient(1, "n", "1000", "127.0.0.1", f.port(), "u", "p")
	if err := c.SendAction(map[string]string{"Action": "Ping"}); err == nil {
		t.Fatal("SendAction succeeded before connecting")
	}
	c.Start(context.Background())
	defer c.Stop()
	waitFor(t, "authentication", c.IsConnected)
	if err := c.SendAction(map[string]string{"Action": "Command", "Command": "rpt fun 1000 *3"}); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-got:
		if h["Action"] != "Command" || h["Command"] != "rpt fun 1000 *3" {
			t.Fatalf("server got %v", h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("action not received")
	}
}

func TestManager(t *testing.T) {
	f := newFakeAMI(t, func(conn net.Conn, r *bufio.Reader) {
		conn.Write([]byte("Event: RPT_ALINKS\r\n\r\n")) //nolint:errcheck
		for {
			h, err := readBlock(r)
			if err != nil {
				return
			}
			if h["ActionID"] != "" {
				conn.Write([]byte("Response: Success\r\nActionID: " + h["ActionID"] + "\r\n\r\n")) //nolint:errcheck
			}
		}
	})
	m := NewManager()
	defer m.Shutdown()
	sub := m.Subscribe()

	node := func(id int64, enabled bool) db.Node {
		return db.Node{ID: id, Name: "n", NodeNumber: "1000", Enabled: enabled,
			AMIHost: "127.0.0.1", AMIPort: f.port(), AMIUser: "u", AMIPass: "p"}
	}
	m.LoadNodes([]db.Node{node(1, true), node(2, false)})
	m.mu.RLock()
	_, has2 := m.clients[2]
	n := len(m.clients)
	m.mu.RUnlock()
	if n != 1 || has2 {
		t.Fatalf("LoadNodes started %d clients (disabled node: %v), want only node 1", n, has2)
	}
	waitFor(t, "node 1 authentication", func() bool { return m.IsConnected(1) })

	select {
	case ne := <-sub:
		if ne.NodeID != 1 {
			t.Fatalf("event from node %d, want 1", ne.NodeID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event fanned out to the subscriber")
	}

	if err := m.SendAction(1, map[string]string{"Action": "Ping"}); err != nil {
		t.Fatalf("SendAction: %v", err)
	}
	if _, err := m.SendActionWait(1, map[string]string{"Action": "Ping"}, 5*time.Second); err != nil {
		t.Fatalf("SendActionWait: %v", err)
	}
	if err := m.SendAction(9, map[string]string{"Action": "Ping"}); err == nil {
		t.Fatal("SendAction to an unknown node succeeded")
	}
	if _, err := m.SendActionWait(9, map[string]string{"Action": "Ping"}, time.Second); err == nil {
		t.Fatal("SendActionWait to an unknown node succeeded")
	}
	if m.IsConnected(9) {
		t.Fatal("unknown node reported connected")
	}

	// Re-adding a node as disabled stops its client.
	m.Add(node(1, false))
	if m.IsConnected(1) {
		t.Fatal("disabled node still connected")
	}
}

func TestManagerAddDefaults(t *testing.T) {
	m := NewManager()
	defer m.Shutdown()
	m.Add(db.Node{ID: 1, Enabled: true})
	m.mu.RLock()
	c := m.clients[1]
	m.mu.RUnlock()
	if c.host != "localhost" || c.port != 5038 {
		t.Fatalf("host %q port %d, want localhost 5038", c.host, c.port)
	}
}
