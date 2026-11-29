package decisionlog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// TestLocalWindowUnits runs the time-window scoper on a real repository's
// history as of a time, for reading the units it makes (README.md,
// "Time-window scoper checks"). It is skipped unless BAUM_WINDOW_DB names a
// copy of an app database, which it writes the units to; it reads the
// default branch from the clone BAUM_WINDOW_CLONE at BAUM_WINDOW_HEAD without
// fetching, and writes the units with their commits' subjects to
// $BAUM_WINDOW_OUT/units.json. Linear is not read: windows are dates.
func TestLocalWindowUnits(t *testing.T) {
	db := os.Getenv("BAUM_WINDOW_DB")
	if db == "" {
		t.Skip("BAUM_WINDOW_DB is not set")
	}
	repository, dir, head, out := os.Getenv("BAUM_WINDOW_REPO"), os.Getenv("BAUM_WINDOW_CLONE"), os.Getenv("BAUM_WINDOW_HEAD"), os.Getenv("BAUM_WINDOW_OUT")
	at, err := time.Parse(time.RFC3339, os.Getenv("BAUM_WINDOW_NOW"))
	if err != nil || repository == "" || dir == "" || head == "" || out == "" {
		t.Fatal("BAUM_WINDOW_REPO, BAUM_WINDOW_CLONE, BAUM_WINDOW_HEAD, BAUM_WINDOW_NOW (RFC 3339) and BAUM_WINDOW_OUT must be set")
	}
	days, _ := strconv.Atoi(os.Getenv("BAUM_WINDOW_DAYS"))
	ctx := context.Background()
	store, err := Open(db, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	store.now = func() time.Time { return at }
	units, err := reviewgroups.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = units.Close() }()
	clone, err := gitlocal.Open(ctx, dir, gitlocal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clone.Close() }()
	mainline := func(ctx context.Context, _, _ string, since, until time.Time) ([]gitlocal.LogCommit, error) {
		commits, _, err := clone.FirstParentLog(ctx, head, since, until, gitlocal.MaxFirstParentCommits)
		return commits, err
	}
	scoper := &WindowScoper{Store: store, Units: units, Registry: &fakeRegistry{settings: repos.Settings{UnitWindowDays: days}}, Mainline: mainline}
	if err := scoper.Run(ctx, repository); err != nil {
		t.Fatal(err)
	}
	got, err := units.Units(ctx, repository, WindowScoperName)
	if err != nil {
		t.Fatal(err)
	}
	type shown struct {
		reviewgroups.Unit
		Subjects map[string]reviewgroups.CommitFacts `json:"subjects"`
	}
	var report []shown
	for _, u := range got {
		facts, err := store.UnitFacts(ctx, repository, nil, nil, u.Commits())
		if err != nil {
			t.Fatal(err)
		}
		report = append(report, shown{u, facts.Commits})
		t.Logf("%s: %d pull requests, %d commits", u.Title, len(u.PullRequests()), len(u.Commits()))
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "units.json"), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}
