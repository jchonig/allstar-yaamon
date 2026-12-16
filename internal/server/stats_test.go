package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"allstar-yaamon/internal/ami"
	"allstar-yaamon/internal/aslstats"
	"allstar-yaamon/internal/astdb"
	"allstar-yaamon/internal/config"
	"allstar-yaamon/internal/db"
)

// fakeASL is an AllStarLink stats endpoint. Every node reports callsign
// "C<number>" and a link to 9999. It counts individual and bulk requests.
type fakeASL struct {
	single, bulk atomic.Int32
}

func entryJSON(num string) string {
	return fmt.Sprintf(`{"node":{"callsign":"C%s","node_frequency":"desc"},"stats":{"data":{"keyed":true,"totaltxtime":"5","totalkeyups":2,"links":["9999"]}}}`, num)
}

func newFakeASL(t *testing.T, e *apiEnv) *fakeASL {
	t.Helper()
	f := &fakeASL{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		num := strings.TrimPrefix(r.URL.Path, "/api/stats/")
		if num == "" {
			f.bulk.Add(1)
			parts := make([]string, 0, 20)
			for i := 0; i < 20; i++ {
				n := itoa(int64(5000 + i))
				parts = append(parts, `"`+n+`":`+entryJSON(n))
			}
			_, _ = w.Write([]byte("{" + strings.Join(parts, ",") + "}"))
			return
		}
		f.single.Add(1)
		_, _ = w.Write([]byte(entryJSON(num)))
	}))
	t.Cleanup(ts.Close)
	e.s.fetcher = aslstats.New(ts.URL)
	return f
}

// nextEvent reads the next published SSE payload from ch.
func nextEvent(t *testing.T, ch <-chan []byte) map[string]any {
	t.Helper()
	select {
	case data := <-ch:
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no SSE event published")
		return nil
	}
}

func TestListCommandsByRole(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	e.s.cfg.Commands.Commands = []config.NodeCommand{
		{Name: "Status", Cmd: "rpt stats {node}", Role: "readonly", Group: "info"},
		{Name: "Link", Cmd: "rpt cmd {node} ilink 3 {target}", Role: "readwrite",
			Args: []config.CommandArg{{Name: "target", Label: "Node", Type: "node_number"}}},
		{Name: "Restart", Cmd: "core restart now", Role: "admin"},
	}
	list := func(perm string) []commandListItem {
		w := call(e.s.handleAPIListCommands, e.req(perm, "GET", "/", nil, "id", itoa(n.ID)))
		wantStatus(t, w, http.StatusOK)
		var items []commandListItem
		decode(t, w, &items)
		return items
	}
	if got := list("readonly"); len(got) != 1 || got[0].Name != "Status" || got[0].Group != "info" {
		t.Fatalf("readonly sees %+v", got)
	}
	got := list("readwrite")
	if len(got) != 2 || got[1].Index != 1 || len(got[1].Args) != 1 ||
		got[1].Check != computeCheck(1, "rpt cmd {node} ilink 3 {target}") {
		t.Fatalf("readwrite sees %+v", got)
	}
	if got := list("admin"); len(got) != 3 {
		t.Fatalf("admin sees %d commands", len(got))
	}

	e.s.cfg.Commands.Commands = nil
	if got := list("admin"); got == nil || len(got) != 0 {
		t.Fatalf("no commands: %#v, want an empty list", got)
	}
	wantStatus(t, call(e.s.handleAPIListCommands, e.req("admin", "GET", "/", nil, "id", "x")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIListCommands, e.req("admin", "GET", "/", nil, "id", "99")), http.StatusNotFound)
}

