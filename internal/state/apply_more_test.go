package state

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangeReportString(t *testing.T) {
	if s := (ChangeReport{}).String(); s != "No changes" {
		t.Fatalf("empty report %q", s)
	}
	r := ChangeReport{UsersCreated: 1, NodesUpdated: 2, FavsDeleted: 3}
	want := "Applied 6 changes (users: +1 ~0 -0; nodes: +0 ~2 -0; favorites: +0 ~0 -3)"
	if r.Total() != 6 || r.String() != want {
		t.Fatalf("report %q, want %q", r.String(), want)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil || !strings.Contains(err.Error(), "reading") {
		t.Fatalf("missing file: %v", err)
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("users: {"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "parsing") {
		t.Fatalf("bad YAML: %v", err)
	}
	unset := filepath.Join(dir, "unset.yaml")
	if err := os.WriteFile(unset, []byte("nodes:\n  - node_number: \"1000\"\n    ami_pass: $YAAMON_TEST_UNSET_VAR\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(unset); err == nil || !strings.Contains(err.Error(), "nodes[0].ami_pass") {
		t.Fatalf("unset env in a node: %v", err)
	}
}

func TestApplyNodeUpdatesAndPurge(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	node := func(name string, favs ...FavoriteSpec) NodeSpec {
		return NodeSpec{Name: name, NodeNumber: "1000", AMIUser: "admin", AMIPass: "p", Favorites: favs}
	}
	sf := &StateFile{Nodes: []NodeSpec{
		node("Home", FavoriteSpec{NodeNumber: "2000", Callsign: "W1AW"}),
		{Name: "Extra", NodeNumber: "1001"},
	}}
	if _, err := Apply(ctx, database, sf, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	n, err := database.GetNodeByNumber(ctx, "1000")
	if err != nil || n.AMIHost != "localhost" || n.AMIPort != 5038 {
		t.Fatalf("defaults not applied: %+v, %v", n, err)
	}

	// Change the node and its favorite, add one, and purge the other node.
	sf = &StateFile{
		Purge: PurgePolicy{Nodes: true},
		Nodes: []NodeSpec{node("Renamed",
			FavoriteSpec{NodeNumber: "2000", Callsign: "K1NEW", GroupName: "club"},
			FavoriteSpec{NodeNumber: "3000"},
		)},
	}
	dry, err := Apply(ctx, database, sf, ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	real, err := Apply(ctx, database, sf, ApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := ChangeReport{NodesUpdated: 1, NodesDeleted: 1, FavsUpdated: 1, FavsCreated: 1}
	if dry != want || real != want {
		t.Fatalf("dry-run %+v, real %+v, want %+v", dry, real, want)
	}
	if _, err := database.GetNodeByNumber(ctx, "1001"); err == nil {
		t.Fatal("purged node still exists")
	}
	f, err := database.GetFavoriteByNodeNumber(ctx, n.ID, "2000")
	if err != nil || f.Callsign != "K1NEW" || f.GroupName != "club" {
		t.Fatalf("favorite %+v, %v", f, err)
	}

	// Applying again changes nothing.
	if r, err := Apply(ctx, database, sf, ApplyOptions{}); err != nil || r.Total() != 0 {
		t.Fatalf("second apply %+v, %v", r, err)
	}

	// A dry-run purge of favorites counts without deleting.
	sf.Purge.Favorites = true
	sf.Nodes[0].Favorites = sf.Nodes[0].Favorites[:1]
	if r, err := Apply(ctx, database, sf, ApplyOptions{DryRun: true}); err != nil || r.FavsDeleted != 1 {
		t.Fatalf("dry-run purge %+v, %v", r, err)
	}
	if favs, _ := database.ListFavoritesByNode(ctx, n.ID); len(favs) != 2 {
		t.Fatalf("%d favorites after a dry run, want 2", len(favs))
	}
}

func TestApplyInvalidSpecs(t *testing.T) {
	ctx := context.Background()
	for name, sf := range map[string]*StateFile{
		"user without name":       {Users: []UserSpec{{Permission: "readonly"}}},
		"bad permission":          {Users: []UserSpec{{Username: "a", Permission: "god"}}},
		"short password":          {Users: []UserSpec{{Username: "a", Permission: "readonly", Password: "x"}}},
		"node without number":     {Nodes: []NodeSpec{{Name: "x"}}},
		"favorite without number": {Nodes: []NodeSpec{{NodeNumber: "1000", Favorites: []FavoriteSpec{{}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Apply(ctx, newTestDB(t), sf, ApplyOptions{}); err == nil {
				t.Fatal("Apply succeeded")
			}
		})
	}
	// Dry runs check new nodes' favorites too.
	sf := &StateFile{Nodes: []NodeSpec{{NodeNumber: "1000", Favorites: []FavoriteSpec{{}}}}}
	if _, err := Apply(ctx, newTestDB(t), sf, ApplyOptions{DryRun: true}); err == nil {
		t.Fatal("dry run accepted a favorite without a number")
	}
}

func TestApplyDatabaseErrors(t *testing.T) {
	ctx := context.Background()
	for name, sf := range map[string]*StateFile{
		"users":       {Users: []UserSpec{{Username: "a", Permission: "readonly", Password: "password123"}}},
		"nodes":       {Nodes: []NodeSpec{{NodeNumber: "1000"}}},
		"purge nodes": {Purge: PurgePolicy{Nodes: true}},
		"purge users": {Purge: PurgePolicy{Users: true}},
	} {
		t.Run(name, func(t *testing.T) {
			database := newTestDB(t)
			_ = database.Close()
			if _, err := Apply(ctx, database, sf, ApplyOptions{}); err == nil {
				t.Fatal("Apply succeeded on a closed database")
			}
		})
	}
}
