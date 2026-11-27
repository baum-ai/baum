package decisionlog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/repos"
)

// TestLocalSessionScopes extracts the scope of this machine's own sessions
// with the real backend, for reading the prompt's answers (README.md,
// "Session scope checks"). It is skipped unless BAUM_SCOPE_DB names a copy
// of an app database; it writes to that copy.
func TestLocalSessionScopes(t *testing.T) {
	db := os.Getenv("BAUM_SCOPE_DB")
	if db == "" {
		t.Skip("BAUM_SCOPE_DB is not set")
	}
	out := os.Getenv("BAUM_SCOPE_OUT")
	if out == "" {
		t.Fatal("BAUM_SCOPE_OUT must name the directory the answers are written to")
	}
	store, err := Open(db, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	prefs := repos.DefaultPreferences()
	cfg := config.Config{Backend: config.BackendClaude}
	if backend := os.Getenv("BAUM_SCOPE_BACKEND"); backend != "" {
		cfg.Backend = config.Backend(backend)
	}
	if model := os.Getenv("BAUM_SCOPE_MODEL"); model != "" {
		prefs.Decisions.Model = &model
	}
	scopes := &Scopes{Store: store, Registry: datasetRegistry{prefs: prefs}, Config: cfg}
	results, err := os.Create(filepath.Join(out, "scopes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer results.Close()
	for _, name := range strings.Split(os.Getenv("BAUM_SCOPE_SESSIONS"), ",") {
		agent, id, ok := strings.Cut(strings.TrimSpace(name), ":")
		if !ok {
			continue
		}
		report, err := scopes.Extract(ctx, Target{Agent: agent, ID: id})
		scope, readErr := store.SessionScope(ctx, agent, id)
		if readErr != nil {
			t.Fatal(readErr)
		}
		line := map[string]any{"agent": agent, "session_id": id, "report": report, "scope": scope}
		if err != nil {
			line["error"] = err.Error()
		}
		if err := json.NewEncoder(results).Encode(line); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s: %s %s", agent, id, report.Outcome, report.Reason)
	}
}
