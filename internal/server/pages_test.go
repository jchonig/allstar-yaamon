package server

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"allstar-yaamon/internal/db"
)

// stubTemplates makes every page render its data with %v, so tests can
// check what a handler passed to the template without the embedded files.
func stubTemplates(s *Server) {
	s.tmpls = map[string]*template.Template{}
	for _, p := range []string{"login", "dashboard", "setup", "nodes", "users", "backup", "favorites", "graph"} {
		s.tmpls[p] = template.Must(template.New(p).Parse(`{{define "base"}}` + p + `: {{printf "%v" .}}{{end}}`))
	}
}

// form builds a form POST as an anonymous user from remote address ip.
func form(target, ip string, vals url.Values) *http.Request {
	r := httptest.NewRequest("POST", target, strings.NewReader(vals.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = ip + ":1234"
	return r
}

func wantRedirect(t *testing.T, w *httptest.ResponseRecorder, code int, loc string) {
	t.Helper()
	if w.Code != code || w.Header().Get("Location") != loc {
		t.Fatalf("got %d to %q, want %d to %q", w.Code, w.Header().Get("Location"), code, loc)
	}
}

func hasCookie(w *httptest.ResponseRecorder, name, value string) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == name && (value == "" || c.Value == value) {
			return true
		}
	}
	return false
}

func TestHealth(t *testing.T) {
	e := newAPIEnv(t)
	w := call(e.s.handleHealth, httptest.NewRequest("GET", "/health", nil))
	if w.Body.String() != "{\"status\":\"ok\"}\n" {
		t.Fatalf("body %q", w.Body.String())
	}
}

func TestRenderMissingTemplate(t *testing.T) {
	e := newAPIEnv(t)
	w := httptest.NewRecorder()
	e.s.render(w, "nope", nil)
	wantStatus(t, w, http.StatusInternalServerError)
}

func TestSetup(t *testing.T) {
	e := newAPIEnv(t)
	stubTemplates(e.s)
	e.s.cfg.Server.BasePath = "/bp"

	w := call(e.s.handleSetupGet, httptest.NewRequest("GET", "/bp/setup", nil))
	wantStatus(t, w, http.StatusOK)
	if !strings.HasPrefix(w.Body.String(), "setup:") {
		t.Fatalf("body %q", w.Body.String())
	}

	for name, tt := range map[string]struct {
		vals url.Values
		want string
	}{
		"no username": {url.Values{"password": {"password123"}, "confirm": {"password123"}}, "Username is required"},
		"mismatch":    {url.Values{"username": {"root"}, "password": {"password123"}, "confirm": {"x"}}, "Passwords do not match"},
		"short":       {url.Values{"username": {"root"}, "password": {"short"}, "confirm": {"short"}}, "password"},
	} {
		w := call(e.s.handleSetupPost, form("/bp/setup", "192.0.2.1", tt.vals))
		if !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("%s: body %q, want %q", name, w.Body.String(), tt.want)
		}
	}

	w = call(e.s.handleSetupPost, form("/bp/setup", "192.0.2.1",
		url.Values{"username": {"root"}, "password": {"password123"}, "confirm": {"password123"}}))
	wantRedirect(t, w, http.StatusSeeOther, "/bp/dashboard")
	if !hasCookie(w, "yaamon_session", "") {
		t.Fatalf("no session cookie in %v", w.Result().Cookies())
	}
	u, err := e.db.GetUser(context.Background(), "root")
	if err != nil || u.Permission != db.PermSuperuser {
		t.Fatalf("user %+v, %v", u, err)
	}

	// Once a user exists, setup redirects to login.
	wantRedirect(t, call(e.s.handleSetupGet, httptest.NewRequest("GET", "/bp/setup", nil)), http.StatusFound, "/bp/login")
	wantRedirect(t, call(e.s.handleSetupPost, form("/bp/setup", "192.0.2.1", nil)), http.StatusFound, "/bp/login")
}

func TestLogin(t *testing.T) {
	e := newAPIEnv(t)
	stubTemplates(e.s)

	// No users yet: login sends you to setup.
	wantRedirect(t, call(e.s.handleLoginGet, httptest.NewRequest("GET", "/login", nil)), http.StatusFound, "/setup")

	seedUser(t, e.db, "alice", "password123", db.PermReadWrite)
	if _, err := e.db.CreateUser(context.Background(), "proxied", "*", db.PermReadOnly); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(e.s.handleLoginGet, httptest.NewRequest("GET", "/login", nil)), http.StatusOK)
	wantRedirect(t, call(e.s.handleLoginGet, e.req("readonly", "GET", "/login", nil)), http.StatusFound, "/dashboard")

	login := func(ip, user, pw, next string) *httptest.ResponseRecorder {
		return call(e.s.handleLoginPost, form("/login", ip, url.Values{"username": {user}, "password": {pw}, "next": {next}}))
	}
	for name, tt := range map[string][2]string{
		"unknown user":    {"bob", "password123"},
		"wrong password":  {"alice", "wrong"},
		"proxy-only user": {"proxied", "*"},
	} {
		w := login("192.0.2.1", tt[0], tt[1], "")
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Invalid username or password") {
			t.Errorf("%s: %d %q", name, w.Code, w.Body.String())
		}
	}

	wantRedirect(t, login("192.0.2.2", "alice", "password123", "/nodes"), http.StatusSeeOther, "/nodes")
	w := login("192.0.2.2", "alice", "password123", "http://evil.example/")
	wantRedirect(t, w, http.StatusSeeOther, "/dashboard")
	if !hasCookie(w, "yaamon_session", "") {
		t.Fatal("no session cookie")
	}

	// Too many failures lock the address out.
	for i := 0; i < loginMaxFailures; i++ {
		login("192.0.2.3", "alice", "wrong", "")
	}
	wantStatus(t, login("192.0.2.3", "alice", "password123", ""), http.StatusTooManyRequests)

	w = call(e.s.handleLogout, httptest.NewRequest("POST", "/logout", nil))
	wantRedirect(t, w, http.StatusSeeOther, "/login")
}

