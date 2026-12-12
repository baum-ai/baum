package decisionlog

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/agentsessions/session"

	"github.com/baum-ai/baum/decisions"
	"github.com/baum-ai/baum/internal/livesessions"
)

const (
	scopeRepo   = "acme/widgets"
	claudeScope = "5f0c2a1e-7b3d-4c8e-9a6f-0d1e2f3a4b5c"
	codexScope  = "019f1111-2222-7000-8000-333344445555"
)

// scopeGraph maps a fixture of testdata/scope, copied into a home of its own
// at the agent's store path, as the daemon would find it.
func scopeGraph(t *testing.T, agent, id, fixture, storePath string) *session.Graph {
	t.Helper()
	home := t.TempDir()
	if err := os.CopyFS(filepath.Join(home, storePath), os.DirFS(filepath.Join("testdata", "scope", fixture))); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(home, storePath))
	var path string
	for _, e := range entries {
		if !e.IsDir() {
			path = filepath.Join(home, storePath, e.Name())
		}
	}
	loc, err := livesessions.Locate(home, "", agent, id, path)
	if err != nil {
		t.Fatal(err)
	}
	g, err := loc.Graph()
	if err != nil || g == nil {
		t.Fatalf("graph: %v", err)
	}
	return g
}

// linkedRepository records that the feature log linked scopeRepo's commits.
func linkedRepository(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.Activate(context.Background(), scopeRepo); err != nil {
		t.Fatal(err)
	}
	execScope(t, s, `UPDATE pull_sync SET relinked_at=1 WHERE repository=?`, scopeRepo)
}