func TestRunCommand(t *testing.T) {
	e := newAPIEnv(t)
	f := newFakeAMI(t, func(a map[string]string) string {
		switch a["Command"] {
		case "rpt stats 1000":
			return "Response: Success\r\nOutput: up 3 days\r\n"
		case "rpt playback 1000":
			return "Response: Error\r\nMessage: Command output follows but no following output\r\n"
		default:
			return "Response: Error\r\nMessage: No such command\r\n"
		}
	})
	n := e.connectedNode(f, "Home", "1000")
	id := itoa(n.ID)
	e.s.cfg.Commands.Commands = []config.NodeCommand{
		{Name: "Status", Cmd: "rpt stats {node}", Role: "readonly"},
		{Name: "Play", Cmd: "rpt playback {node}", Role: "readwrite"},
		{Name: "Bad", Cmd: "bogus", Role: "readonly"},
		{Name: "Restart", Cmd: "core restart now", Role: "admin"},
		{Name: "Say", Cmd: "say {missing}", Role: "readonly"},
	}
	run := func(perm string, index int, check string) map[string]any {
		if check == "" {
			check = computeCheck(index, e.s.cfg.Commands.Commands[index].Cmd)
		}
		w := call(e.s.handleAPIRunCommand, e.req(perm, "POST", "/",
			map[string]any{"index": index, "check": check}, "id", id))
		if w.Code != http.StatusOK {
			return map[string]any{"status": float64(w.Code)}
		}
		var m map[string]any
		decode(t, w, &m)
		return m
	}

	if m := run("readonly", 0, ""); m["ok"] != true || m["output"] != "up 3 days" {
		t.Fatalf("status: %v", m)
	}
	if m := run("readwrite", 1, ""); m["ok"] != true || m["output"] != "" {
		t.Fatalf("no-output command: %v", m)
	}
	if m := run("readonly", 2, ""); m["ok"] != false || !strings.Contains(m["error"].(string), "No such command") {
		t.Fatalf("failing command: %v", m)
	}
	for name, tt := range map[string]struct {
		perm  string
		index int
		check string
		want  float64
	}{
		"forbidden":      {"readwrite", 3, "", http.StatusForbidden},
		"check mismatch": {"admin", 0, "0000000000000000", http.StatusBadRequest},
		"bad index":      {"admin", 9, "x", http.StatusBadRequest},
		"negative index": {"admin", -1, "x", http.StatusBadRequest},
		"placeholder":    {"admin", 4, "", http.StatusBadRequest},
	} {
		if tt.index >= 0 && tt.index < len(e.s.cfg.Commands.Commands) && tt.check == "" {
			tt.check = computeCheck(tt.index, e.s.cfg.Commands.Commands[tt.index].Cmd)
		}
		if m := run(tt.perm, tt.index, tt.check); m["status"] != tt.want {
			t.Errorf("%s: %v, want status %v", name, m, tt.want)
		}
	}

	wantStatus(t, call(e.s.handleAPIRunCommand, e.req("admin", "POST", "/", "{", "id", id)), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIRunCommand, e.req("admin", "POST", "/", nil, "id", "x")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIRunCommand, e.req("admin", "POST", "/", nil, "id", "99")), http.StatusNotFound)
}

