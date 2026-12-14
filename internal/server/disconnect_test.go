package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"allstar-yaamon/internal/db"
)

// A malformed body must be rejected, not treated as "disconnect all".
func TestHandleDisconnect_MalformedBodyRejected(t *testing.T) {
	s, database, _ := newProfileTestServer(t)
	n, err := database.CreateNode(t.Context(), db.Node{Name: "n", NodeNumber: "1000", AMIUser: "u", AMIPass: "p"})
	if err != nil {
		t.Fatalf("CreateNode: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/nodes/"+itoa(n.ID)+"/disconnect",
		strings.NewReader(`{"target": 12345`))
	req = withChiParam(req, "id", itoa(n.ID))
	w := httptest.NewRecorder()
	s.handleDisconnect(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}
