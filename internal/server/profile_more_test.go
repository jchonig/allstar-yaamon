package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"allstar-yaamon/internal/auth"
	"allstar-yaamon/internal/config"
	"allstar-yaamon/internal/db"
)

const tinyPNG = "\x89PNG\r\n\x1a\nrest"

func TestProfileWithoutSession(t *testing.T) {
	e := newAPIEnv(t)
	for name, h := range map[string]http.HandlerFunc{
		"get":           e.s.handleAPIGetProfile,
		"update":        e.s.handleAPIUpdateProfile,
		"upload avatar": e.s.handleAPIUploadAvatar,
		"delete avatar": e.s.handleAPIDeleteAvatar,
	} {
		if w := call(h, httptest.NewRequest("POST", "/", strings.NewReader("{}"))); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, w.Code)
		}
	}
}

// The session belongs to user 1, which doesn't exist.
func TestProfileMissingUser(t *testing.T) {
	e := newAPIEnv(t)
	wantStatus(t, call(e.s.handleAPIGetProfile, e.req("readonly", "GET", "/", nil)), http.StatusNotFound)
	wantStatus(t, call(e.s.handleAPIUpdateProfile, e.req("readonly", "PUT", "/", map[string]any{})), http.StatusNotFound)
	wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/", tinyPNG)), http.StatusInternalServerError)
	wantStatus(t, call(e.s.handleAPIDeleteAvatar, e.req("readonly", "DELETE", "/", nil)), http.StatusInternalServerError)
}

func TestProfileUpdateRules(t *testing.T) {
	e := newAPIEnv(t)
	seedUser(t, e.db, "alice", "password123", db.PermReadOnly)
	for name, tt := range map[string]struct {
		body any
		want int
	}{
		"bad json":          {"{", http.StatusBadRequest},
		"no current":        {map[string]any{"new_password": "password456"}, http.StatusBadRequest},
		"short new":         {map[string]any{"new_password": "short", "current_password": "password123"}, http.StatusBadRequest},
		"bad lookup source": {map[string]any{"lookup_source": "fcc"}, http.StatusBadRequest},
	} {
		if w := call(e.s.handleAPIUpdateProfile, e.req("readonly", "PUT", "/", tt.body)); w.Code != tt.want {
			t.Errorf("%s: status %d, want %d", name, w.Code, tt.want)
		}
	}

	// Clearing the avatar removes an uploaded one too.
	wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/", tinyPNG)), http.StatusOK)
	wantStatus(t, call(e.s.handleAPIUpdateProfile, e.req("readonly", "PUT", "/",
		map[string]any{"full_name": "Alice", "clear_avatar": true})), http.StatusOK)
	u, _ := e.db.GetUserByID(context.Background(), 1)
	if u.AvatarURL != "" || u.FullName != "Alice" {
		t.Fatalf("user %+v", u)
	}
	if raw, _ := e.db.GetConfig(context.Background(), avatarConfigKey(1)); raw != "" {
		t.Fatal("uploaded avatar kept")
	}

	// Proxy-auth accounts can't set a local password.
	if _, err := e.db.CreateUser(context.Background(), "proxied", "*", db.PermReadOnly); err != nil {
		t.Fatal(err)
	}
	r := authedReq(t, e.mgr, 2, "proxied", "readonly", "", "", "PUT", "/",
		strings.NewReader(`{"new_password":"password456","current_password":"x"}`))
	wantStatus(t, call(e.s.handleAPIUpdateProfile, r), http.StatusForbidden)
}