func execScope(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestScopeSignalsClaudeCodeWithSubagentAndStore(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	g := scopeGraph(t, livesessions.AgentClaudeCode, claudeScope, "claude", filepath.Join(".claude", "projects", "-work-widgets"))

	// The feature log linked two of the session's commits: one in the pull
	// request its subagent opened, one in a pull request another session
	// opened. Another session's commit stays out.
	linkedRepository(t, s)
	execScope(t, s, `INSERT INTO pull_request(repository,number,title,state,head_ref,head_sha,base_sha,created_at,updated_at) VALUES
(?,42,'Session scope signals','open','paul/wid-2318-session-scope-signals','h42','b',0,0),
(?,44,'Scoper for WID-2320','open','paul/scoper','h44','b',0,0)`, scopeRepo, scopeRepo)
	execScope(t, s, `INSERT INTO pull_commit(repository,number,sha,committed_at) VALUES (?,42,'c1',0),(?,44,'c2',0),(?,44,'c3',0)`, scopeRepo, scopeRepo, scopeRepo)
	execScope(t, s, `INSERT INTO session_commit(agent,session_id,repository,sha,method,confidence) VALUES
('claude-code',?,?,'c1','commit_ref',1),('claude-code',?,?,'c2','reflog',0.9),('codex','other',?,'c3','commit_ref',1)`,
		claudeScope, scopeRepo, claudeScope, scopeRepo, scopeRepo)
	if err := s.Save(ctx, Extraction{Meta: Meta{Agent: "claude-code", ID: claudeScope, Repository: scopeRepo, Fingerprint: "f"}, ContentHash: "h",
		Decisions: []decisions.Decision{{ID: "d1", Title: "No model", Summary: "Signals are read without a model.", Category: decisions.CategoryImplementation, Who: decisions.WhoHuman, Turns: []int{1}}}}); err != nil {
		t.Fatal(err)
	}

	got, err := s.ScopeSignals(ctx, "claude-code", claudeScope, scopeRepo, g)
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, p := range got.Prompts {
		prompts = append(prompts, p.Text)
	}
	if want := []string{
		"Implement WID-2318: collect each session's scope signals without a model.",
		"/review focus on the tests",
		"Also open one for the Codex fixture, as in WID-2320.",
	}; !reflect.DeepEqual(prompts, want) {
		t.Fatalf("prompts = %q", prompts)
	}
	if got.Prompts[0].At == nil || !got.Prompts[0].At.Equal(time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("first prompt at %v", got.Prompts[0].At)
	}
	if !reflect.DeepEqual(got.Branches, []string{"paul/wid-2318-session-scope-signals"}) {
		t.Fatalf("branches = %q", got.Branches)
	}
	// 42 was created by the subagent and holds a linked commit; 44 only
	// holds one; 7 was a failed `gh pr create` and is not the session's.
	wantPulls := []ScopePull{
		{Repository: scopeRepo, Number: 42, Title: "Session scope signals", State: "open", HeadRef: "paul/wid-2318-session-scope-signals", Created: true, LinkedCommits: 1},
		{Repository: scopeRepo, Number: 44, Title: "Scoper for WID-2320", State: "open", HeadRef: "paul/scoper", LinkedCommits: 1},
	}
	if !reflect.DeepEqual(got.PullRequests, wantPulls) {
		t.Fatalf("pulls = %+v", got.PullRequests)
	}
	if want := []ScopeCommit{{SHA: "c1", Method: "commit_ref", Confidence: 1}, {SHA: "c2", Method: "reflog", Confidence: 0.9}}; !reflect.DeepEqual(got.Commits, want) {
		t.Fatalf("commits = %+v", got.Commits)
	}
	if want := []ScopeIssueKey{{Key: "WID-2318", Sources: []string{"prompt", "branch", "pull_request"}}, {Key: "WID-2320", Sources: []string{"prompt", "pull_request"}}}; !reflect.DeepEqual(got.IssueKeys, want) {
		t.Fatalf("issue keys = %+v", got.IssueKeys)
	}
	if want := []ScopeDecision{{ID: "d1", Title: "No model", Summary: "Signals are read without a model."}}; !reflect.DeepEqual(got.Decisions, want) {
		t.Fatalf("decisions = %+v", got.Decisions)
	}
	if got.Missing != nil || got.Fingerprint == "" {
		t.Fatalf("missing = %v, fingerprint %q", got.Missing, got.Fingerprint)
	}

	// Read again unchanged, the fingerprint holds; a new linked commit moves it.
	again, _ := s.ScopeSignals(ctx, "claude-code", claudeScope, scopeRepo, g)
	if again.Fingerprint != got.Fingerprint {
		t.Fatal("fingerprint moved without a change")
	}
	// A merge is not a change of scope.
	execScope(t, s, `UPDATE pull_request SET state='merged' WHERE repository=? AND number=42`, scopeRepo)
	if merged, _ := s.ScopeSignals(ctx, "claude-code", claudeScope, scopeRepo, g); merged.Fingerprint != got.Fingerprint || merged.PullRequests[0].State != "merged" {
		t.Fatalf("after a merge: %+v", merged.PullRequests[0])
	}
	execScope(t, s, `INSERT INTO session_commit(agent,session_id,repository,sha,method,confidence) VALUES ('claude-code',?,?,'c3','reflog',0.9)`, claudeScope, scopeRepo)
	changed, _ := s.ScopeSignals(ctx, "claude-code", claudeScope, scopeRepo, g)
	if changed.Fingerprint == got.Fingerprint || changed.PullRequests[1].LinkedCommits != 2 {
		t.Fatalf("after a new commit: %+v", changed.PullRequests)
	}
	// A capture skipped after the extraction keeps its decisions, marked.
	if err := s.Skip(ctx, Meta{Agent: "claude-code", ID: claudeScope, Repository: scopeRepo}, ReasonTooLarge); err != nil {
		t.Fatal(err)
	}
	skipped, _ := s.ScopeSignals(ctx, "claude-code", claudeScope, scopeRepo, g)
	if len(skipped.Decisions) != 1 || skipped.Missing[SignalDecisions] != ReasonTooLarge {
		t.Fatalf("after a skip: %+v, missing %v", skipped.Decisions, skipped.Missing)
	}
}

func TestScopeSignalsCodexMarksUnlinkedAndUncapturedMissing(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	g := scopeGraph(t, livesessions.AgentCodex, codexScope, "codex", filepath.Join(".codex", "sessions", "2026", "11", "27"))
	if _, err := s.Activate(ctx, scopeRepo); err != nil {
		t.Fatal(err)
	}

	got, err := s.ScopeSignals(ctx, "codex", codexScope, scopeRepo, g)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Prompts) != 1 || got.Prompts[0].Text != "Fix the retry backoff and open a PR." {
		t.Fatalf("prompts = %+v", got.Prompts)
	}
	if !reflect.DeepEqual(got.Branches, []string{"fix/wid-77-retry-backoff"}) {
		t.Fatalf("branches = %q", got.Branches)
	}
	// 46 was opened by a command that yielded; its poll reported the URL.
	if want := []ScopePull{{Repository: scopeRepo, Number: 43, Created: true}, {Repository: scopeRepo, Number: 46, Created: true}}; !reflect.DeepEqual(got.PullRequests, want) {
		t.Fatalf("pulls = %+v", got.PullRequests)
	}
	if want := []ScopeIssueKey{{Key: "WID-77", Sources: []string{"branch"}}}; !reflect.DeepEqual(got.IssueKeys, want) {
		t.Fatalf("issue keys = %+v", got.IssueKeys)
	}
	// The feature log activated the repository but never finished linking it,
	// and no capture ran:
	// missing, not empty.
	// The created pull request is kept; the linked ones are unknown.
	if want := map[string]string{SignalCommits: MissingNotLinked, SignalPullRequests: MissingNotLinked, SignalDecisions: MissingNotCaptured}; !reflect.DeepEqual(got.Missing, want) {
		t.Fatalf("missing = %v", got.Missing)
	}
	encoded, _ := json.Marshal(got)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &fields)
	if string(fields["commits"]) != "null" || string(fields["decisions"]) != "null" {
		t.Fatalf("missing signals encode as %s and %s", fields["commits"], fields["decisions"])
	}

	// A capture skipped before any extraction names its reason; linked with
	// no commits is empty.
	linkedRepository(t, s)
	if err := s.Skip(ctx, Meta{Agent: "codex", ID: codexScope, Repository: scopeRepo}, ReasonTooLarge); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ScopeSignals(ctx, "codex", codexScope, scopeRepo, g)
	if want := map[string]string{SignalDecisions: ReasonTooLarge}; !reflect.DeepEqual(got.Missing, want) || got.Commits == nil || len(got.Commits) != 0 {
		t.Fatalf("missing = %v, commits %v", got.Missing, got.Commits)
	}
}

