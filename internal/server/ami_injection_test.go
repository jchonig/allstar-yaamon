package server

import (
	"net/http"
	"testing"
	"time"

	"allstar-yaamon/internal/config"
)

// okReply answers every AMI action with success.
func okReply(map[string]string) string { return "Response: Success\r\n" }

// wantOnlyCommands fails if the fake AMI received anything other than the
// given Command actions, in order.
func wantOnlyCommands(t *testing.T, f *fakeAMI, want ...string) {
	t.Helper()
	got := f.actions()
	if len(got) != len(want) {
		t.Fatalf("AMI received %d actions %v, want %d", len(got), got, len(want))
	}
	for i, a := range got {
		if a["Action"] != "Command" || a["Command"] != want[i] {
			t.Fatalf("AMI action %d = %v, want Command %q", i, a, want[i])
		}
	}
}

func TestRunCommandRejectsInjection(t *testing.T) {
	e := newAPIEnv(t)
	f := newFakeAMI(t, okReply)
	n := e.connectedNode(f, "Home", "1000")
	id := itoa(n.ID)

	tmpl := "rpt cmd {node} ilink 3 {target}"
	e.s.cfg.Commands.Commands = []config.NodeCommand{
		{Name: "Link", Cmd: tmpl, Role: "readwrite",
			Args: []config.CommandArg{{Name: "target", Label: "Node", Type: "node_number"}}},
		{Name: "Say", Cmd: "rpt localplay {node} {file}", Role: "readwrite",
			Args: []config.CommandArg{{Name: "file", Label: "File", Type: "string"}}},
	}
	run := func(index int, args map[string]string) int {
		cmd := e.s.cfg.Commands.Commands[index].Cmd
		w := call(e.s.handleAPIRunCommand, e.req("readwrite", "POST", "/", map[string]any{
			"index": index, "check": computeCheck(index, cmd), "args": args,
		}, "id", id))
		return w.Code
	}

	for name, tt := range map[string]struct {
		index int
		args  map[string]string
	}{
		"CRLF in node number": {0, map[string]string{"target": "2000\r\n\r\nAction: Originate\r\nChannel: Local/1@x"}},
		"short node number":   {0, map[string]string{"target": "12"}},
		"missing node number": {0, map[string]string{}},
		"CRLF in string":      {1, map[string]string{"file": "x\r\n\r\nAction: Originate"}},
		"tab in string":       {1, map[string]string{"file": "x\ty"}},
	} {
		if code := run(tt.index, tt.args); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, code)
		}
	}

	if code := run(0, map[string]string{"target": "2000"}); code != http.StatusOK {
		t.Fatalf("valid command: status %d", code)
	}
	if code := run(1, map[string]string{"file": "sounds/id"}); code != http.StatusOK {
		t.Fatalf("valid string arg: status %d", code)
	}
	wantOnlyCommands(t, f, "rpt cmd 1000 ilink 3 2000", "rpt localplay 1000 sounds/id")
}

func TestConnectDisconnectRejectInjection(t *testing.T) {
	e := newAPIEnv(t)
	f := newFakeAMI(t, okReply)
	n := e.connectedNode(f, "Home", "1000")
	id := itoa(n.ID)
	inject := "2000\r\n\r\nAction: Originate\r\nChannel: Local/1@x"

	for _, target := range []string{inject, "", "12", "KR4YXX"} {
		w := call(e.s.handleConnect, e.req("readwrite", "POST", "/", map[string]any{"target": target}, "id", id))
		wantStatus(t, w, http.StatusBadRequest)
	}
	for _, target := range []string{inject, "2000 1", "KR4-YXX"} {
		w := call(e.s.handleDisconnect, e.req("readwrite", "POST", "/", map[string]any{"target": target}, "id", id))
		wantStatus(t, w, http.StatusBadRequest)
	}

	// Valid targets still work, including a callsign link (IAXRPT client).
	wantStatus(t, call(e.s.handleConnect, e.req("readwrite", "POST", "/", map[string]any{"target": "2000"}, "id", id)), http.StatusOK)
	wantStatus(t, call(e.s.handleDisconnect, e.req("readwrite", "POST", "/", map[string]any{"target": "KR4YXX"}, "id", id)), http.StatusOK)
	wantStatus(t, call(e.s.handleDisconnect, e.req("readwrite", "POST", "/", nil, "id", id)), http.StatusOK)

	// Give the fake AMI a moment to record the last action.
	deadline := time.Now().Add(2 * time.Second)
	for len(f.actions()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	wantOnlyCommands(t, f, "rpt cmd 1000 ilink 3 2000", "rpt cmd 1000 ilink 1 KR4YXX", "rpt cmd 1000 ilink 6")
}