func TestProfileAvatarUploads(t *testing.T) {
	e := newAPIEnv(t)
	seedUser(t, e.db, "alice", "password123", db.PermReadOnly)
	e.s.cfg.Server.BasePath = "/bp"

	wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/", "ab")), http.StatusBadRequest)
	wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/",
		"\x89PNG"+strings.Repeat("x", avatarMaxBytes))), http.StatusBadRequest)
	for _, img := range []string{"GIF89a....", "RIFF\x00\x00\x00\x00WEBPxxxx"} {
		wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/", img)), http.StatusOK)
	}

	// The profile points at the uploaded image, under the base path.
	w := call(e.s.handleAPIGetProfile, e.req("readonly", "GET", "/", nil))
	var p map[string]any
	decode(t, w, &p)
	if p["avatar_url"] != "/bp/api/users/1/avatar" || p["lookup_source"] != "auto" {
		t.Fatalf("profile %v", p)
	}

	// A proxy-auth session gets no cookie: it has none to refresh.
	r := e.req("readonly", "POST", "/", tinyPNG)
	sess := *auth.FromContext(r.Context())
	sess.AuthMethod = "OAuth2"
	r = r.WithContext(auth.WithSession(r.Context(), &sess))
	w = call(e.s.handleAPIUploadAvatar, r)
	wantStatus(t, w, http.StatusOK)
	if hasCookie(w, "yaamon_session", "") {
		t.Fatal("proxy session got a cookie on upload")
	}
	r = e.req("readonly", "DELETE", "/", nil)
	r = r.WithContext(auth.WithSession(r.Context(), &sess))
	w = call(e.s.handleAPIDeleteAvatar, r)
	wantStatus(t, w, http.StatusOK)
	if hasCookie(w, "yaamon_session", "") {
		t.Fatal("proxy session got a cookie on delete")
	}

	wantStatus(t, call(e.s.handleAPIGetAvatar, e.req("readonly", "GET", "/", nil, "id", "x")), http.StatusBadRequest)

	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIUploadAvatar, e.req("readonly", "POST", "/", tinyPNG)), http.StatusInternalServerError)
	wantStatus(t, call(e.s.handleAPIDeleteAvatar, e.req("readonly", "DELETE", "/", nil)), http.StatusInternalServerError)
}

func TestOAuthSession(t *testing.T) {
	e := newAPIEnv(t)
	cfg := config.ProxyAuthConfig{
		UsernameHeader: "X-User", GroupsHeader: "X-Groups",
		GroupRoles: map[string]string{"hams": "readwrite", "ops": "admin"},
	}
	req := func(user, groups string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-User", user)
		r.Header.Set("X-Groups", groups)
		return r
	}

	if s, deny := oauthSession(req("", ""), cfg, e.db); s != nil || deny {
		t.Fatal("no header should fall through")
	}
	if s, deny := oauthSession(req("carol", "other"), cfg, e.db); s != nil || !deny {
		t.Fatal("no matching group should deny")
	}
	if s, deny := oauthSession(req("carol", "hams"), config.ProxyAuthConfig{UsernameHeader: "X-User", GroupsHeader: "X-Groups"}, e.db); s != nil || !deny {
		t.Fatal("no group_roles should deny")
	}
	// Unknown user without create_users is denied.
	if s, deny := oauthSession(req("carol", "hams"), cfg, e.db); s != nil || !deny {
		t.Fatal("unknown user without create_users should be denied")
	}

	cfg.CreateUsers = true
	s, deny := oauthSession(req("carol", "hams"), cfg, e.db)
	if deny || s == nil || s.Permission != "readwrite" || s.AuthMethod != "OAuth2" {
		t.Fatalf("created session %+v, deny %v", s, deny)
	}
	u, err := e.db.GetUser(context.Background(), "carol")
	if err != nil || u.Password != "*" || u.Permission != "readwrite" {
		t.Fatalf("created user %+v, %v", u, err)
	}

	// The role follows the groups; the stored role only with update_db_role.
	s, _ = oauthSession(req("carol", "hams,ops"), cfg, e.db)
	if u, _ := e.db.GetUser(context.Background(), "carol"); s.Permission != "admin" || u.Permission != "readwrite" {
		t.Fatalf("session %s, stored %s", s.Permission, u.Permission)
	}
	cfg.UpdateDBRole = true
	oauthSession(req("carol", "ops"), cfg, e.db)
	if u, _ := e.db.GetUser(context.Background(), "carol"); u.Permission != "admin" {
		t.Fatalf("stored role %s, want admin", u.Permission)
	}

	_ = e.db.Close()
	if s, deny := oauthSession(req("dave", "hams"), cfg, e.db); s != nil || !deny {
		t.Fatal("database error should deny")
	}
}