// A Cursor session, as its mapper writes one: terminal commands under
// run_terminal_cmd, and no branch recorded.
func TestScopeSignalsCursorWithoutBranch(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	out := "https://github.com/Acme/Widgets/pull/45\n"
	g := &session.Graph{
		Sessions:   []session.Session{{ID: "cur1", Outcome: session.OutcomeUnknown}},
		UserInputs: []session.UserInput{{ID: "i1", SessionID: "cur1", Text: "Ship WID-9 and open the PR, keeping UTF-8 and SHA-256", Kind: session.KindPrompt, Origin: session.OriginHuman}},
		ToolUses: []session.ToolUse{{ID: "t1", SessionID: "cur1", UserInputID: "i1", Name: "run_terminal_cmd", Verb: session.VerbExecute,
			Input: json.RawMessage(`{"command":"gh pr create --fill"}`), Status: session.StatusOK}},
		ToolResults: []session.ToolResult{{ID: "r1", ToolUseID: "t1", SessionID: "cur1", UserInputID: "i1", Status: session.StatusOK, OutputText: &out}},
	}
	// The repository's pull requests use WID keys, so the prompt's WID-9
	// counts; UTF-8 and SHA-256 do not.
	execScope(t, s, `INSERT INTO pull_request(repository,number,title,state,head_ref,head_sha,base_sha,created_at,updated_at) VALUES
(?,3,'Older work','merged','paul/wid-3-older','h3','b',0,0)`, scopeRepo)
	got, err := s.ScopeSignals(ctx, "cursor", "cur1", scopeRepo, g)
	if err != nil {
		t.Fatal(err)
	}
	if want := []ScopePull{{Repository: scopeRepo, Number: 45, Created: true}}; !reflect.DeepEqual(got.PullRequests, want) {
		t.Fatalf("pulls = %+v", got.PullRequests)
	}
	if got.Branches != nil || got.Missing[SignalBranches] != MissingNotRecorded {
		t.Fatalf("branches %v, missing %v", got.Branches, got.Missing)
	}
	if len(got.IssueKeys) != 1 || got.IssueKeys[0].Key != "WID-9" {
		t.Fatalf("issue keys = %+v", got.IssueKeys)
	}
}

