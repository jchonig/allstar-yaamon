package server

import (
	"context"
	"net/http"
	"testing"

	"allstar-yaamon/internal/auth"
	"allstar-yaamon/internal/db"
)

func TestUsersCRUD(t *testing.T) {
	e := newAPIEnv(t)

	w := call(e.s.handleAPICreateUser, e.req("admin", "POST", "/",
		map[string]any{"username": "alice", "password": "password123", "permission": "readwrite"}))
	wantStatus(t, w, http.StatusCreated)
	var alice userJSON
	decode(t, w, &alice)
	if alice.Username != "alice" || alice.Permission != "readwrite" {
		t.Fatalf("created %+v", alice)
	}
	id := itoa(alice.ID)

	// Update permission, password and Tailscale logins (deduplicated).
	logins := " a@x.ts.net, b@x.ts.net ,a@x.ts.net,,"
	w = call(e.s.handleAPIUpdateUser, e.req("admin", "PUT", "/", map[string]any{
		"permission": "readonly", "password": "newpassword1", "tailscale_usernames": logins,
	}, "id", id))
	wantStatus(t, w, http.StatusOK)
	var updated userJSON
	decode(t, w, &updated)
	if updated.Permission != "readonly" || updated.TailscaleUsernames != "a@x.ts.net,b@x.ts.net" {
		t.Fatalf("updated %+v", updated)
	}
	u, _ := e.db.GetUserByID(context.Background(), alice.ID)
	if auth.CheckPassword(u.Password, "newpassword1") != nil {
		t.Fatal("password not changed")
	}

	w = call(e.s.handleAPIListUsers, e.req("admin", "GET", "/", nil))
	wantStatus(t, w, http.StatusOK)
	var list []userJSON
	decode(t, w, &list)
	if len(list) != 1 || list[0].TailscaleUsernames != "a@x.ts.net,b@x.ts.net" {
		t.Fatalf("list %+v", list)
	}

	w = call(e.s.handleAPIDeleteUser, e.req("superuser", "DELETE", "/", nil, "id", id))
	wantStatus(t, w, http.StatusNoContent)
	if _, err := e.db.GetUserByID(context.Background(), alice.ID); err == nil {
		t.Fatal("user still exists after delete")
	}
}

func TestUsersSuperuserRules(t *testing.T) {
	e := newAPIEnv(t)
	root := seedUser(t, e.db, "root", "password123", db.PermSuperuser)
	rid := itoa(root.ID)

	// Admins can't create, change or promote to superuser.
	w := call(e.s.handleAPICreateUser, e.req("admin", "POST", "/",
		map[string]any{"username": "boss", "password": "password123", "permission": "superuser"}))
	wantStatus(t, w, http.StatusForbidden)
	w = call(e.s.handleAPIUpdateUser, e.req("admin", "PUT", "/", map[string]any{"password": "password456"}, "id", rid))
	wantStatus(t, w, http.StatusForbidden)
	bob := seedUser(t, e.db, "bob", "password123", db.PermReadOnly)
	w = call(e.s.handleAPIUpdateUser, e.req("admin", "PUT", "/", map[string]any{"permission": "superuser"}, "id", itoa(bob.ID)))
	wantStatus(t, w, http.StatusForbidden)

	// A superuser can.
	w = call(e.s.handleAPICreateUser, e.req("superuser", "POST", "/",
		map[string]any{"username": "boss", "password": "password123", "permission": "superuser"}))
	wantStatus(t, w, http.StatusCreated)

	// The last superuser can't be deleted.
	w = call(e.s.handleAPIDeleteUser, e.req("superuser", "DELETE", "/", nil, "id", rid))
	wantStatus(t, w, http.StatusNoContent) // boss is still a superuser
	boss, _ := e.db.GetUser(context.Background(), "boss")
	w = call(e.s.handleAPIDeleteUser, e.req("superuser", "DELETE", "/", nil, "id", itoa(boss.ID)))
	wantStatus(t, w, http.StatusConflict)
}

func TestUsersBadRequests(t *testing.T) {
	e := newAPIEnv(t)
	bob := seedUser(t, e.db, "bob", "password123", db.PermReadOnly)
	bid := itoa(bob.ID)
	tests := []struct {
		name string
		h    http.HandlerFunc
		body any
		p    []string
		want int
	}{
		{"create bad json", e.s.handleAPICreateUser, "{", nil, http.StatusBadRequest},
		{"create no username", e.s.handleAPICreateUser, map[string]any{"password": "password123", "permission": "readonly"}, nil, http.StatusBadRequest},
		{"create bad permission", e.s.handleAPICreateUser, map[string]any{"username": "x", "password": "password123", "permission": "god"}, nil, http.StatusBadRequest},
		{"create short password", e.s.handleAPICreateUser, map[string]any{"username": "x", "password": "short", "permission": "readonly"}, nil, http.StatusBadRequest},
		{"create duplicate", e.s.handleAPICreateUser, map[string]any{"username": "bob", "password": "password123", "permission": "readonly"}, nil, http.StatusInternalServerError},
		{"update bad id", e.s.handleAPIUpdateUser, map[string]any{}, []string{"id", "x"}, http.StatusBadRequest},
		{"update missing", e.s.handleAPIUpdateUser, map[string]any{}, []string{"id", "999"}, http.StatusNotFound},
		{"update bad json", e.s.handleAPIUpdateUser, "{", []string{"id", bid}, http.StatusBadRequest},
		{"update bad permission", e.s.handleAPIUpdateUser, map[string]any{"permission": "god"}, []string{"id", bid}, http.StatusBadRequest},
		{"update short password", e.s.handleAPIUpdateUser, map[string]any{"password": "short"}, []string{"id", bid}, http.StatusBadRequest},
		{"delete bad id", e.s.handleAPIDeleteUser, nil, []string{"id", "x"}, http.StatusBadRequest},
		{"delete missing", e.s.handleAPIDeleteUser, nil, []string{"id", "999"}, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantStatus(t, call(tt.h, e.req("admin", "POST", "/", tt.body, tt.p...)), tt.want)
		})
	}
}

func TestUsersTailscaleLoginConflict(t *testing.T) {
	e := newAPIEnv(t)
	a := seedUser(t, e.db, "a", "password123", db.PermReadOnly)
	b := seedUser(t, e.db, "b", "password123", db.PermReadOnly)
	if err := e.db.SetTailscaleLogins(context.Background(), a.ID, []string{"same@x.ts.net"}); err != nil {
		t.Fatal(err)
	}
	w := call(e.s.handleAPIUpdateUser, e.req("admin", "PUT", "/",
		map[string]any{"tailscale_usernames": "same@x.ts.net"}, "id", itoa(b.ID)))
	wantStatus(t, w, http.StatusBadRequest)
}

func TestUsersListDatabaseError(t *testing.T) {
	e := newAPIEnv(t)
	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIListUsers, e.req("admin", "GET", "/", nil)), http.StatusInternalServerError)
}