func TestDashboardRouting(t *testing.T) {
	e := newAPIEnv(t)
	stubTemplates(e.s)
	get := func(cookie string, params ...string) *httptest.ResponseRecorder {
		r := e.req("readonly", "GET", "/dashboard", nil, params...)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: lastDashboardCookie, Value: cookie})
		}
		return call(e.s.handleDashboard, r)
	}

	// No nodes: the empty dashboard, no cookie.
	w := get("")
	wantStatus(t, w, http.StatusOK)
	if hasCookie(w, lastDashboardCookie, "") {
		t.Fatal("cookie set with no nodes")
	}

	// One node: straight to it.
	a := e.node("A", "1000")
	wantRedirect(t, get(""), http.StatusFound, "/dashboard/"+itoa(a.ID))

	// Several nodes: the overview, or the last one visited.
	b := e.node("B", "1001")
	w = get("")
	wantStatus(t, w, http.StatusOK)
	if !hasCookie(w, lastDashboardCookie, "overview") {
		t.Fatal("overview not recorded")
	}
	wantRedirect(t, get(itoa(b.ID)), http.StatusFound, "/dashboard/"+itoa(b.ID))
	wantStatus(t, get("999"), http.StatusOK)
	wantStatus(t, get("overview"), http.StatusOK)

	// A node's own page records it.
	w = get("", "nodeID", itoa(b.ID))
	wantStatus(t, w, http.StatusOK)
	if !hasCookie(w, lastDashboardCookie, itoa(b.ID)) {
		t.Fatal("visited node not recorded")
	}

	w = call(e.s.handleDashboardOverview, httptest.NewRequest("GET", "/dashboard/overview", nil))
	wantRedirect(t, w, http.StatusFound, "/dashboard")
	if !hasCookie(w, lastDashboardCookie, "overview") {
		t.Fatal("overview not recorded")
	}
}

func TestSetupGuard(t *testing.T) {
	e := newAPIEnv(t)
	e.s.cfg.Server.BasePath = "/bp"
	h := e.s.setupGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	serve := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for _, p := range []string{"/bp/setup", "/bp/health", "/bp/favicon.ico", "/bp/favicon.png", "/bp/static/app.css"} {
		wantStatus(t, serve(p), http.StatusTeapot)
	}
	wantRedirect(t, serve("/bp/dashboard"), http.StatusFound, "/bp/setup")
	seedUser(t, e.db, "root", "password123", db.PermSuperuser)
	wantStatus(t, serve("/bp/dashboard"), http.StatusTeapot)
}

func TestPages(t *testing.T) {
	e := newAPIEnv(t)
	stubTemplates(e.s)
	n := e.node("Home", "1000")

	for page, h := range map[string]http.HandlerFunc{
		"nodes":  e.s.handleNodesPage,
		"users":  e.s.handleUsersPage,
		"backup": e.s.handleBackupPage,
	} {
		w := call(h, e.req("admin", "GET", "/", nil))
		if !strings.HasPrefix(w.Body.String(), page+":") || !strings.Contains(w.Body.String(), "admin") {
			t.Errorf("%s: %q", page, w.Body.String())
		}
	}

	w := call(e.s.handleFavoritesPage, e.req("readwrite", "GET", "/", nil, "nodeID", itoa(n.ID)))
	if !strings.HasPrefix(w.Body.String(), "favorites:") || !strings.Contains(w.Body.String(), "Home") {
		t.Fatalf("favorites page %q", w.Body.String())
	}

	w = call(e.s.handleGraphPage, e.req("readonly", "GET", "/", nil, "nodeNumber", "2000"))
	if !strings.HasPrefix(w.Body.String(), "graph:") || !strings.Contains(w.Body.String(), "2000 "+itoa(n.ID)) {
		t.Fatalf("graph page %q", w.Body.String())
	}
	wantStatus(t, call(e.s.handleGraphPage, e.req("readonly", "GET", "/", nil)), http.StatusBadRequest)

	// The graph needs a node; an enabled one is preferred.
	other, _ := e.db.CreateNode(context.Background(), db.Node{Name: "On", NodeNumber: "1001", Enabled: true})
	w = call(e.s.handleGraphPage, e.req("readonly", "GET", "/", nil, "nodeNumber", "2000"))
	if !strings.Contains(w.Body.String(), "2000 "+itoa(other.ID)) {
		t.Fatalf("graph page %q, want enabled node %d", w.Body.String(), other.ID)
	}
	_ = e.db.Close()
	wantStatus(t, call(e.s.handleGraphPage, e.req("readonly", "GET", "/", nil, "nodeNumber", "2000")), http.StatusNotFound)
}

func TestNewLoginLimiter(t *testing.T) {
	l := newLoginLimiter()
	l.RecordFailure("192.0.2.1")
	if !l.Allow("192.0.2.1") {
		t.Fatal("one failure blocked the address")
	}
}
