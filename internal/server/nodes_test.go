package server

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"

	"allstar-yaamon/internal/db"
)

func TestNodesCRUD(t *testing.T) {
	e := newAPIEnv(t)

	// Create applies AMI defaults. The node is disabled, so no AMI client
	// starts.
	w := call(e.s.handleAPICreateNode, e.req("admin", "POST", "/",
		map[string]any{"name": "Home", "node_number": "1000", "ami_pass": "pw", "description": "Hub"}))
	wantStatus(t, w, http.StatusCreated)
	var created nodeJSON
	decode(t, w, &created)
	if created.AMIHost != "localhost" || created.AMIPort != 5038 || created.AMIUser != "admin" ||
		created.Description != "Hub" || created.Connected {
		t.Fatalf("created %+v", created)
	}
	id := itoa(created.ID)

	w = call(e.s.handleAPIListNodes, e.req("readonly", "GET", "/", nil))
	wantStatus(t, w, http.StatusOK)
	var list []nodeJSON
	decode(t, w, &list)
	if len(list) != 1 || list[0].NodeNumber != "1000" {
		t.Fatalf("list %+v", list)
	}

	// The AMI password is never in node JSON, only from the secret endpoint.
	if strings.Contains(w.Body.String(), "pw") {
		t.Fatalf("list exposes the AMI password: %s", w.Body.String())
	}
	w = call(e.s.handleAPINodeSecret, e.req("admin", "GET", "/", nil, "id", id))
	wantStatus(t, w, http.StatusOK)
	var secret map[string]string
	decode(t, w, &secret)
	if secret["secret"] != "pw" {
		t.Fatalf("secret %v", secret)
	}

	// Update keeps omitted fields, including the password.
	w = call(e.s.handleAPIUpdateNode, e.req("admin", "PUT", "/",
		map[string]any{"name": "Renamed"}, "id", id))
	wantStatus(t, w, http.StatusOK)
	n, err := e.db.GetNodeByID(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Name != "Renamed" || n.NodeNumber != "1000" || n.AMIHost != "localhost" ||
		n.AMIPort != 5038 || n.AMIUser != "admin" || n.AMIPass != "pw" {
		t.Fatalf("after update %+v", n)
	}

	// A new node number must be valid.
	w = call(e.s.handleAPIUpdateNode, e.req("admin", "PUT", "/",
		map[string]any{"node_number": "12"}, "id", id))
	wantStatus(t, w, http.StatusBadRequest)

	w = call(e.s.handleAPIDeleteNode, e.req("admin", "DELETE", "/", nil, "id", id))
	wantStatus(t, w, http.StatusNoContent)
	if _, err := e.db.GetNodeByID(context.Background(), created.ID); err == nil {
		t.Fatal("node still exists after delete")
	}
}

func TestNodesBadRequests(t *testing.T) {
	e := newAPIEnv(t)
	tests := []struct {
		name string
		h    http.HandlerFunc
		body any
		p    []string
		want int
	}{
		{"create bad json", e.s.handleAPICreateNode, "{", nil, http.StatusBadRequest},
		{"create missing name", e.s.handleAPICreateNode, map[string]any{"node_number": "1000"}, nil, http.StatusBadRequest},
		{"create bad number", e.s.handleAPICreateNode, map[string]any{"name": "x", "node_number": "12ab"}, nil, http.StatusBadRequest},
		{"update bad id", e.s.handleAPIUpdateNode, map[string]any{}, []string{"id", "x"}, http.StatusBadRequest},
		{"update missing", e.s.handleAPIUpdateNode, map[string]any{}, []string{"id", "99"}, http.StatusNotFound},
		{"secret bad id", e.s.handleAPINodeSecret, nil, []string{"id", "x"}, http.StatusBadRequest},
		{"secret missing", e.s.handleAPINodeSecret, nil, []string{"id", "99"}, http.StatusNotFound},
		{"delete bad id", e.s.handleAPIDeleteNode, nil, []string{"id", "x"}, http.StatusBadRequest},
		{"test bad id", e.s.handleAPITestNode, nil, []string{"id", "x"}, http.StatusBadRequest},
		{"test missing", e.s.handleAPITestNode, nil, []string{"id", "99"}, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantStatus(t, call(tt.h, e.req("admin", "POST", "/", tt.body, tt.p...)), tt.want)
		})
	}

	n := e.node("Home", "1000")
	w := call(e.s.handleAPIUpdateNode, e.req("admin", "PUT", "/", "{", "id", itoa(n.ID)))
	wantStatus(t, w, http.StatusBadRequest)
}

func TestNodesDatabaseErrors(t *testing.T) {
	e := newAPIEnv(t)
	_ = e.db.Close()
	wantStatus(t, call(e.s.handleAPIListNodes, e.req("readonly", "GET", "/", nil)), http.StatusInternalServerError)
	wantStatus(t, call(e.s.handleAPICreateNode, e.req("admin", "POST", "/",
		map[string]any{"name": "x", "node_number": "1000"})), http.StatusInternalServerError)
	wantStatus(t, call(e.s.handleAPIDeleteNode, e.req("admin", "DELETE", "/", nil, "id", "1")), http.StatusInternalServerError)
}

func TestTestNode(t *testing.T) {
	e := newAPIEnv(t)

	// An AMI endpoint that accepts any login.
	port := newFakeAMI(t, nil).port

	up, err := e.db.CreateNode(context.Background(), nodeWithPort("Up", "1000", port))
	if err != nil {
		t.Fatal(err)
	}
	w := call(e.s.handleAPITestNode, e.req("admin", "POST", "/", nil, "id", itoa(up.ID)))
	wantStatus(t, w, http.StatusOK)
	var res map[string]any
	decode(t, w, &res)
	if res["ok"] != true {
		t.Fatalf("result %v, want ok", res)
	}

	// Nothing listening.
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	freePort := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	down, err := e.db.CreateNode(context.Background(), nodeWithPort("Down", "1001", freePort))
	if err != nil {
		t.Fatal(err)
	}
	w = call(e.s.handleAPITestNode, e.req("admin", "POST", "/", nil, "id", itoa(down.ID)))
	res = nil
	decode(t, w, &res)
	if res["ok"] != false || res["error"] == "" {
		t.Fatalf("result %v, want an error", res)
	}
}

// An update keeps enabled, description and location when they are left
// out, and clears them when sent empty.
func TestUpdateNodeOmittedFields(t *testing.T) {
	e := newAPIEnv(t)
	w := call(e.s.handleAPICreateNode, e.req("admin", "POST", "/", map[string]any{
		"name": "Home", "node_number": "1000", "enabled": true,
		"description": "Hub", "location": "Boston",
	}))
	wantStatus(t, w, http.StatusCreated)
	var created nodeJSON
	decode(t, w, &created)
	id := itoa(created.ID)

	get := func() *db.Node {
		t.Helper()
		n, err := e.db.GetNodeByID(context.Background(), created.ID)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	wantStatus(t, call(e.s.handleAPIUpdateNode, e.req("admin", "PUT", "/",
		map[string]any{"name": "Renamed"}, "id", id)), http.StatusOK)
	if n := get(); !n.Enabled || n.Description != "Hub" || n.Location != "Boston" {
		t.Fatalf("omitted fields changed: %+v", n)
	}

	wantStatus(t, call(e.s.handleAPIUpdateNode, e.req("admin", "PUT", "/",
		map[string]any{"enabled": false, "description": "", "location": ""}, "id", id)), http.StatusOK)
	if n := get(); n.Enabled || n.Description != "" || n.Location != "" {
		t.Fatalf("fields not cleared: %+v", n)
	}
}
