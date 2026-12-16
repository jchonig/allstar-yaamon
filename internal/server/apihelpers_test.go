package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"

	"allstar-yaamon/internal/ami"
	"allstar-yaamon/internal/astdb"
	"allstar-yaamon/internal/auth"
	"allstar-yaamon/internal/db"
	"allstar-yaamon/internal/sse"
)

// apiEnv is a Server on a fresh database with an admin session, for
// calling API handlers directly.
type apiEnv struct {
	t   *testing.T
	s   *Server
	db  *db.DB
	mgr *auth.Manager
}

func newAPIEnv(t *testing.T) *apiEnv {
	t.Helper()
	s, database, mgr := newProfileTestServer(t)
	s.nodeDB = &stubAstDB{nodes: map[string]astdb.Node{}}
	s.webFS = fstest.MapFS{} // no templates or static files
	s.amiMgr = ami.NewManager()
	t.Cleanup(s.amiMgr.Shutdown)
	s.sseBroker = sse.NewBroker()
	s.loginLimiter = &loginLimiter{records: make(map[string]*ipRecord)}
	return &apiEnv{t: t, s: s, db: database, mgr: mgr}
}

// node creates a node and returns it.
func (e *apiEnv) node(name, number string) *db.Node {
	e.t.Helper()
	n, err := e.db.CreateNode(context.Background(), db.Node{
		Name: name, NodeNumber: number, AMIHost: "127.0.0.1", AMIPort: 5038,
		AMIUser: "admin", AMIPass: "secret",
	})
	if err != nil {
		e.t.Fatalf("CreateNode: %v", err)
	}
	return n
}

// req builds a request as the given permission level, with a JSON body
// when body is not nil, and chi URL parameters as key/value pairs.
func (e *apiEnv) req(perm, method, target string, body any, params ...string) *http.Request {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			rdr = bytes.NewBufferString(s)
		} else {
			b, err := json.Marshal(body)
			if err != nil {
				e.t.Fatal(err)
			}
			rdr = bytes.NewReader(b)
		}
	}
	r := authedReq(e.t, e.mgr, 1, perm, perm, "", "", method, target, rdr)
	if len(params) > 0 {
		rctx := chi.NewRouteContext()
		for i := 0; i+1 < len(params); i += 2 {
			rctx.URLParams.Add(params[i], params[i+1])
		}
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	}
	return r
}

// call runs handler h on r and returns the recorder.
func call(h http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// decode unmarshals the recorder's body into v.
func decode(t *testing.T, w *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("decoding %q: %v", w.Body.String(), err)
	}
}

// wantStatus fails the test when w's status is not want.
func wantStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d; body %q", w.Code, want, w.Body.String())
	}
}

// nodeWithPort returns a disabled node whose AMI endpoint is 127.0.0.1:port.
func nodeWithPort(name, number string, port int) db.Node {
	return db.Node{Name: name, NodeNumber: number, AMIHost: "127.0.0.1", AMIPort: port, AMIUser: "u", AMIPass: "p"}
}

// fakeAMI is an AMI endpoint on 127.0.0.1 that accepts any login and
// answers each action with reply(action). Every action block it reads is
// recorded, in order.
type fakeAMI struct {
	port int
	mu   sync.Mutex
	got  []map[string]string
}

func (f *fakeAMI) actions() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.got...)
}

func newFakeAMI(t *testing.T, reply func(action map[string]string) string) *fakeAMI {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAMI{port: ln.Addr().(*net.TCPAddr).Port}
	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			conns = append(conns, conn)
			f.mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = conn.Close() }()
				conn.Write([]byte("Asterisk Call Manager/1.3\r\n")) //nolint:errcheck
				r := bufio.NewReader(conn)
				for {
					h := map[string]string{}
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						line = strings.TrimRight(line, "\r\n")
						if line == "" {
							break
						}
						if k, v, ok := strings.Cut(line, ": "); ok {
							h[k] = v
						}
					}
					if len(h) == 0 {
						continue
					}
					if h["Action"] == "Login" {
						conn.Write([]byte("Response: Success\r\nActionID: " + h["ActionID"] + //nolint:errcheck
							"\r\nMessage: Authentication accepted\r\n\r\n"))
						continue
					}
					f.mu.Lock()
					f.got = append(f.got, h)
					f.mu.Unlock()
					if reply != nil {
						if out := reply(h); out != "" {
							conn.Write([]byte("ActionID: " + h["ActionID"] + "\r\n" + out + "\r\n")) //nolint:errcheck
						}
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for _, c := range conns {
			_ = c.Close()
		}
		f.mu.Unlock()
		wg.Wait()
	})
	return f
}

// connectedNode creates an enabled node on fake AMI f and waits until its
// AMI client is authenticated.
func (e *apiEnv) connectedNode(f *fakeAMI, name, number string) *db.Node {
	e.t.Helper()
	n, err := e.db.CreateNode(context.Background(), db.Node{
		Name: name, NodeNumber: number, AMIHost: "127.0.0.1", AMIPort: f.port,
		AMIUser: "u", AMIPass: "p", Enabled: true,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.s.amiMgr.Add(*n)
	deadline := time.Now().Add(5 * time.Second)
	for !e.s.amiMgr.IsConnected(n.ID) {
		if time.Now().After(deadline) {
			e.t.Fatal("AMI client never authenticated")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return n
}