func TestConnectModes(t *testing.T) {
	e := newAPIEnv(t)
	f := newFakeAMI(t, func(a map[string]string) string {
		if strings.HasSuffix(a["Command"], "9999") {
			return "Response: Error\r\nMessage: failed\r\n"
		}
		return "Response: Success\r\n"
	})
	n := e.connectedNode(f, "Home", "1000")
	id := itoa(n.ID)
	post := func(h http.HandlerFunc, body any) map[string]any {
		w := call(h, e.req("readwrite", "POST", "/", body, "id", id))
		wantStatus(t, w, http.StatusOK)
		var m map[string]any
		decode(t, w, &m)
		return m
	}
	post(e.s.handleConnect, map[string]any{"target": "2000", "mode": "monitor_perm"})
	e.s.linksCache.set(n.ID, map[string]LinkState{"2000": {Type: "M"}})
	post(e.s.handleConnect, map[string]any{"target": "2001", "mode": "bogus", "exclusive": true})
	post(e.s.handleDisconnect, map[string]any{"target": "2000", "permanent": true})
	if m := post(e.s.handleConnect, map[string]any{"target": "9999"}); m["ok"] != false {
		t.Fatalf("failed connect: %v", m)
	}
	if m := post(e.s.handleDisconnect, map[string]any{"target": "9999"}); m["ok"] != false {
		t.Fatalf("failed disconnect: %v", m)
	}
	var cmds []string
	for _, a := range f.actions() {
		cmds = append(cmds, a["Command"])
	}
	want := []string{
		"rpt cmd 1000 ilink 12 2000",
		"rpt cmd 1000 ilink 6", "rpt cmd 1000 ilink 3 2001",
		"rpt cmd 1000 ilink 11 2000",
		"rpt cmd 1000 ilink 3 9999",
		"rpt cmd 1000 ilink 1 9999",
	}
	if strings.Join(cmds, "|") != strings.Join(want, "|") {
		t.Fatalf("AMI commands\n got %q\nwant %q", cmds, want)
	}

	for _, h := range []http.HandlerFunc{e.s.handleConnect, e.s.handleDisconnect} {
		wantStatus(t, call(h, e.req("readwrite", "POST", "/", nil, "id", "x")), http.StatusBadRequest)
		wantStatus(t, call(h, e.req("readwrite", "POST", "/", nil, "id", "99")), http.StatusNotFound)
	}
	wantStatus(t, call(e.s.handleDisconnect, e.req("readwrite", "POST", "/", "{", "id", id)), http.StatusBadRequest)
}

func TestConnections(t *testing.T) {
	e := newAPIEnv(t)
	e.s.nodeDB = &stubAstDB{nodes: map[string]astdb.Node{"3000": {Callsign: "K1ABC", Description: "Club", Location: "Boston"}}}
	e.s.statsCache.update(map[string]aslstats.NodeStats{
		"2000": {NodeNumber: "2000", Callsign: "W1AW", ConnectedLinks: 2, LinkedNodes: []string{"3000", "4000"}, FetchedAt: time.Now()},
		"4000": {NodeNumber: "4000", Keyed: true, FetchedAt: time.Now()},
	})
	get := func(num string) connResponse {
		w := call(e.s.handleAPIConnections, e.req("readonly", "GET", "/", nil, "id", "1", "nodeNumber", num))
		wantStatus(t, w, http.StatusOK)
		var c connResponse
		decode(t, w, &c)
		return c
	}
	c := get("2000")
	if c.Callsign != "W1AW" || c.LCnt != 2 || c.CacheAgeSeconds < 0 || len(c.Connections) != 2 ||
		c.Connections[0].Location != "Boston" || !c.Connections[1].Keyed {
		t.Fatalf("connections %+v", c)
	}
	if c := get("7000"); c.CacheAgeSeconds != -1 || len(c.Connections) != 0 {
		t.Fatalf("uncached node %+v", c)
	}
	wantStatus(t, call(e.s.handleAPIConnections, e.req("readonly", "GET", "/", nil, "id", "x")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIConnections, e.req("readonly", "GET", "/", nil, "id", "1")), http.StatusBadRequest)
}

