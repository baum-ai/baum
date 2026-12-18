package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/agentsessions/vendors"

	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/workstats"
	"github.com/baum-ai/baum/sessions"
)

// A repository gets one current version, made when it is first asked for.
func TestLiveVersion(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	first, err := s.LiveVersion(ctx, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.LiveVersion(ctx, "o/r")
	other, _ := s.LiveVersion(ctx, "o/s")
	if err != nil || first == 0 || again != first || other == first {
		t.Fatalf("versions %d %d %d, %v", first, again, other, err)
	}
	if _, err := s.db.Exec(`INSERT INTO feature_version(repository, state, created_at) VALUES ('o/r','current',0)`); err == nil {
		t.Fatal("a second current version must be refused")
	}
	if _, err := s.db.Exec(`INSERT INTO feature_version(repository, state, created_at) VALUES ('o/r','building',0)`); err != nil {
		t.Fatal(err)
	}
}

// fakeReader serves the pull request list of a repository, answering 304 to
// its ETag.
type fakeReader struct {
	pulls []map[string]any
	// version is the listing's ETag; changing the pulls changes it.
	version int
}

func (r *fakeReader) set(pulls ...map[string]any) {
	r.pulls = pulls
	r.version++
}

func (r *fakeReader) Read(_ context.Context, path, etag string) (int, http.Header, []byte, error) {
	current := fmt.Sprintf(`"e%d"`, r.version)
	if etag == current {
		return http.StatusNotModified, http.Header{}, nil, nil
	}
	if !strings.HasSuffix(path, "page=1") {
		return http.StatusOK, http.Header{}, []byte("[]"), nil
	}
	body, _ := json.Marshal(r.pulls)
	return http.StatusOK, http.Header{"Etag": []string{current}}, body, nil
}

func (s *Store) pathsAt(t *testing.T, number int) (head string, paths sql.NullString) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT paths_head_sha, paths_json FROM pull_request WHERE number=?`, number).Scan(&head, &paths); err != nil {
		t.Fatal(err)
	}
	return head, paths
}

// An empty first sync still moves the cursor to the start of its window, so
// the next one does not list the repository's whole history.
func TestFeatureSyncEmptyFirstListing(t *testing.T) {
	c := &clock{t0}
	s := openStore(t, c)
	reader := &fakeReader{}
	reader.set()
	w := &FeatureWorker{Store: s, Now: c.Now, Window: 24 * time.Hour,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}
	if _, err := w.Sync(context.Background(), "acme/widgets", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	state, err := s.Activate(context.Background(), "acme/widgets")
	if err != nil || !state.Cursor.Equal(t0.Add(-24*time.Hour)) || state.ETag != `"e1"` {
		t.Fatalf("state = %+v, %v", state, err)
	}
}

func pullJSON(number int, head, base string) map[string]any {
	return map[string]any{
		"number": number, "title": fmt.Sprintf("PR %d", number), "state": "open",
		"created_at": "2026-07-01T08:00:00Z", "updated_at": "2026-07-01T11:00:00Z",
		"user": map[string]any{"login": "grace", "type": "User"},
		"head": map[string]any{"ref": "feature", "sha": head}, "base": map[string]any{"ref": "main", "sha": base},
	}
}

// Sync records the pull requests, fetches a missing head and reads paths and
// commits; Index links the commits to the session that made them, and the
// links attribute the captured session to its pull request's feature.
func TestFeatureSyncAndIndex(t *testing.T) {
	ctx := context.Background()
	f := linktest.New(t)
	// The clone's origin names the repository and leads to a local bare
	// copy holding pull request 6's head, which the clone lacks.
	remote := filepath.Join(t.TempDir(), "remote.git")
	linktest.Git(t, f.Repo, "clone", "-q", "--bare", f.Repo, remote)
	linktest.Git(t, remote, "update-ref", "refs/pull/5/head", f.Head)
	// Pull request 7 has no ref on the remote: its fetches fail although the
	// remote answers, so it is counted as failing rather than blocking.
	work := filepath.Join(t.TempDir(), "work")
	linktest.Git(t, f.Repo, "clone", "-q", remote, work)
	linktest.Git(t, work, "checkout", "-q", "-b", "six", f.Base)
	if err := os.WriteFile(filepath.Join(work, "d.txt"), []byte("d\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linktest.Git(t, work, "add", "d.txt")
	linktest.Git(t, work, "commit", "-q", "-m", "Six")
	six := linktest.Git(t, work, "rev-parse", "HEAD")
	linktest.Git(t, work, "push", "-q", "origin", "HEAD:refs/pull/6/head")
	linktest.Git(t, f.Repo, "remote", "set-url", "origin", "https://github.com/acme/widgets.git")
	linktest.Git(t, f.Repo, "config", "url."+remote+".insteadOf", "https://github.com/acme/widgets.git")

	c := &clock{time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, c)
	// This is ongoing live work: the log was activated before these PRs opened.
	if _, err := s.Activate(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE pull_sync SET activated_at=? WHERE repository='acme/widgets'`, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// Pull request 7's listed head is nowhere; 9 is a bot's and 10 was closed
	// unmerged, so neither is read.
	missing := strings.Repeat("e", 40)
	bot, closed := pullJSON(9, f.Head, f.Base), pullJSON(10, f.Head, f.Base)
	bot["user"] = map[string]any{"login": "dependabot[bot]", "type": "Bot"}
	closed["state"] = "closed"
	reader := &fakeReader{}
	reader.set(pullJSON(5, f.Head, f.Base), pullJSON(6, six, f.Base), pullJSON(7, missing, f.Base), bot, closed)
	on := featureRegistry{prefs: repos.Preferences{Automatic: true}, repositories: []repos.Repository{
		{Repository: linktest.Repository, Clones: []repos.Clone{{Path: f.Repo, Available: true}}}}}
	w := &FeatureWorker{Store: s, Registry: on, Now: c.Now, Sessions: f.Store,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}

	// One pass reads the others and links their commits although pull
	// request 7 cannot be read.
	w.RunOnce(ctx)
	if head, paths := s.pathsAt(t, 7); head != "" || paths.Valid {
		t.Fatalf("pull request 7 = %s %v after one failure", head, paths)
	}
	for _, n := range []int{9, 10} {
		if head, _ := s.pathsAt(t, n); head != "" {
			t.Fatalf("pull request %d was read", n)
		}
	}
	if got := linktest.Git(t, f.Repo, "rev-parse", "refs/baum/pull/6/head"); got != six {
		t.Fatalf("pull request 6's head was not fetched: %s", got)
	}
	if head, paths := s.pathsAt(t, 5); head != f.Head || paths.String != `["b.txt","c.txt"]` {
		t.Fatalf("pull request 5 = %s %v", head, paths)
	}
	var linked int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_commit`).Scan(&linked); err != nil || linked != 1 {
		t.Fatalf("%d links after the pass, %v", linked, err)
	}

	// The pass's full re-link had pull request 7 read again at once; then it
	// waits FeatureQuiet, and its paths are unknown after its third failure.
	report, err := w.Sync(ctx, linktest.Repository, f.Repo)
	if err != nil || !report.NotModified || report.Calls != 1 || report.PathsFailed != 1 || report.PathsUnknown != 0 {
		t.Fatalf("second sync = %+v, %v", report, err)
	}
	if report, err = w.Sync(ctx, linktest.Repository, f.Repo); err != nil || report.PathsFailed != 0 {
		t.Fatalf("retried too soon: %+v, %v", report, err)
	}
	c.now = c.now.Add(FeatureQuiet)
	if report, err = w.Sync(ctx, linktest.Repository, f.Repo); err != nil || report.PathsFailed != 1 || report.PathsUnknown != 1 {
		t.Fatalf("third try = %+v, %v", report, err)
	}
	if head, paths := s.pathsAt(t, 7); head != missing || paths.Valid {
		t.Fatalf("pull request 7 = %s %v, want its head with unknown paths", head, paths)
	}

	// With the remote out of reach, the pass fails without counting a
	// failure against any pull request.
	linktest.Git(t, f.Repo, "config", "--unset", "url."+remote+".insteadOf")
	linktest.Git(t, f.Repo, "config", "url."+filepath.Join(t.TempDir(), "gone")+".insteadOf", "https://github.com/acme/widgets.git")
	other := strings.Repeat("d", 40)
	reader.set(pullJSON(5, f.Head, f.Base), pullJSON(6, six, f.Base), pullJSON(8, other, f.Base))
	if report, err = w.Sync(ctx, linktest.Repository, f.Repo); err == nil || report.PathsFailed != 0 {
		t.Fatalf("sync without the remote = %+v, %v", report, err)
	}
	var failures int
	if err := s.db.QueryRow(`SELECT paths_failures FROM pull_request WHERE number=8`).Scan(&failures); err != nil || failures != 0 {
		t.Fatalf("failures = %d, %v", failures, err)
	}
	if head, _ := s.pathsAt(t, 8); head != "" {
		t.Fatalf("a failed fetch recorded head %s", head)
	}

	// Turned off during a pass, the repository's pull requests are left
	// and its commits not linked; nothing is fetched (the remote is still
	// gone, so a fetch would fail the pass).
	reader.set(pullJSON(5, f.Head, f.Base), pullJSON(6, six, f.Base), pullJSON(8, other, f.Base), pullJSON(12, f.Head, f.Base))
	c.now = c.now.Add(FeatureQuiet)
	linkedAt := w.windowLinked[linktest.Repository]
	w.Registry = turnedOff{on}
	w.RunOnce(ctx)
	if head, _ := s.pathsAt(t, 12); head != "" || !w.windowLinked[linktest.Repository].Equal(linkedAt) {
		t.Fatalf("a repository turned off was read (head %q) or linked", head)
	}
	w.Registry = nil

	indexed, err := w.Index(ctx, linktest.Repository, f.Repo, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !indexed.Full || indexed.Commits != 3 || indexed.Links != 1 || indexed.Sessions != 1 {
		t.Fatalf("index = %+v", indexed)
	}
	// The daily re-link has unknown paths read again.
	if head, _ := s.pathsAt(t, 7); head != "" {
		t.Fatal("unknown paths are not retried")
	}
	// A full pass remembers its proven inputs and commit metadata too. Both
	// unchanged window passes read no transcripts or git commit objects.
	// A session write still causes a new link.
	relink := func(name string, unchanged bool) {
		t.Helper()
		c.now = c.now.Add(FeatureQuiet)
		counters := workstats.Take().Counters
		before := counters["locallink.link_commits"]
		indexed, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false)
		read := workstats.Take().Counters["locallink.link_commits"] > before
		if err != nil || indexed.Unchanged != unchanged || read == unchanged || (!unchanged && indexed.Links != 1) {
			t.Fatalf("%s = %+v (sessions read: %t), %v", name, indexed, read, err)
		}
		if unchanged {
			after := workstats.Take().Counters
			for _, command := range []string{"git.diff-tree", "git.log", "git.cat-file"} {
				if after[command] != counters[command] {
					t.Fatalf("%s ran %s for unchanged commits", name, command)
				}
			}
		}
	}
	relink("window re-link", true)
	relink("unchanged window re-link", true)
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_commit`).Scan(&linked); err != nil || linked != 1 {
		t.Fatalf("%d links after an unchanged re-link, %v", linked, err)
	}
	transcripts, err := filepath.Glob(filepath.Join(f.Store.ClaudeProjectsDir, "*", linktest.SessionID+".jsonl"))
	if err != nil || len(transcripts) != 1 {
		t.Fatalf("transcripts %v, %v", transcripts, err)
	}
	written := time.Now().Add(time.Hour)
	if err := os.Chtimes(transcripts[0], written, written); err != nil {
		t.Fatal(err)
	}
	relink("window re-link after a session was written", false)

	// The session's decisions go to pull request 5's feature once the
	// session was captured.
	version, err := s.LiveVersion(ctx, linktest.Repository)
	if err != nil {
		t.Fatal(err)
	}
	for _, insert := range []string{
		`INSERT INTO feature(id, version_id, repository, changed_at, created_at, updated_at) VALUES ('F', ?, ?, 0, 0, 0)`,
		`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?, ?, 5, 'F', 'assigner', 0)`,
	} {
		if _, err := s.db.Exec(insert, version, linktest.Repository); err != nil {
			t.Fatal(err)
		}
	}
	links, err := s.SessionLinks(ctx, linktest.Repository, "claude-code", linktest.SessionID)
	if err != nil || len(links.PullRequests) != 0 {
		t.Fatalf("an uncaptured session has no links: %+v, %v", links, err)
	}
	if err := s.Skip(ctx, Meta{Agent: "claude-code", ID: linktest.SessionID, Repository: linktest.Repository}, "test"); err != nil {
		t.Fatal(err)
	}
	links, err = s.SessionLinks(ctx, linktest.Repository, "claude-code", linktest.SessionID)
	if err != nil || len(links.PullRequests) != 1 || links.Features()[0] != "F" {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if pull := links.PullRequests[0]; pull.Number != 5 || !slices.Equal(pull.Commits, f.Commits[:1]) || !slices.Equal(pull.Paths, []string{"b.txt", "c.txt"}) {
		t.Fatalf("pull = %+v", pull)
	}

	// Linking a commit again replaces its links.
	if err := s.ReplaceSessionCommits(ctx, linktest.Repository, f.Commits[:1], nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if links, err = s.SessionLinks(ctx, linktest.Repository, "claude-code", linktest.SessionID); err != nil || len(links.PullRequests) != 0 {
		t.Fatalf("links after replace = %+v, %v", links, err)
	}
	// Within the day, a tick with nothing new links nothing.
	if indexed, err = w.Index(ctx, linktest.Repository, f.Repo, nil, false); err != nil || indexed.Full || indexed.Commits != 0 {
		t.Fatalf("index = %+v, %v", indexed, err)
	}
}

// A first build indexes from a job's goroutine while Run's goroutine runs
// the stages; both use the worker's per-repository times.
func TestFeatureIndexBesideRunOnce(t *testing.T) {
	ctx := context.Background()
	f := linktest.New(t)
	c := &clock{time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC)}
	reader := &fakeReader{}
	on := featureRegistry{prefs: repos.Preferences{Automatic: true}, repositories: []repos.Repository{
		{Repository: linktest.Repository, Clones: []repos.Clone{{Path: f.Repo, Available: true}}}}}
	w := &FeatureWorker{Store: openStore(t, c), Registry: on, Now: c.Now, Sessions: f.Store,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { w.RunOnce(ctx) })
		wg.Go(func() {
			if _, err := w.Index(ctx, linktest.Repository, f.Repo, nil, true); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

type featureRegistry struct {
	prefs        repos.Preferences
	repositories []repos.Repository
	// listed is told each time the repositories are read.
	listed chan struct{}
}

func (r featureRegistry) Preferences(context.Context) (repos.Preferences, error) { return r.prefs, nil }
func (r featureRegistry) Repositories(context.Context) ([]repos.Repository, error) {
	if r.listed != nil {
		r.listed <- struct{}{}
	}
	return r.repositories, nil
}

// turnedOff lists the repository but reads it as off: it was turned off
// after the pass began.
type turnedOff struct{ featureRegistry }

func (turnedOff) RepositorySettings(context.Context, string) (repos.Settings, bool, error) {
	off := false
	return repos.Settings{Decisions: &off}, true, nil
}

func (r featureRegistry) RepositorySettings(_ context.Context, repository string) (repos.Settings, bool, error) {
	for _, each := range r.repositories {
		if each.Repository == repository {
			return each.Settings, true, nil
		}
	}
	return repos.Settings{}, false, nil
}

// A repository whose decisions are not captured is never synced, and Run
// returns once its context ends. A failed repository waits before it is
// tried again.
func TestFeatureWorkerGateAndShutdown(t *testing.T) {
	off := false
	for name, registry := range map[string]featureRegistry{
		"on":             {prefs: repos.Preferences{Automatic: true}},
		"paused":         {prefs: repos.Preferences{Automatic: false}},
		"decisions off":  {prefs: repos.Preferences{Automatic: true, Decisions: repos.DecisionPreferences{Enabled: &off}}},
		"repository off": {prefs: repos.Preferences{Automatic: true}, repositories: []repos.Repository{{Settings: repos.Settings{Decisions: &off}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if len(registry.repositories) == 0 {
				registry.repositories = []repos.Repository{{}}
			}
			registry.repositories[0].Repository = "acme/widgets"
			registry.repositories[0].Clones = []repos.Clone{{Path: t.TempDir(), Available: true}}
			registry.listed = make(chan struct{}, 16)
			calls := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// A repository turned on is reached, and the daemon stops in the
			// middle of its pass.
			w := &FeatureWorker{Store: openStore(t, &clock{t0}), Registry: registry, Tick: time.Hour,
				GitHub: func(ctx context.Context, _ github.Repository) (github.Reader, error) {
					calls++
					cancel()
					return nil, ctx.Err()
				}}
			done := make(chan struct{})
			go func() {
				w.Run(ctx)
				close(done)
			}()
			if name != "on" {
				// The first pass reads the repositories; a wake starts a
				// second, so the first has finished when it reads them again.
				<-registry.listed
				w.Wake()
				<-registry.listed
				cancel()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not return")
			}
			if want := map[bool]int{true: 1}[name == "on"]; calls != want {
				t.Fatalf("GitHub was called %d times, want %d", calls, want)
			}
		})
	}
}

// A commit in two pull requests links the session to both; another
// repository's rows never count, and a pull request's paths include those
// it was assigned with.
func TestSessionLinksAcrossPullRequests(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	if err := s.Skip(ctx, Meta{Agent: "codex", ID: "s1", Repository: "o/r"}, "test"); err != nil {
		t.Fatal(err)
	}
	for _, repository := range []string{"o/r", "o/other"} {
		version, err := s.LiveVersion(ctx, repository)
		if err != nil {
			t.Fatal(err)
		}
		for i, number := range []int{10, 11} {
			feature := fmt.Sprintf("%s-F%d", repository, i)
			for _, stmt := range []struct {
				query string
				args  []any
			}{
				{`INSERT INTO pull_request(repository, number, title, state, head_sha, base_sha, created_at, updated_at, paths_head_sha, paths_json)
VALUES (?,?,'t','open','h','b',?,0,'h',?)`, []any{repository, number, number, fmt.Sprintf(`["p%d"]`, number)}},
				{`INSERT INTO pull_commit(repository, number, sha, committed_at) VALUES (?,?,'X',0)`, []any{repository, number}},
				{`INSERT INTO feature(id, version_id, repository, changed_at, created_at, updated_at) VALUES (?,?,?,0,0,0)`, []any{feature, version, repository}},
				{`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json)
VALUES (?,?,?,?,'assigner',0,'["old"]')`, []any{version, repository, number, feature}},
			} {
				if _, err := s.db.Exec(stmt.query, stmt.args...); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.ReplaceSessionCommits(ctx, repository, []string{"X"}, []SessionCommit{
			{Agent: "codex", SessionID: "s1", SHA: "X", Method: "files_overlap", Confidence: 0.5},
			{Agent: "codex", SessionID: "s1", SHA: "X", Method: "commit_ref", Confidence: 0.9},
			{Agent: "codex", SessionID: "s1", SHA: "X", Method: "start_commit", Confidence: 0.7},
		}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	var method string
	if err := s.db.QueryRow(`SELECT method FROM session_commit WHERE repository='o/r'`).Scan(&method); err != nil || method != "commit_ref" {
		t.Fatalf("kept %q, %v; want the strongest link", method, err)
	}
	links, err := s.SessionLinks(ctx, "o/r", "codex", "s1")
	if err != nil || len(links.PullRequests) != 2 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	for i, pull := range links.PullRequests {
		if pull.FeatureID != fmt.Sprintf("o/r-F%d", i) || !slices.Equal(pull.Commits, []string{"X"}) ||
			!slices.Equal(pull.Paths, []string{"old", fmt.Sprintf("p%d", pull.Number)}) {
			t.Fatalf("pull = %+v", pull)
		}
	}
}

// A linked session is keyed as capture keys it: a Codex session's agent and
// id are the ones its live transcript is located by.
func TestLinkedSessionsKeyAsCapture(t *testing.T) {
	if AgentOfVendor["claude_code"] != livesessions.AgentClaudeCode || AgentOfVendor["codex"] != livesessions.AgentCodex || AgentOfVendor["cursor"] != livesessions.AgentCursor {
		t.Fatalf("AgentOfVendor = %v", AgentOfVendor)
	}
	home, repo := t.TempDir(), t.TempDir()
	linktest.Git(t, repo, "init", "-q")
	const id = "019a0000-0000-7000-8000-000000000001"
	rollout := filepath.Join(home, ".codex", "sessions", "2026", "07", "01", "rollout-2026-07-01T10-00-00-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rollout, []byte(fmt.Sprintf(`{"timestamp":"2026-07-01T10:00:00.000Z","type":"session_meta","payload":{"id":%q,"cwd":%q,"cli_version":"0.69.0","model_provider":"openai"}}
{"timestamp":"2026-07-01T10:00:05.000Z","type":"event_msg","payload":{"type":"user_message","message":"hello"}}
`, id, repo)), 0o644); err != nil {
		t.Fatal(err)
	}
	found, _, err := sessions.Load(context.Background(), repo, sessions.Options{
		Sources: []vendors.Slug{vendors.Codex}, CodexSessionsDir: filepath.Join(home, ".codex", "sessions"),
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("found = %+v, %v", found, err)
	}
	agent := AgentOfVendor[found[0].Vendor]
	if agent != livesessions.AgentCodex || found[0].ID != id {
		t.Fatalf("session %s %s", found[0].Vendor, found[0].ID)
	}
	if _, err := livesessions.Locate(home, "", agent, found[0].ID, ""); err != nil {
		t.Fatalf("capture cannot locate the linked session: %v", err)
	}
}

// manyReader lists count pull requests by bots, newest first, a minute apart
// from updated down.
type manyReader struct {
	count   int
	updated time.Time
}

func (r manyReader) Read(_ context.Context, path, _ string) (int, http.Header, []byte, error) {
	parsed, err := url.Parse(path)
	if err != nil {
		return 0, nil, nil, err
	}
	perPage, _ := strconv.Atoi(parsed.Query().Get("per_page"))
	page, _ := strconv.Atoi(parsed.Query().Get("page"))
	rows := []map[string]any{}
	for n := (page-1)*perPage + 1; n <= min(page*perPage, r.count); n++ {
		row := pullJSON(n, strings.Repeat("a", 40), strings.Repeat("b", 40))
		row["updated_at"] = r.updated.Add(-time.Duration(n) * time.Minute).Format(time.RFC3339)
		row["user"] = map[string]any{"login": "bot", "type": "Bot"}
		rows = append(rows, row)
	}
	body, _ := json.Marshal(rows)
	return http.StatusOK, http.Header{"Etag": []string{`"many"`}}, body, nil
}

// A listing cut at its bound skips the older tail: the cursor moves to the
// newest update, so the next sync does not list them all again.
func TestFeatureSyncTruncatedListing(t *testing.T) {
	defer github.SetMaxPulls(128)()
	c := &clock{t0}
	s := openStore(t, c)
	reader := manyReader{count: 300, updated: t0}
	w := &FeatureWorker{Store: s, Now: c.Now, Window: 30 * 24 * time.Hour,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}
	report, err := w.Sync(context.Background(), "acme/widgets", t.TempDir())
	if err != nil || !report.Truncated || report.Listed != 128 {
		t.Fatalf("report = truncated %t, %d listed, %v", report.Truncated, report.Listed, err)
	}
	state, err := s.Activate(context.Background(), "acme/widgets")
	if err != nil || !state.Cursor.Equal(t0.Add(-time.Minute)) {
		t.Fatalf("cursor = %v, %v", state.Cursor, err)
	}
}

// A new head starts a pull request's failure count again; the third failure
// at a head leaves its paths unknown, and the daily re-link has it, and every
// other failed one, read again at once.
func TestPathFailuresFollowTheHead(t *testing.T) {
	ctx := context.Background()
	c := &clock{t0}
	s := openStore(t, c)
	list := func(number int, head string) {
		t.Helper()
		pull := github.ListedPull{Number: number, State: "open", HeadSHA: head, BaseSHA: "b", UpdatedAt: t0}
		if err := s.SavePulls(ctx, "o/r", []github.ListedPull{pull}, "", t0); err != nil {
			t.Fatal(err)
		}
	}
	state := func(number int) (head string, failures int, retry sql.NullInt64) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT paths_head_sha, paths_failures, paths_retry_at FROM pull_request WHERE number=?`, number).
			Scan(&head, &failures, &retry); err != nil {
			t.Fatal(err)
		}
		return head, failures, retry
	}
	fail := func(number int, head string, wantUnknown bool) {
		t.Helper()
		if unknown, err := s.PathsFailed(ctx, "o/r", number, head); err != nil || unknown != wantUnknown {
			t.Fatalf("unknown %t, %v", unknown, err)
		}
	}
	if _, err := s.Activate(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	list(1, "h1")
	list(2, "x1")
	fail(1, "h1", false)
	fail(1, "h1", false)
	list(1, "h1")
	if _, failures, retry := state(1); failures != 2 || !retry.Valid {
		t.Fatalf("the same head kept %d failures, retry %v", failures, retry)
	}
	list(1, "h2")
	if _, failures, retry := state(1); failures != 0 || retry.Valid {
		t.Fatalf("a new head kept %d failures, retry %v", failures, retry)
	}
	for try := 1; try <= FeaturePathTries; try++ {
		fail(1, "h2", try == FeaturePathTries)
	}
	if head, _, _ := state(1); head != "h2" {
		t.Fatalf("unknown at head %q", head)
	}
	fail(2, "x1", false)
	if err := s.RetryUnknownPaths(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if head, failures, retry := state(1); head != "" || failures != 0 || retry.Valid {
		t.Fatalf("unknown pull request after the re-link: %q %d %v", head, failures, retry)
	}
	if _, failures, retry := state(2); failures != 1 || retry.Valid {
		t.Fatalf("failed pull request after the re-link: %d %v", failures, retry)
	}
}

// A pull request's recorded commits are linked again at the head they were
// recorded at while a newer head cannot be read.
func TestRelinkReadsTheRecordedHead(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	if _, err := s.Activate(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	save := func(head string) {
		t.Helper()
		pull := github.ListedPull{Number: 1, State: "open", HeadSHA: head, BaseSHA: "b", UpdatedAt: t0}
		if err := s.SavePulls(ctx, "o/r", []github.ListedPull{pull}, "", t0); err != nil {
			t.Fatal(err)
		}
	}
	save("h1")
	if err := s.SetPullPaths(ctx, "o/r", 1, "h1", []string{"a"}, []PullCommit{{SHA: "c1", CommittedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	save("h2")
	pulls, err := s.PullsWithCommitsSince(ctx, "o/r", t0.Add(-time.Hour))
	if err != nil || len(pulls) != 1 || pulls[0].HeadSHA != "h1" {
		t.Fatalf("pulls = %+v, %v", pulls, err)
	}
}

// A pull request retargeted to another base, its head unchanged, has its
// commits read again.
func TestRetargetedPullIsReadAgain(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	if _, err := s.Activate(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	save := func(base string) {
		t.Helper()
		pull := github.ListedPull{Number: 1, State: "open", HeadSHA: "h", BaseSHA: base, UpdatedAt: t0}
		if err := s.SavePulls(ctx, "o/r", []github.ListedPull{pull}, "", t0); err != nil {
			t.Fatal(err)
		}
	}
	due := func() int {
		t.Helper()
		pulls, err := s.PullsWithoutPaths(ctx, "o/r")
		if err != nil {
			t.Fatal(err)
		}
		return len(pulls)
	}
	save("b1")
	if err := s.SetPullPaths(ctx, "o/r", 1, "h", []string{"a"}, nil); err != nil {
		t.Fatal(err)
	}
	save("b1")
	if due() != 0 {
		t.Fatal("an unchanged pull request is read again")
	}
	save("b2")
	if due() != 1 {
		t.Fatal("a retargeted pull request is not read again")
	}
}

// A repository turned off after its sync has no sessions read, even when
// the sync had nothing to do.
func TestFeatureGateBeforeLinking(t *testing.T) {
	c := &clock{t0}
	s := openStore(t, c)
	reader := &fakeReader{}
	reader.set()
	on := featureRegistry{prefs: repos.Preferences{Automatic: true}, repositories: []repos.Repository{
		{Repository: "acme/widgets", Clones: []repos.Clone{{Path: t.TempDir(), Available: true}}}}}
	w := &FeatureWorker{Store: s, Registry: turnedOff{on}, Now: c.Now,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}
	w.RunOnce(context.Background())
	state, err := s.Activate(context.Background(), "acme/widgets")
	if err != nil || state.Cursor.IsZero() || !state.RelinkedAt.IsZero() {
		t.Fatalf("state = %+v, %v; want synced and not linked", state, err)
	}
	// Turned on, the same pass links.
	w.Registry = on
	w.RunOnce(context.Background())
	if state, err = s.Activate(context.Background(), "acme/widgets"); err != nil || state.RelinkedAt.IsZero() {
		t.Fatalf("state = %+v, %v; want linked", state, err)
	}
}

// A store made with today's schema is not migrated, and keeps its sync state.
func TestOpenKeepsACurrentStoresSyncState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decisions", "decisions.sqlite")
	s, err := Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(context.Background(), "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE pull_sync SET etag='"e1"', cursor_updated_at=5`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if s, err = Open(path, OpenOptions{}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if state, err := s.Activate(context.Background(), "acme/widgets"); err != nil || state.ETag != `"e1"` || state.Cursor.IsZero() {
		t.Fatalf("state %+v, %v", state, err)
	}
}

// ListHistory lists every pull request once, whatever their age, and
// leaves the sync's ETag and cursor as they were.
func TestListHistoryOnce(t *testing.T) {
	c := &clock{time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC)}
	s := openStore(t, c)
	reader := &fakeReader{}
	old := pullJSON(1, strings.Repeat("a", 40), strings.Repeat("b", 40))
	old["created_at"], old["updated_at"] = "2023-01-01T08:00:00Z", "2023-01-02T08:00:00Z"
	// Most recently updated first, as GitHub lists them.
	reader.set(pullJSON(2, strings.Repeat("c", 40), strings.Repeat("b", 40)), old)
	w := &FeatureWorker{Store: s, Now: c.Now,
		GitHub: func(context.Context, github.Repository) (github.Reader, error) { return reader, nil }}
	// The first sync lists the recent one; reading its paths fails, as the
	// directory is no clone.
	_, _ = w.Sync(context.Background(), "acme/widgets", t.TempDir())
	before, err := s.Activate(context.Background(), "acme/widgets")
	if err != nil || before.ETag == "" || before.Cursor.IsZero() {
		t.Fatalf("state after the sync %+v, %v", before, err)
	}
	// A sync saved a later update of pull request 2 meanwhile.
	if _, err := s.db.Exec(`UPDATE pull_request SET title='Fresher', updated_at=updated_at+1 WHERE number=2`); err != nil {
		t.Fatal(err)
	}
	report, err := w.ListHistory(context.Background(), "acme/widgets")
	if err != nil || !report.Listed || report.PullRequests != 2 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	after, err := s.Activate(context.Background(), "acme/widgets")
	if err != nil || after.ETag != before.ETag || !after.Cursor.Equal(before.Cursor) || after.HistoryListedAt.IsZero() {
		t.Fatalf("state %+v, then %+v, %v", before, after, err)
	}
	var stored int
	var title string
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM pull_request WHERE repository='acme/widgets'`).Scan(&stored)
	if err := s.db.QueryRow(`SELECT title FROM pull_request WHERE number=2`).Scan(&title); err != nil || title != "Fresher" {
		t.Fatalf("the listing replaced a later update: %q, %v", title, err)
	}
	again, err := w.ListHistory(context.Background(), "acme/widgets")
	if err != nil || again.Listed || again.Calls != 0 || stored != 2 {
		t.Fatalf("second listing %+v, %v; %d stored", again, err, stored)
	}
}

// The flow reads people's pull requests opened or merged in the window, and
// tells a repository the feature log never listed from one with none.
func TestPullFlowReadsOpenedOrMergedSince(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	since := t0.Add(-7 * 24 * time.Hour)
	if _, listed, err := s.PullFlow(ctx, "o/r", since); err != nil || listed {
		t.Fatalf("before a listing: listed %v, %v", listed, err)
	}
	if _, err := s.Activate(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	merged := t0.Add(-time.Hour)
	old := since.Add(-24 * time.Hour)
	pulls := []github.ListedPull{
		{Number: 1, State: "open", Author: "me", HeadSHA: "h", BaseSHA: "b", CreatedAt: t0.Add(-2 * time.Hour), UpdatedAt: t0},
		// Opened before the window, merged in it: shipped in the window.
		{Number: 2, State: "closed", Author: "ada", HeadSHA: "h", BaseSHA: "b", CreatedAt: old, UpdatedAt: t0, MergedAt: &merged},
		{Number: 3, State: "open", Author: "dependabot[bot]", Bot: true, HeadSHA: "h", BaseSHA: "b", CreatedAt: t0, UpdatedAt: t0},
		{Number: 4, State: "closed", Author: "ada", HeadSHA: "h", BaseSHA: "b", CreatedAt: old, UpdatedAt: old},
	}
	if err := s.SavePulls(ctx, "o/r", pulls, "", t0); err != nil {
		t.Fatal(err)
	}
	got, listed, err := s.PullFlow(ctx, "o/r", since)
	if err != nil || !listed {
		t.Fatalf("listed %v, %v", listed, err)
	}
	if len(got) != 2 || got[0].Author != "ada" || got[0].MergedAt == nil || !got[0].MergedAt.Equal(merged) || got[1].Author != "me" || got[1].MergedAt != nil {
		t.Errorf("flow = %+v, want ada's merged one, then mine", got)
	}
}

// Skipping an unchanged window must not freeze the persisted links when
// the actual contribution evidence in a previously cached session changes.
func TestFeatureIndexRefreshesLinksAfterSessionEvidenceChanges(t *testing.T) {
	ctx := context.Background()
	f := linktest.New(t)
	c := &clock{time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	s := openStore(t, c)
	if _, err := s.Activate(ctx, linktest.Repository); err != nil {
		t.Fatal(err)
	}
	pull := github.ListedPull{Number: 1, State: "open", HeadSHA: f.Head, BaseSHA: f.Base, UpdatedAt: c.now}
	if err := s.SavePulls(ctx, linktest.Repository, []github.ListedPull{pull}, "", c.now); err != nil {
		t.Fatal(err)
	}
	recorded := []PullCommit{}
	for _, sha := range f.Commits {
		recorded = append(recorded, PullCommit{SHA: sha, CommittedAt: c.now.Add(-time.Hour)})
	}
	if err := s.SetPullPaths(ctx, linktest.Repository, 1, f.Head, []string{"b.txt", "c.txt"}, recorded); err != nil {
		t.Fatal(err)
	}
	settle := func() {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(f.Store.ClaudeProjectsDir, "*", "*.jsonl"))
		if err != nil || len(files) == 0 {
			t.Fatal(err)
		}
		for _, p := range files {
			if err := os.Chtimes(p, c.now, c.now); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle()
	w := &FeatureWorker{Store: s, Now: c.Now, Sessions: f.Store}
	run := func(full, unchanged bool, want int) {
		t.Helper()
		report, err := w.Index(ctx, linktest.Repository, f.Repo, nil, full)
		if err != nil || report.Unchanged != unchanged {
			t.Fatalf("index %+v %v", report, err)
		}
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_commit WHERE repository=?`, linktest.Repository).Scan(&n); err != nil || n != want {
			t.Fatalf("persisted links %d want %d: %v", n, want, err)
		}
	}
	run(true, false, 1)
	c.now = c.now.Add(FeatureQuiet)
	run(false, true, 1)
	// Replace commit creation with an edit to an unrelated path. Neither
	// transcript commit evidence nor a Git-writing reflog window remains.
	f.AddEditor(t, linktest.SessionID, "10", "unrelated.txt")
	settle()
	c.now = c.now.Add(FeatureQuiet)
	run(false, false, 0)
	// Restoring real commit creation must restore attribution too.
	f.AddSession(t, linktest.SessionID, f.Repo, "restored contribution")
	settle()
	c.now = c.now.Add(FeatureQuiet)
	run(false, false, 1)
}

// Commits past the lookback keep their links, until the linking rules
// change: the next re-link then reads every commit since activation once.
func TestFeatureIndexRelinksSinceActivationOnNewRules(t *testing.T) {
	for _, tc := range []struct {
		name      string
		activated time.Time
		want      int
	}{
		{"activated before the commits", time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC), 1},
		{"activated after the commits", time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := linktest.New(t)
			c := &clock{tc.activated}
			s := openStore(t, c)
			if _, err := s.Activate(ctx, linktest.Repository); err != nil {
				t.Fatal(err)
			}
			committed := time.Date(2026, 7, 1, 10, 30, 0, 0, time.UTC)
			pull := github.ListedPull{Number: 1, State: "open", HeadSHA: f.Head, BaseSHA: f.Base, UpdatedAt: committed}
			if err := s.SavePulls(ctx, linktest.Repository, []github.ListedPull{pull}, "", committed); err != nil {
				t.Fatal(err)
			}
			var recorded []PullCommit
			for _, sha := range f.Commits {
				recorded = append(recorded, PullCommit{SHA: sha, CommittedAt: committed})
			}
			if err := s.SetPullPaths(ctx, linktest.Repository, 1, f.Head, []string{"b.txt", "c.txt"}, recorded); err != nil {
				t.Fatal(err)
			}
			c.now = committed.Add(20 * 24 * time.Hour)
			w := &FeatureWorker{Store: s, Now: c.Now, Sessions: f.Store}
			links := func() int {
				t.Helper()
				var n int
				if err := s.db.QueryRow(`SELECT COUNT(*) FROM session_commit WHERE repository=?`, linktest.Repository).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			// Linked by the current rules, the commits are past the lookback.
			if err := s.SetLinkVersion(ctx, linktest.Repository, LinkVersion); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Index(ctx, linktest.Repository, f.Repo, nil, true); err != nil || links() != 0 {
				t.Fatalf("links %d, %v; want none past the lookback", links(), err)
			}
			if err := s.SetLinkVersion(ctx, linktest.Repository, LinkVersion-1); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false); err != nil || links() != tc.want {
				t.Fatalf("links %d, %v; want %d", links(), err, tc.want)
			}
			if state, err := s.Activate(ctx, linktest.Repository); err != nil || state.LinkVersion != LinkVersion {
				t.Fatalf("state %+v, %v", state, err)
			}
			// The next daily re-link leaves them as they are.
			c.now = c.now.Add(FeatureRelinkEvery)
			if _, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false); err != nil || links() != tc.want {
				t.Fatalf("links %d, %v after the daily re-link; want %d", links(), err, tc.want)
			}
		})
	}
}

// A re-link under new rules that cannot read a commit range keeps the
// version pending: the daily re-links read since activation again, until a
// read succeeds or FeaturePathTries of them failed.
func TestFeatureIndexRetriesNewRulesAfterAnUnreadableRange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readable int // the try after which the range can be read, 0 never
		tries    int // the try that records the version
	}{
		{"read on the second try", 1, 2},
		{"never read", 0, FeaturePathTries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := linktest.New(t)
			c := &clock{time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)}
			s := openStore(t, c)
			if _, err := s.Activate(ctx, linktest.Repository); err != nil {
				t.Fatal(err)
			}
			committed := time.Date(2026, 7, 1, 10, 30, 0, 0, time.UTC)
			missing := strings.Repeat("0", 40)
			pulls := []github.ListedPull{
				{Number: 1, State: "open", HeadSHA: f.Head, BaseSHA: f.Base, UpdatedAt: committed},
				{Number: 2, State: "open", HeadSHA: missing, BaseSHA: f.Base, UpdatedAt: committed},
			}
			if err := s.SavePulls(ctx, linktest.Repository, pulls, "", committed); err != nil {
				t.Fatal(err)
			}
			var recorded []PullCommit
			for _, sha := range f.Commits {
				recorded = append(recorded, PullCommit{SHA: sha, CommittedAt: committed})
			}
			for _, p := range pulls {
				if err := s.SetPullPaths(ctx, linktest.Repository, p.Number, p.HeadSHA, []string{"b.txt"}, recorded); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.SetLinkVersion(ctx, linktest.Repository, LinkVersion-1); err != nil {
				t.Fatal(err)
			}
			c.now = committed.Add(20 * 24 * time.Hour)
			w := &FeatureWorker{Store: s, Now: c.Now, Sessions: f.Store}
			state := func() PullSync {
				t.Helper()
				st, err := s.Activate(ctx, linktest.Repository)
				if err != nil {
					t.Fatal(err)
				}
				return st
			}
			for try := 1; ; try++ {
				report, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false)
				if err != nil || !report.Full || report.Commits == 0 {
					t.Fatalf("try %d: %+v, %v; want a full re-link since activation", try, report, err)
				}
				st := state()
				if try == tc.tries {
					if st.LinkVersion != LinkVersion || st.LinkFailures != 0 {
						t.Fatalf("try %d: %+v; want the version recorded", try, st)
					}
					break
				}
				if st.LinkVersion == LinkVersion || st.LinkFailures != try {
					t.Fatalf("try %d: %+v; want the version pending", try, st)
				}
				// Syncs before the next daily re-link do not read since activation.
				c.now = c.now.Add(time.Hour)
				if report, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false); err != nil || report.Full {
					t.Fatalf("try %d: %+v, %v; want no full re-link before the daily one", try, report, err)
				}
				if try == tc.readable {
					// Its objects arrive.
					if _, err := s.db.Exec(`UPDATE pull_request SET head_sha=?, paths_head_sha=? WHERE number=2`, f.Head, f.Head); err != nil {
						t.Fatal(err)
					}
				}
				c.now = c.now.Add(FeatureRelinkEvery)
			}
			// Recorded, the next daily re-link covers only the lookback.
			c.now = c.now.Add(FeatureRelinkEvery)
			if report, err := w.Index(ctx, linktest.Repository, f.Repo, nil, false); err != nil || !report.Full || report.Commits != 0 {
				t.Fatalf("%+v, %v; want a daily re-link of the lookback alone", report, err)
			}
		})
	}
}

// Failures under an earlier LinkVersion leave the current one its
// immediate re-link and every try.
func TestFeatureIndexRelinksAtOnceAfterFailuresUnderEarlierRules(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)})
	if _, err := s.Activate(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	// Two failed tries under the version before, then the rules changed again.
	if _, err := s.db.Exec(`UPDATE pull_sync SET link_version=?, link_failures=2, link_failed_version=? WHERE repository='o/r'`, LinkVersion-2, LinkVersion-1); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Activate(ctx, "o/r"); err != nil || st.LinkFailures != 0 {
		t.Fatalf("%+v, %v; want no failures under the current version", st, err)
	}
	if done, err := s.LinkVersionFailed(ctx, "o/r"); err != nil || done {
		t.Fatalf("%v, %v; want the first of FeaturePathTries", done, err)
	}
	if st, err := s.Activate(ctx, "o/r"); err != nil || st.LinkFailures != 1 {
		t.Fatalf("%+v, %v; want one failure", st, err)
	}
}