func TestScopeSignalsWithoutTranscript(t *testing.T) {
	s := openStore(t, &clock{t0})
	got, err := s.ScopeSignals(context.Background(), "claude-code", "gone", scopeRepo, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{SignalPrompts: MissingTranscript, SignalBranches: MissingTranscript, SignalPullRequests: MissingTranscript,
		SignalCommits: MissingNotLinked, SignalDecisions: MissingNotCaptured}
	if !reflect.DeepEqual(got.Missing, want) || got.Prompts != nil || got.PullRequests != nil || len(got.IssueKeys) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestBranchKeysReadLinearBranchesOnly(t *testing.T) {
	for branch, want := range map[string][]string{
		"paul/wid-2318-session-scope-signals":              {"WID-2318"},
		"WID-12-fix":                                       {"WID-12"},
		"dependabot/github_actions/actions/setup-go-7.1.0": nil,
		"fix-utf-8":                   nil,
		"daniel/wid-2056-review-tabs": {"WID-2056"},
	} {
		var got []string
		for _, k := range scopeIssueKeys(ScopeSignals{Branches: []string{branch}}, nil) {
			got = append(got, k.Key)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", branch, got, want)
		}
	}
}

func TestFailedExitReadsEachAgentsFailure(t *testing.T) {
	for _, out := range []string{
		"Process exited with code 1\nOutput:\nhttps://github.com/o/r/pull/1",
		`{"exitCode": 1, "output": "https://github.com/o/r/pull/1"}`,
		`{\"exit_code\":1}`,
		"Exit code: 1\nhttps://github.com/o/r/pull/1",
		"a pull request for branch \"x\" into branch \"main\" already exists:\nhttps://github.com/o/r/pull/1",
	} {
		if !failedExit.MatchString(out) {
			t.Errorf("not read as failed: %q", out)
		}
	}
	if failedExit.MatchString("Process exited with code 0\nhttps://github.com/o/r/pull/1") {
		t.Error("a success read as failed")
	}
}

func TestScopeSignalsPromptKeysNeedAKnownPrefix(t *testing.T) {
	sig := ScopeSignals{Prompts: []ScopePrompt{{Text: "Fix UTF-8 for WID-4 per CVE-2024-1, see OPS-9"}}, Branches: []string{"paul/ops-2-x"}}
	var got []string
	for _, k := range scopeIssueKeys(sig, []string{"WID"}) {
		got = append(got, k.Key)
	}
	if want := []string{"WID-4", "OPS-9", "OPS-2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %v", got)
	}
}

func TestScopeSignalsDropTheDefaultBranch(t *testing.T) {
	ctx := context.Background()
	s := openStore(t, &clock{t0})
	execScope(t, s, `INSERT INTO pull_request(repository,number,title,state,head_ref,head_sha,base_sha,default_branch,created_at,updated_at) VALUES
(?,1,'x','open','feature','h','b','trunk',0,0)`, scopeRepo)
	trunk := "trunk"
	g := &session.Graph{Sessions: []session.Session{{ID: "s", GitBranch: &trunk, Outcome: session.OutcomeUnknown}}}
	got, err := s.ScopeSignals(ctx, "claude-code", "s", scopeRepo, g)
	if err != nil || got.Branches == nil || len(got.Branches) != 0 || got.Missing[SignalBranches] != "" {
		t.Fatalf("branches %v, missing %v, %v", got.Branches, got.Missing, err)
	}
}

// Prompts are the person's, as decision capture reads them: no compaction
// summary, notification or bash-mode input.
func TestScopePromptsLeaveOutWhatNobodyTyped(t *testing.T) {
	in := func(id, text string, meta string) session.UserInput {
		return session.UserInput{ID: id, SessionID: "s", Text: text, Kind: session.KindPrompt, Origin: session.OriginHuman, Metadata: json.RawMessage(meta)}
	}
	g := &session.Graph{
		Sessions: []session.Session{{ID: "s", Outcome: session.OutcomeUnknown}},
		UserInputs: []session.UserInput{
			in("1", "Add retries", ""),
			in("2", "This session is being continued from a previous conversation that ran out of context. Summary: ...", ""),
			in("3", "<task-notification>done</task-notification>", `{"isMeta":true}`),
			in("4", "<bash-input>ls</bash-input>", ""),
			in("4b", "<agent-message from=\"a1\">\n[Subagent hand-back] The report follows: done</agent-message>", ""),
			in("4c", "<cross-session-message from=\"s2\">\nMerged, carry on.</cross-session-message>", ""),
			in("5", "Now the docs", ""),
		},
	}
	var got []string
	for _, p := range scopePrompts(g) {
		got = append(got, p.Text)
	}
	if want := []string{"Add retries", "Now the docs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts = %q", got)
	}
}

