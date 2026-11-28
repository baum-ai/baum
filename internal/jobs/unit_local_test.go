package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// TestLocalUnitReview composes a review unit's review of real pull requests
// with the real backend and GitHub, through the job path the daemon runs, for
// reading the result (internal/reviewgroups README, "Unit review checks"). It
// is skipped unless BAUM_UNIT_CLONE names a clone whose review store holds a
// saved review of every pull request BAUM_UNIT_PRS lists; it fetches into
// that clone. The review is written to $BAUM_UNIT_OUT/unit-review.json.
func TestLocalUnitReview(t *testing.T) {
	path := os.Getenv("BAUM_UNIT_CLONE")
	if path == "" {
		t.Skip("BAUM_UNIT_CLONE is not set")
	}
	out := os.Getenv("BAUM_UNIT_OUT")
	if out == "" {
		t.Fatal("BAUM_UNIT_OUT must name the directory the review is written to")
	}
	ctx := context.Background()
	cfg, err := config.Load(config.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	clone, err := registry.Add(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := reviewgroups.Open(filepath.Join(appdbtest.TempDir(t), "groups.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = groups.Close() }()
	unit := reviewgroups.Unit{Kind: reviewgroups.Kind(os.Getenv("BAUM_UNIT_KIND")), Title: os.Getenv("BAUM_UNIT_TITLE"), Intent: os.Getenv("BAUM_UNIT_INTENT")}
	for _, number := range strings.Split(os.Getenv("BAUM_UNIT_PRS"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(number)); err == nil {
			unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n), Method: "local_test", Confidence: 1, Reason: "named by BAUM_UNIT_PRS"})
		}
	}
	units, err := groups.ReplaceUnits(ctx, clone.Repository, "local_test", []reviewgroups.Unit{unit})
	if err != nil {
		t.Fatal(err)
	}
	local := &Local{Registry: registry, Groups: groups, Config: cfg, Client: github.NewFromConfig(cfg, github.Options{})}
	p, _, err := local.Prepare(ctx, Item{Clone: clone.ID, Group: units[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	cost, err := local.Execute(ctx, p, func(progress Progress) {
		if progress.Phase != "" {
			t.Logf("%s: %d call(s), %d token(s)", progress.Phase, progress.Calls, progress.Tokens)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := groups.Latest(ctx, units[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "unit-review.json"), latest.Document, 0o600); err != nil {
		t.Fatal(err)
	}
	if cost != nil {
		t.Logf("cost $%.2f, model %s, prompt %s", *cost, latest.Metadata.Model, latest.Metadata.PromptVersion)
	}
}
