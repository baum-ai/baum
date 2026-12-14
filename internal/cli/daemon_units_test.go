package cli

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/uiserver"
)

// Turning Extract session goals on through PUT /api/settings/decisions runs
// the session scoper again, which rebuilds a unit no other change would.
func TestTurningSessionGoalsOnRescopesSessionUnits(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(appdbtest.TempDir(t), "app.sqlite")
	registry, err := repos.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	if _, err := registry.Pick(ctx, "owner/repo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.UpdatePreferences(ctx, func(p repos.Preferences) repos.Preferences {
		p.Decisions.Scope = new(false)
		return p
	}); err != nil {
		t.Fatal(err)
	}
	store, err := decisionlog.Open(path, decisionlog.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	units, err := reviewgroups.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = units.Close() })
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO session_scope(agent, session_id, repository, kind, title, intent, extracted_at) VALUES ('claude-code','s1','owner/repo','feature','Cache sessions','Keep sessions in SQLite.',?)`, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// A unit of the session from before, which the scoper would rename.
	if _, err := units.ReplaceUnits(ctx, "owner/repo", decisionlog.SessionScoperName, []reviewgroups.Unit{{Title: "Old title",
		Members: []reviewgroups.Member{{Ref: reviewgroups.SessionRef("s1"), Method: decisionlog.MethodRootSession, Confidence: 1}}}}); err != nil {
		t.Fatal(err)
	}
	scopers := &decisionlog.UnitScopers{Registry: registry, Store: store, Units: units,
		Session: &decisionlog.SessionScoper{Scopes: &decisionlog.Scopes{Store: store, Registry: registry, Config: config.Default()}, Units: units}}
	title := func() string {
		got, _ := units.Units(ctx, "owner/repo", decisionlog.SessionScoperName)
		if len(got) != 1 {
			return ""
		}
		return got[0].Title
	}
	// A change while goals are off records them as off and leaves the unit.
	refreshUnits(ctx, registry, scopers, true)
	if got := title(); got != "Old title" {
		t.Fatalf("goals off: %q", got)
	}
	published := 0
	handler := uiserver.LocalAPI{Registry: registry, Config: config.Default(),
		DecisionsChanged:        func() { published++ },
		DecisionSettingsChanged: decisionSettingsChanged(ctx, registry, func() *decisionlog.UnitScopers { return scopers })}.Handler()
	defer handler.Close()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("PUT", "http://local/api/settings/decisions", strings.NewReader(`{"enabled":true,"scope":true,"backend":"","model":""}`)))
	if w.Code != 200 || published != 1 {
		t.Fatalf("PUT %d %s, published %d", w.Code, w.Body, published)
	}
	deadline := time.Now().Add(10 * time.Second)
	for title() != "Cache sessions" {
		if time.Now().After(deadline) {
			t.Fatalf("goals on did not rescope: %q", title())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Only turning session goals on or off refreshes the units: another save of
// the decision settings, such as the effort, runs no scoper.
func TestOnlySessionGoalsChangingRefreshesUnits(t *testing.T) {
	ctx := context.Background()
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "app.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	changed := sessionGoalsChanged(ctx, registry)
	update := func(edit func(*repos.DecisionPreferences)) bool {
		t.Helper()
		if _, err := registry.UpdatePreferences(ctx, func(p repos.Preferences) repos.Preferences {
			edit(&p.Decisions)
			return p
		}); err != nil {
			t.Fatal(err)
		}
		return changed()
	}
	steps := []struct {
		name string
		edit func(*repos.DecisionPreferences)
		want bool
	}{
		{"effort", func(d *repos.DecisionPreferences) { d.Effort = new("high") }, false},
		{"model", func(d *repos.DecisionPreferences) { d.Model = new("other") }, false},
		{"goals off", func(d *repos.DecisionPreferences) { d.Scope = new(false) }, true},
		{"effort while off", func(d *repos.DecisionPreferences) { d.Effort = nil }, false},
		{"goals on", func(d *repos.DecisionPreferences) { d.Scope = nil }, true},
		{"capture off", func(d *repos.DecisionPreferences) { d.Enabled = new(false) }, true},
		{"goals off while capture off", func(d *repos.DecisionPreferences) { d.Scope = new(false) }, false},
	}
	for _, step := range steps {
		if got := update(step.edit); got != step.want {
			t.Errorf("%s: changed %v, want %v", step.name, got, step.want)
		}
	}
}