func TestCreatedPullsReadsRealCommandForms(t *testing.T) {
	for name, command := range map[string]string{
		"heredoc":          "cat > body.md <<'EOF'\nWhy\nEOF\ngh pr create --body-file body.md",
		"variable":         "G=/opt/gh/bin/gh; $G pr create --fill",
		"path":             "/opt/gh/bin/gh pr create --fill",
		"quoted":           `"$GH" pr create --fill`,
		"under a variable": "$S/gh-dl/bin/gh pr create --fill",
	} {
		input, _ := json.Marshal(map[string]string{"command": command})
		out := "https://github.com/acme/widgets/pull/50\n"
		g := &session.Graph{
			ToolUses:    []session.ToolUse{{ID: "t", SessionID: "s", Name: "Bash", Verb: session.VerbExecute, Input: input}},
			ToolResults: []session.ToolResult{{ToolUseID: "t", Status: session.StatusOK, OutputText: &out}},
		}
		if pulls := createdPulls(g); len(pulls) != 1 || pulls[0].Number != 50 {
			t.Errorf("%s: %+v", name, pulls)
		}
	}
	// Only mentioned, in a quoted argument or another gh command's body: the
	// output's pull request URL is not one it created.
	for name, command := range map[string]string{
		"quoted":  "git log -G 'gh pr create --attach' --oneline -p",
		"pr edit": `gh pr edit 50 --body "Run gh pr create with --attach"`,
		"heredoc": "cat > notes.md <<'EOF'\ngh pr create --fill\nEOF\ncat notes.md",
	} {
		input, _ := json.Marshal(map[string]string{"command": command})
		out := "https://github.com/acme/widgets/pull/50\n"
		g := &session.Graph{
			ToolUses:    []session.ToolUse{{ID: "t", SessionID: "s", Name: "Bash", Verb: session.VerbExecute, Input: input}},
			ToolResults: []session.ToolResult{{ToolUseID: "t", Status: session.StatusOK, OutputText: &out}},
		}
		if pulls := createdPulls(g); len(pulls) != 0 {
			t.Errorf("%s: %+v", name, pulls)
		}
	}
}

// Titles name keys as loosely as prompts (UTF-8, SHA-256, GPT-6): a key only
// titles or prompts name is kept when a branch, the session's, its pull
// requests' or the repository's, uses its prefix.
func TestScopeSignalsTitleKeysNeedAKnownPrefix(t *testing.T) {
	keys := func(sig ScopeSignals, prefixes ...string) []string {
		var got []string
		for _, k := range scopeIssueKeys(sig, prefixes) {
			got = append(got, k.Key)
		}
		return got
	}
	titled := ScopeSignals{PullRequests: []ScopePull{{Number: 1, Title: "Decode UTF-8 paths and SHA-256 digests for WID-3", HeadRef: "paul/decode"}}}
	if got := keys(titled); got != nil {
		t.Fatalf("no known prefix: %v", got)
	}
	// The repository's branches use WID: the title's WID-3 is kept.
	if got, want := keys(titled, "WID"), []string{"WID-3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %v", got)
	}
	// A new repository: the pull request's own branch names WID-4, so the
	// title's WID-3 shares its prefix and stays; GPT-6 does not.
	titled.PullRequests = append(titled.PullRequests, ScopePull{Number: 2, Title: "GPT-6 support", HeadRef: "paul/wid-4-models"})
	if got, want := keys(titled), []string{"WID-3", "WID-4"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %v", got)
	}
}

// The repository's prefixes are read whatever the spelling of its name, as
// the feature log activated it.
func TestIssuePrefixesIgnoreTheRepositorysCase(t *testing.T) {
	s := openStore(t, &clock{t0})
	if _, err := s.Activate(context.Background(), scopeRepo); err != nil {
		t.Fatal(err)
	}
	execScope(t, s, `INSERT INTO pull_request(repository,number,title,state,head_ref,head_sha,base_sha,created_at,updated_at) VALUES
(?,3,'Older work','merged','paul/wid-3-older','h3','b',0,0)`, scopeRepo)
	got, err := s.issuePrefixes(context.Background(), strings.ToUpper(scopeRepo))
	if err != nil || !reflect.DeepEqual(got, []string{"WID"}) {
		t.Fatalf("prefixes = %v, %v", got, err)
	}
}