func TestFavicon(t *testing.T) {
	e := newAPIEnv(t)
	serve := e.s.serveFavicon("favicon.ico", "image/x-icon")

	// No custom icon and no embedded files in tests.
	wantStatus(t, call(serve, e.req("readonly", "GET", "/", nil)), http.StatusNotFound)

	png := "\x89PNG\r\n\x1a\nrest"
	wantStatus(t, call(e.s.handleAPIUploadFavicon, e.req("admin", "POST", "/", png)), http.StatusOK)
	w := call(serve, e.req("readonly", "GET", "/", nil))
	wantStatus(t, w, http.StatusOK)
	if w.Body.String() != png || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("served %q as %q", w.Body.String(), w.Header().Get("Content-Type"))
	}

	for name, body := range map[string]string{
		"too small": "ab",
		"not image": "hello world",
		"too large": "\x89PNG" + strings.Repeat("x", faviconMaxBytes),
	} {
		if w := call(e.s.handleAPIUploadFavicon, e.req("admin", "POST", "/", body)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, w.Code)
		}
	}
	for _, body := range []string{"\x00\x00\x01\x00ico", "\xff\xd8\xffjpeg"} {
		wantStatus(t, call(e.s.handleAPIUploadFavicon, e.req("admin", "POST", "/", body)), http.StatusOK)
	}

	wantStatus(t, call(e.s.handleAPIDeleteFavicon, e.req("admin", "DELETE", "/", nil)), http.StatusOK)
	wantStatus(t, call(serve, e.req("readonly", "GET", "/", nil)), http.StatusNotFound)

	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIUploadFavicon, e.req("admin", "POST", "/", png)), http.StatusInternalServerError)
	wantStatus(t, call(e.s.handleAPIDeleteFavicon, e.req("admin", "DELETE", "/", nil)), http.StatusInternalServerError)
}

func TestImageSniffers(t *testing.T) {
	if !isGIF([]byte("GIF89a")) || isGIF([]byte("GIF")) {
		t.Fatal("isGIF")
	}
	if !isWEBP([]byte("RIFF\x00\x00\x00\x00WEBP")) || isWEBP([]byte("RIFF")) {
		t.Fatal("isWEBP")
	}
}

func TestNodeStatsHandler(t *testing.T) {
	e := newAPIEnv(t)
	n := e.node("Home", "1000")
	id := itoa(n.ID)
	if _, err := e.db.CreateFavorite(context.Background(), favorite(n.ID, "2000")); err != nil {
		t.Fatal(err)
	}
	e.s.nodeDB = &stubAstDB{nodes: map[string]astdb.Node{"2000": {Callsign: "W1AW", Location: "CT"}}}
	e.s.statsCache.update(map[string]aslstats.NodeStats{
		"1000": {NodeNumber: "1000", Location: "Home", FetchedAt: time.Now()},
		"2000": {NodeNumber: "2000", FetchedAt: time.Now()},
		"3000": {NodeNumber: "3000", FetchedAt: time.Now()},
	})
	w := call(e.s.handleAPINodeStats, e.req("readonly", "GET", "/", nil, "id", id))
	wantStatus(t, w, http.StatusOK)
	var got map[string]aslstats.NodeStats
	decode(t, w, &got)
	if len(got) != 2 || got["2000"].Callsign != "W1AW" || got["2000"].Location != "CT" || got["1000"].Location != "Home" {
		t.Fatalf("stats %+v", got)
	}
	wantStatus(t, call(e.s.handleAPINodeStats, e.req("readonly", "GET", "/", nil, "id", "x")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPINodeStats, e.req("readonly", "GET", "/", nil, "id", "99")), http.StatusNotFound)
}

