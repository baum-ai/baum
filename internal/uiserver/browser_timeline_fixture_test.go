package uiserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/jobs"
	"github.com/baum-ai/baum/internal/repos"
)

// browserTimeline seeds a decision store for acme/demo, as capture and the
// feature log would leave it, and serves the Timeline over it: three
// sessions' decisions and four features, one shipped, one in progress with
// a session on its own, one abandoned and one whose text is not written
// yet. acme/other has decisions on, one session's decision and no feature
// history.
func browserTimeline(t *testing.T, home string, registry *repos.Registry) *decisionlog.Timeline {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(home, "decisions", "decisions.sqlite")
	store, err := decisionlog.Open(path, decisionlog.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	const repo = "acme/demo"
	// A separate source repository keeps the review fixture's HEAD unchanged.
	sourceRepo := assembletest.NewRepo(t, assembletest.Options{})
	assembletest.Git(t, sourceRepo.Dir, "remote", "add", "origin", "https://github.com/acme/demo")
	for name, text := range map[string]string{"internal/decisionlog/timeline.go": "package decisionlog\n// Serve captured decisions from the private local store.\n", "app/src/timeline.tsx": "// Draw the local Timeline with existing review viewer components.\n", "internal/decisionlog/featurestore.go": "package decisionlog\n// Search captured decisions with SQLite FTS5.\n"} {
		path := filepath.Join(sourceRepo.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	assembletest.Git(t, sourceRepo.Dir, "add", ".")
	assembletest.Git(t, sourceRepo.Dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "commit", "-qm", "Local Timeline source context")
	head := strings.TrimSpace(assembletest.Git(t, sourceRepo.Dir, "rev-parse", "HEAD"))
	day := func(days int, hour int) time.Time {
		now := time.Now()
		return time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, time.Local).AddDate(0, 0, -days)
	}
	sessions := []struct {
		id, branch string
		at         time.Time
		decisions  []decisions.Decision
	}{
		{"timeline-1", "feature", day(1, 10), []decisions.Decision{
			{ID: "dec-local", Summary: "Serve the Timeline from the daemon's own decision store", Category: decisions.CategoryArchitecture,
				Who: decisions.WhoHuman, Turns: []int{1}, RejectedAlternative: "Sync the hosted log down",
				Rationale: "Captured decisions stay on this computer, so the app reads them where they are.", Files: []string{"internal/decisionlog/timeline.go"}},
			{ID: "dec-viewer", Summary: "Draw it with the review viewer's decision log components", Category: decisions.CategoryInterface,
				Who: decisions.WhoApproved, Turns: []int{2}, Rationale: "The review page already draws decisions; one look across both.",
				Files: []string{"app/src/timeline.tsx"}},
		}},
		{"timeline-2", "search", day(3, 15), []decisions.Decision{
			{ID: "dec-fts", Summary: "Match keywords with SQLite FTS5", Category: decisions.CategoryImplementation, Who: decisions.WhoAgent,
				Turns: []int{1}, Rationale: "FTS5 ships with SQLite, so search needs no other service.", Files: []string{"internal/decisionlog/featurestore.go"}},
			// Superseded: attribution leaves it out, so it is never key.
			{ID: "dec-fts-like", Summary: "Match keywords with LIKE", Category: decisions.CategoryImplementation, Who: decisions.WhoAgent,
				Turns: []int{1}, Superseded: true, Files: []string{"internal/decisionlog/featurestore.go"}},
			{ID: "dec-fts-prefix", Summary: "Read each word as a prefix", Category: decisions.CategoryBehavior, Who: decisions.WhoAgent,
				Turns: []int{2}, Files: []string{"internal/decisionlog/featurestore.go"}},
		}},
		{"timeline-3", "hosted", day(9, 11), []decisions.Decision{
			{ID: "dec-hosted", Summary: "Try a hosted-only Timeline first", Category: decisions.CategoryScope, Who: decisions.WhoHuman,
				Turns: []int{1}, Files: []string{}},
		}},
	}
	// timeline-1's transcript is on this computer: its first prompt names
	// an address the Timeline masks, and its third is only a wrapper. The
	// others' are gone.
	transcriptPath := filepath.Join(home, ".claude", "projects", "-fixture-demo", "timeline-1.jsonl")
	writeFixtureTranscript(transcriptPath, "timeline-1", day(1, 10), []string{
		"Serve the Timeline from the daemon's own store; ask ada.lovelace@example.com if the hosted log should sync down.",
		"Draw it with the review viewer's decision log components.",
		"<local-command-stdout>Set model to opus</local-command-stdout>",
	})
	for _, s := range sessions {
		times := map[int]time.Time{}
		for i := range 3 {
			times[i+1] = s.at.Add(time.Duration(i) * 20 * time.Minute)
		}
		path := ""
		if s.id == "timeline-1" {
			path = transcriptPath
		}
		if err := store.Save(ctx, decisionlog.Extraction{Meta: decisionlog.Meta{Agent: "claude-code", ID: s.id, Repository: repo, Branch: s.branch, Path: path},
			ContentHash: "c-" + s.id, Decisions: s.decisions, TurnTimes: times}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Save(ctx, decisionlog.Extraction{Meta: decisionlog.Meta{Agent: "codex", ID: "other-1", Repository: "acme/other", Branch: "main"},
		ContentHash: "c-other-1", TurnTimes: map[int]time.Time{1: day(2, 14)}, Decisions: []decisions.Decision{
			{ID: "dec-other", Summary: "Keep the other repository's checks in one workflow", Category: decisions.CategoryImplementation,
				Who: decisions.WhoAgent, Turns: []int{1}, Files: []string{".github/workflows/ci.yml"}},
		}}); err != nil {
		t.Fatal(err)
	}
	version, err := store.LiveVersion(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	ms := func(at time.Time) int64 { return at.UnixMilli() }
	pull := func(number int, title, state string, merged *time.Time, opened, updated time.Time) {
		var mergedAt any
		if merged != nil {
			mergedAt = ms(*merged)
		}
		exec(`INSERT INTO pull_request(repository, number, title, state, author, head_sha, base_sha, created_at, updated_at, merged_at)
VALUES (?,?,?,?,'author',?,'base',?,?,?)`, repo, number, title, state, "head-"+title, ms(opened), ms(updated), mergedAt)
	}
	shipped := day(1, 16)
	pull(12, "Serve the decision log locally", "closed", &shipped, day(2, 9), shipped)
	pull(7, "Reuse the existing PR page", "open", nil, day(1, 9), day(1, 12))
	pull(13, "A hosted-only Timeline", "closed", nil, day(10, 9), day(8, 9))
	// Shipped two weeks ago, and long ago: the directory's Shipped recently
	// and Older views.
	shippedRecently, shippedLongAgo := day(14, 16), day(60, 16)
	pull(20, "Export the decision log as Markdown", "closed", &shippedRecently, day(16, 9), shippedRecently)
	pull(21, "Capture Codex sessions", "closed", &shippedLongAgo, day(62, 9), shippedLongAgo)
	// Merged, but its Linear issue is still started: in progress.
	shippedLinear := day(5, 16)
	pull(22, "Link features to their Linear issues", "closed", &shippedLinear, day(6, 9), shippedLinear)
	// The user opened pull request 12: their login folds it into them.
	exec(`UPDATE pull_request SET author='ada-l' WHERE number=12`)
	feature := func(id, title, description, keys string, behind bool, updated time.Time) {
		summarized := 1
		if behind {
			summarized = 0
		}
		exec(`INSERT INTO feature(id, version_id, repository, title, description, digest, key_decisions_json, membership_version, summarized_version,
changed_at, created_at, updated_at) VALUES (?,?,?,?,?,?,?,1,?,?,?,?)`, id, version, repo, title, description,
			"Decisions and features captured on this computer, shown without the hosted service.", keys, summarized, ms(updated), ms(updated), ms(updated))
	}
	feature("feature-local", "Local decision log", "Shows the features and decisions captured on this computer in the app.",
		`[{"id":"dec-local","agent":"claude-code","session":"timeline-1","turn":1},{"id":"dec-viewer","agent":"claude-code","session":"timeline-1","turn":2}]`, false, day(1, 9))
	feature("feature-search", "Keyword search over decisions", "Finds decisions and features by the words in them.", `[]`, false, day(3, 9))
	feature("feature-hosted", "Hosted-only Timeline", "An earlier attempt that kept the Timeline on the hosted service.", `[]`, false, day(10, 9))
	feature("feature-pending", "", "", `[]`, true, day(4, 9))
	feature("feature-markdown", "Markdown export", "Exports a repository's decisions as a Markdown file.", `[]`, false, day(16, 9))
	feature("feature-linear", "Linear issue links", "Lists a feature's Linear issues and finds it by their keys.", `[]`, false, day(6, 9))
	feature("feature-codex", "Codex session capture", "Reads Codex sessions' decisions as well as Claude Code's.", `[]`, false, day(62, 9))
	// An early search feature the weekly consolidation merged into the
	// current one: a link to it opens a page that says so.
	feature("feature-search-early", "Search the decision log", "An early search feature.", `[]`, false, day(20, 9))
	exec(`UPDATE feature SET merged_into='feature-search' WHERE id='feature-search-early'`)
	member := func(number int, id string) {
		exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,?,?,'assigner',?)`,
			version, repo, number, id, ms(day(1, 9)))
	}
	member(12, "feature-local")
	member(7, "feature-local")
	member(13, "feature-hosted")
	member(20, "feature-markdown")
	member(21, "feature-codex")
	member(22, "feature-linear")
	issue := func(number int, key, title, state, stateType, namedIn string) {
		exec(`INSERT INTO pull_request_issue(repository, number, key, position, title, state, state_type, url, read_at, named_in)
VALUES (?,?,?,(SELECT count(*) FROM pull_request_issue WHERE repository=? AND number=?),?,?,?,?,?,?)`,
			repo, number, key, repo, number, title, state, stateType, "https://linear.app/acme/issue/"+key, ms(day(1, 9)), namedIn)
	}
	issue(12, "DEMO-41", "Serve the decision log from the daemon", "Done", "completed", "branch")
	issue(22, "DEMO-52", "Feature status from Linear", "In Progress", "started", "branch")
	issue(22, "DEMO-53", "Area tree from Linear projects", "Todo", "unstarted", "title")
	// Only mentioned in its description: listed behind "N more".
	issue(22, "DEMO-1", "Get familiar with Linear", "Done", "completed", "text")
	issue(22, "DEMO-9", "Decision log roadmap", "In Progress", "started", "text")
	issue(22, "DEMO-30", "Desktop app epic", "Backlog", "backlog", "text")
	own := func(session, id string) {
		exec(`INSERT INTO feature_session(version_id, repository, agent, session_id, feature_id, assigned_at) VALUES (?,?,'claude-code',?,?,?)`,
			version, repo, session, id, ms(day(3, 9)))
	}
	own("timeline-2", "feature-search")
	own("timeline-3", "feature-hosted")
	exec(`UPDATE pull_request SET head_sha=?,base_sha=?,paths_head_sha=?,paths_json='["internal/decisionlog/timeline.go"]' WHERE number=12`, head, head, head)
	exec(`UPDATE feature_pull SET assigned_head_sha=?,assigned_paths_json='["internal/decisionlog/timeline.go","internal/decisionlog/timeline_test.go","internal/decisionlog/store.go","README.md"]' WHERE number=12`, head)
	exec(`UPDATE pull_request SET head_sha=?,base_sha=?,paths_head_sha=?,paths_json='["app/src/timeline.tsx"]' WHERE number=7`, head, head, head)
	exec(`UPDATE feature_pull SET assigned_head_sha=?,assigned_paths_json='["app/src/timeline.tsx"]' WHERE number=7`, head)
	// The Markdown export shares the Timeline's server: the features' pages
	// show each other under Code.
	exec(`UPDATE feature_pull SET assigned_paths_json='["internal/decisionlog/timeline.go","internal/decisionlog/markdown.go"]' WHERE number=20`)
	exec(`INSERT INTO pull_commit(repository,number,sha,committed_at) VALUES (?,12,?,?)`, repo, head, ms(day(1, 11)))
	exec(`INSERT INTO pull_commit(repository,number,sha,committed_at) VALUES (?,7,?,?)`, repo, head, ms(day(1, 11)))
	exec(`INSERT INTO session_commit(agent,session_id,repository,sha,method,confidence) VALUES ('claude-code','timeline-1',?,?,'checkpoint',1)`, repo, head)
	exec(`INSERT INTO pr_summary(repository, number, content_hash, summary, created_at) VALUES (?,12,'h','Adds the local Timeline API and page.',?)`, repo, ms(day(1, 16)))
	// Generate real validated relevance/cache rows. Legacy seeded display keys
	// become visible only after this code-capable worker establishes significance.
	backend := &timelineAttributionBackend{t: t}
	worker := &decisionlog.FeatureWorker{Store: store, Registry: registry, Config: config.Default(), Backends: generate.Backends{Claude: func(string) generate.CheckedBackend { return backend }}}
	report, err := worker.AttributeDecisions(ctx, repo, sourceRepo.Dir, decisionlog.FeatureOptions{Manual: true, Backend: "claude", Model: "claude-haiku-5-5", AttributionLimit: 4})
	if err != nil || report.Decisions != 5 || backend.calls == 0 {
		t.Fatalf("fixture semantic attribution %+v calls%d %v", report, backend.calls, err)
	}
	if _, err := store.RefreshFootprints(ctx, repo); err != nil {
		t.Fatal(err)
	}
	return &decisionlog.Timeline{Store: store, Registry: registry, Home: home,
		Clone: func(context.Context, string) decisionlog.TimelineClone { return fixtureClone{} },
		Login: func(context.Context) string { return "ada-l" }}
}

// fixtureClone names the sessions' person and has no saved reviews.
type fixtureClone struct{}

func (fixtureClone) Person(context.Context) *decisionlog.Person {
	name := "Ada Lovelace"
	return &decisionlog.Person{Email: "ada@example.com", Name: &name}
}

func (fixtureClone) Review(context.Context, int, string) (string, string) { return "", "none" }

// fixtureBuilder plans every feature build on claude and stops each one at
// once, as a build whose backend went away.
type fixtureBuilder struct{}

func (fixtureBuilder) PlanFeatureBuild(context.Context, string, string, string) (jobs.FeatureBuildPlan, error) {
	return jobs.FeatureBuildPlan{Backend: "claude", Model: "claude-haiku-5-5"}, nil
}

func (fixtureBuilder) BuildFeatures(context.Context, string, string, string, func(jobs.Progress)) (float64, error) {
	return 0, &jobs.StoppedError{Reason: "backend_unavailable"}
}

// This fake implements Run only: browser citation fixtures traverse the same
// source export, schema validation and semantic persistence as production.
type timelineAttributionBackend struct {
	t     *testing.T
	calls int
}

func (*timelineAttributionBackend) Name() string                          { return agent.BackendClaude }
func (*timelineAttributionBackend) Check(context.Context) (string, error) { return "fixture", nil }
func (b *timelineAttributionBackend) Run(_ context.Context, req agent.Request) (agent.Result, error) {
	b.calls++
	for _, path := range []string{"internal/decisionlog/timeline.go", "app/src/timeline.tsx"} {
		if _, err := os.ReadFile(filepath.Join(req.Directory, "head", filepath.FromSlash(path))); err != nil {
			b.t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(req.Directory, "transcript.txt"))
	if err != nil {
		return agent.Result{}, err
	}
	var input struct{ Decisions []decisionlog.Decision }
	if err = json.Unmarshal(data, &input); err != nil {
		return agent.Result{}, err
	}
	resolutions := []map[string]any{}
	for _, d := range input.Decisions {
		feature := ""
		pull := 0
		key := false
		switch d.ID {
		case "dec-local":
			feature, pull, key = "feature-local", 12, true
		case "dec-viewer":
			feature, pull, key = "feature-local", 7, true
		case "dec-fts":
			// Key, though the feature's text names no key decision.
			feature, key = "feature-search", true
		case "dec-fts-prefix":
			feature = "feature-search"
		}
		resolutions = append(resolutions, map[string]any{"decision_id": d.ID, "feature_id": feature, "pull_number": pull, "key_eligible": key, "reason": "The captured choice directly supports the named local outcome; no feature is inferred for unsupported work."})
	}
	inner, _ := json.Marshal(map[string]any{"decisions": resolutions})
	document, _ := json.Marshal(map[string]any{"extraction": json.RawMessage(inner), "source_refs": []string{"internal/decisionlog/timeline.go", "app/src/timeline.tsx"}})
	return agent.Result{Document: document, Model: "claude-haiku-5-5", Calls: 1, Usage: agent.Usage{Input: 100, Output: 50}}, nil
}