// A store from before link_version and its failures gets the columns.
func TestOpenAddsLinkVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decisions", "decisions.sqlite")
	s, err := Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"link_version", "link_failures", "link_failed_version"} {
		if _, err := s.db.Exec(`ALTER TABLE pull_sync DROP COLUMN ` + column); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s, err = Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if state, err := s.Activate(context.Background(), "o/r"); err != nil || state.LinkVersion != 0 || state.LinkFailures != 0 {
		t.Fatalf("state %+v, %v", state, err)
	}
}

// A store from before the change log's columns gets them, and their indexes.
func TestOpenAddsChangeLogColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "decisions", "decisions.sqlite")
	s, err := Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{`DROP TABLE feature_pull_pin`, `DROP TABLE feature_rejection`, `DROP INDEX feature_area_change_responds_to`, `DROP INDEX feature_area_change_unsure`, `DROP INDEX feature_area_change_pull`,
		`ALTER TABLE feature_area_change DROP COLUMN unsure`, `ALTER TABLE feature_area_change DROP COLUMN responds_to`,
		`ALTER TABLE feature DROP COLUMN pinned_json`,
		`INSERT INTO feature_area_change(id, repository, at, kind, actor) VALUES ('old', 'o/r', 1, 'pull_placed', 'model')`} {
		if _, err := s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s, err = Open(path, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var columns, indexes int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM pragma_table_info('feature') WHERE name='pinned_json' AND dflt_value='''[]''')
+ (SELECT count(*) FROM pragma_table_info('feature_area_change') WHERE name IN ('responds_to', 'unsure')),
(SELECT count(*) FROM sqlite_master WHERE name IN ('feature_area_change_responds_to', 'feature_area_change_unsure', 'feature_area_change_pull'))`).Scan(&columns, &indexes); err != nil || columns != 3 || indexes != 3 {
		t.Fatalf("columns %d, indexes %d, %v", columns, indexes, err)
	}
	// A record from before the checks is not unsure.
	if old, err := s.AreaChange(context.Background(), "old"); err != nil || old.Unsure {
		t.Fatalf("old record %+v, %v", old, err)
	}
	// The pin and rejection tables, on an old store and a new one.
	for _, store := range []*Store{s, openStore(t, &clock{t0})} {
		var tables int
		if err := store.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('feature_pull_pin', 'feature_rejection')`).Scan(&tables); err != nil || tables != 2 {
			t.Fatalf("tables %d, %v", tables, err)
		}
	}
}