func TestPollStats(t *testing.T) {
	e := newAPIEnv(t)
	asl := newFakeASL(t, e)
	home, err := e.db.CreateNode(context.Background(), nodeWithPort("Home", "1000", 5038))
	if err != nil {
		t.Fatal(err)
	}
	home.Enabled = true
	if err := e.db.UpdateNode(context.Background(), *home); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.CreateFavorite(context.Background(), favorite(home.ID, "2000")); err != nil {
		t.Fatal(err)
	}
	// The link is also a favorite, so only 2 nodes are fetched and the
	// fetcher's rate limit doesn't hold the test up.
	e.s.linksCache.set(home.ID, map[string]LinkState{"2000": {Type: "T"}})
	e.s.homeNodeNums.Store("1000", home.ID)

	// Nobody subscribed: nothing is fetched.
	e.s.pollStats(context.Background())
	if asl.single.Load() != 0 {
		t.Fatal("fetched without subscribers")
	}

	ch, cancel := e.s.sseBroker.Subscribe(home.ID)
	defer cancel()
	e.s.pollStats(context.Background())
	m := nextEvent(t, ch)
	stats := m["stats"].(map[string]any)
	if m["type"] != "stats" || len(stats) != 2 || asl.single.Load() != 2 {
		t.Fatalf("event %v after %d fetches", m, asl.single.Load())
	}
	// The home node's link count comes from AMI, not the stats API.
	if got := stats["1000"].(map[string]any)["connected_links"]; got != float64(1) {
		t.Fatalf("home connected_links %v, want 1 from AMI", got)
	}
	saved, err := e.db.LoadStatsCache(context.Background())
	if err != nil || len(saved) != 2 {
		t.Fatalf("saved %d entries, %v", len(saved), err)
	}

	// Everything is fresh now: publish from cache without fetching.
	e.s.pollStats(context.Background())
	nextEvent(t, ch)
	if asl.single.Load() != 2 {
		t.Fatalf("%d fetches, want no new ones", asl.single.Load())
	}

	// A fresh cache loads what was saved.
	c := newStatsCache()
	if err := c.loadFromDB(context.Background(), e.db); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.get("2000"); !ok {
		t.Fatal("loadFromDB missed 2000")
	}
}

// The fetcher allows 2 individual requests up front and one more every 6
// s, so the individual paths here run on a cancelled context: they return
// at once with no results.
func TestFetchAdaptive(t *testing.T) {
	e := newAPIEnv(t)
	asl := newFakeASL(t, e)
	many := make([]string, bulkHighMark+1)
	for i := range many {
		many[i] = itoa(int64(5000 + i))
	}
	done, cancel := context.WithCancel(context.Background())
	cancel()

	// Above the high mark: one bulk request returns everything.
	got := e.s.fetchAdaptive(context.Background(), many)
	if asl.bulk.Load() != 1 || len(got) != 20 || !e.s.inBulkMode {
		t.Fatalf("bulk: %d requests, %d results", asl.bulk.Load(), len(got))
	}
	// In the hysteresis band the mode stays bulk, but the bulk interval
	// hasn't passed, so it fetches individually.
	e.s.fetchAdaptive(done, many[:bulkLowMark+1])
	if asl.bulk.Load() != 1 || !e.s.inBulkMode {
		t.Fatalf("%d bulk requests, bulk mode %v", asl.bulk.Load(), e.s.inBulkMode)
	}
	// At or below the low mark: individual mode.
	e.s.fetchAdaptive(done, many[:1])
	if e.s.inBulkMode {
		t.Fatal("still in bulk mode below the low mark")
	}

	// A failing bulk request falls back to individual fetches.
	e.s.lastBulkAt = time.Time{}
	if got := e.s.fetchAdaptive(done, many); len(got) != 0 || asl.bulk.Load() != 1 {
		t.Fatalf("fallback: %d results, %d bulk requests", len(got), asl.bulk.Load())
	}
	if !e.s.lastBulkAt.IsZero() {
		t.Fatal("a failed bulk request was recorded as done")
	}
}

func TestPollNodeStatsAndSSE(t *testing.T) {
	e := newAPIEnv(t)
	asl := newFakeASL(t, e)
	n := e.node("Home", "1000")
	if _, err := e.db.CreateFavorite(context.Background(), favorite(n.ID, "2000")); err != nil {
		t.Fatal(err)
	}
	e.s.statsCache.update(map[string]aslstats.NodeStats{"2000": {NodeNumber: "2000", FetchedAt: time.Now()}})
	e.s.linksCache.set(n.ID, map[string]LinkState{"3000": {Type: "T"}})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("nodeID", r.URL.Query().Get("id"))
		e.s.handleSSE(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
	}))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/?id=" + itoa(n.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	rd := bufio.NewReader(resp.Body)
	var types []string
	for len(types) < 3 {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("after %v: %v", types, err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var m map[string]any
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				t.Fatal(err)
			}
			types = append(types, m["type"].(string))
		}
	}
	// Cached stats and links first, then the fresh fetch.
	if strings.Join(types, ",") != "stats,links,stats" {
		t.Fatalf("event types %v", types)
	}
	// 2000 was fresh; 1000 and 3000 were fetched.
	if asl.single.Load() != 2 {
		t.Fatalf("%d fetches, want 2", asl.single.Load())
	}

	wantStatus(t, call(e.s.handleSSE, e.req("readonly", "GET", "/", nil, "nodeID", "x")), http.StatusBadRequest)
}

func TestLinksPollingAndAMIEvents(t *testing.T) {
	e := newAPIEnv(t)
	var alinks atomic.Value
	alinks.Store("1,2000TU")
	f := newFakeAMI(t, func(a map[string]string) string {
		if a["Action"] == "Ping" {
			return "Response: Success\r\n\r\nEvent: DTMF\r\nDigit: 7\r\n"
		}
		return "Response: Success\r\nOutput: RPT_TXKEYED=1\r\nOutput: RPT_ALINKS=" + alinks.Load().(string) + "\r\n"
	})
	n := e.connectedNode(f, "Home", "1000")
	ch, cancel := e.s.sseBroker.Subscribe(n.ID)
	defer cancel()

	e.s.pollLinks(context.Background())
	m := nextEvent(t, ch)
	if m["type"] != "links" || m["tx_keyed"] != true || len(m["links"].(map[string]any)) != 1 {
		t.Fatalf("links event %v", m)
	}
	if id, ok := e.s.homeNodeNums.Load("1000"); !ok || id.(int64) != n.ID {
		t.Fatal("pollLinks didn't record the home node number")
	}

	// No change: no event.
	e.s.pollLinks(context.Background())
	select {
	case m := <-ch:
		t.Fatalf("unexpected event %s", m)
	case <-time.After(100 * time.Millisecond):
	}

	// Link events re-poll and publish changes.
	ctx := context.Background()
	for i, evt := range []string{"NodeConn", "NodeDisconn", "Hangup", "FullyBooted"} {
		alinks.Store(fmt.Sprintf("1,%dTK", 3000+i))
		e.s.handleAMIEvent(ctx, n.ID, ami.Event{Headers: map[string]string{"Event": evt}})
		if m := nextEvent(t, ch); m["type"] != "links" {
			t.Fatalf("%s: event %v", evt, m)
		}
	}

	e.s.handleAMIEvent(ctx, n.ID, ami.Event{Headers: map[string]string{"Event": "DTMF", "Digit": "5", "Channel": "x"}})
	if m := nextEvent(t, ch); m["type"] != "dtmf" || m["digit"] != "5" {
		t.Fatalf("dtmf event %v", m)
	}
	e.s.handleAMIEvent(ctx, n.ID, ami.Event{Headers: map[string]string{"Event": "DTMF"}})
	e.s.handleAMIEvent(ctx, 99, ami.Event{Headers: map[string]string{"Event": "NodeConn"}})
	select {
	case m := <-ch:
		t.Fatalf("unexpected event %s", m)
	case <-time.After(100 * time.Millisecond):
	}

	// The listener forwards manager events. The fake AMI follows its reply
	// to a Ping with a DTMF event.
	lctx, lcancel := context.WithCancel(ctx)
	defer lcancel()
	e.s.startAMIEventListener(lctx)
	if err := e.s.amiMgr.SendAction(n.ID, map[string]string{"Action": "Ping", "ActionID": "p1"}); err != nil {
		t.Fatal(err)
	}
	if m := nextEvent(t, ch); m["type"] != "dtmf" || m["digit"] != "7" {
		t.Fatalf("listener event %v", m)
	}
}

// favorite returns a favorite of node nodeID for AllStar node num.
func favorite(nodeID int64, num string) db.Favorite {
	return db.Favorite{NodeID: nodeID, NodeNumber: num}
}
