package opencodesession

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/opencodetranscript/opencodetest"
	"github.com/baum-ai/baum/sessions/session"
	"github.com/baum-ai/baum/sessions/sqliteread"
)

// The sessions of opencodetranscript/testdata/v2.sql.
const (
	fixSub    = "ses_da06b743cffeZR0L5QSn3ckatL"
	addMul    = "ses_da06b2f25ffey3Zlb3dNtRqNZ2"
	subagent  = "ses_da06ac4b4ffeHPAirm02os40tc"
	forkOfFix = "ses_da068057cffewC7SItLTzhg2oi"
)

func build(t *testing.T, path, id string) (*session.Graph, *Report) {
	t.Helper()
	store, err := opencodetranscript.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tree, err := store.Tree(id)
	if err != nil {
		t.Fatal(err)
	}
	graph, report, err := Build(tree)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Messages.Balanced() {
		t.Fatalf("messages unbalanced: %+v", report.Messages)
	}
	if err := session.Validate(graph); err != nil {
		t.Fatalf("invalid graph: %v", err)
	}
	return graph, report
}

func fixture(t *testing.T, fixtures ...string) string {
	t.Helper()
	return opencodetest.Fixture(t, t.TempDir(), "opencode.db", fixtures...)
}

// storeTokens are the token counts OpenCode keeps on the session's own row.
func storeTokens(t *testing.T, path, id string) (input, output, cacheRead, cacheWrite int64) {
	t.Helper()
	db, err := sqliteread.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	err = db.Scan("session_v2", func(row sqliteread.Row) error {
		if got, _ := row.Text("id"); got != id {
			return nil
		}
		value := func(column string) int64 { v, _ := row.Value(column); n, _ := v.(int64); return n }
		input, output = value("tokens_input"), value("tokens_output")+value("tokens_reasoning")
		cacheRead, cacheWrite = value("tokens_cache_read"), value("tokens_cache_write")
		return sqliteread.ErrStopScan
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func graphTokens(graph *session.Graph, sessionID string) (input, output, cacheRead, cacheWrite int64) {
	for _, m := range graph.ModelInvocations {
		if m.SessionID == sessionID {
			input, output = input+m.InputTokens, output+m.OutputTokens
			cacheRead, cacheWrite = cacheRead+m.CacheReadTokens, cacheWrite+m.CacheWriteTokens
		}
	}
	return
}

func TestTokensMatchOpenCodesOwnTotals(t *testing.T) {
	path := fixture(t, "v2.sql")
	for root, sessions := range map[string][]string{fixSub: {fixSub}, addMul: {addMul, subagent}, forkOfFix: {forkOfFix}} {
		graph, _ := build(t, path, root)
		for _, id := range sessions {
			var want, got [4]int64
			want[0], want[1], want[2], want[3] = storeTokens(t, path, id)
			got[0], got[1], got[2], got[3] = graphTokens(graph, SessionID(id))
			if got != want || want[0] == 0 {
				t.Errorf("session %s tokens = %v, OpenCode's own total %v", id, got, want)
			}
		}
	}
}

func TestBackgroundSubagentIsLinkedToItsCall(t *testing.T) {
	graph, report := build(t, fixture(t, "v2.sql"), addMul)
	if len(graph.Sessions) != 2 || len(report.Notes) != 0 {
		t.Fatalf("sessions = %d, notes = %v", len(graph.Sessions), report.Notes)
	}
	child := graph.Sessions[1]
	if child.ID != SessionID(subagent) || child.ParentSessionID == nil || *child.ParentSessionID != SessionID(addMul) {
		t.Fatalf("child = %+v", child)
	}
	var spawn session.ToolUse
	for _, use := range graph.ToolUses {
		if use.ID == *child.SpawnedByToolUseID {
			spawn = use
		}
	}
	// The first subagent call failed (an invalid model); the second started it.
	if spawn.Name != "subagent" || spawn.Verb != session.VerbSpawnSubagent || spawn.Status != session.StatusOK {
		t.Fatalf("spawning call = %+v", spawn)
	}

	origins := map[session.InputOrigin]int{}
	for _, input := range graph.UserInputs {
		if input.SessionID == SessionID(addMul) {
			origins[input.Origin]++
		}
		if input.SessionID == child.ID && (input.Origin != session.OriginAgent || input.Kind != session.KindPrompt) {
			t.Fatalf("the subagent's prompt is %s/%s", input.Kind, input.Origin)
		}
	}
	// Two prompts typed, and the subagent's report, which opened a turn.
	if origins[session.OriginHuman] != 2 || origins[session.OriginAgent] != 1 {
		t.Fatalf("inputs by origin = %v", origins)
	}
}

func TestToolsAreClassifiedAndResolved(t *testing.T) {
	graph, _ := build(t, fixture(t, "v2.sql"), addMul)
	verbs := map[string]session.ToolVerb{}
	var failedRead *session.ToolUse
	for i, use := range graph.ToolUses {
		verbs[use.Name] = use.Verb
		if use.Name == "read" && use.Status == session.StatusError {
			failedRead = &graph.ToolUses[i]
		}
	}
	want := map[string]session.ToolVerb{
		"read": session.VerbRead, "edit": session.VerbEdit, "shell": session.VerbExecute,
		"subagent": session.VerbSpawnSubagent, "execute": session.VerbOther,
	}
	for name, verb := range want {
		if verbs[name] != verb {
			t.Errorf("%s verb = %q, want %q", name, verbs[name], verb)
		}
	}
	if failedRead == nil {
		t.Fatal("no failed read")
	}
	for _, result := range graph.ToolResults {
		if result.ToolUseID == failedRead.ID && (result.ErrorText == nil || *result.ErrorText == "") {
			t.Fatalf("failed read result = %+v", result)
		}
	}
	// The commit's command is where commit linkage reads it.
	found := false
	for _, use := range graph.ToolUses {
		var input struct{ Command string }
		if use.Verb == session.VerbExecute && json.Unmarshal(use.Input, &input) == nil && input.Command == "git add calc.py test_calc.py && git commit -m 'Add mul'" {
			found = true
		}
	}
	if !found {
		t.Fatal("the commit command is not an execute call's command")
	}
}

func TestRelativeEditPathsResolveAgainstTheSessionDirectory(t *testing.T) {
	graph, _ := build(t, fixture(t, "v2.sql"), fixSub)
	edits := map[string]bool{}
	for _, touch := range graph.FileTouches {
		if touch.Kind == session.TouchEdit {
			edits[touch.Path] = true
		}
	}
	if !edits[filepath.Join("/repo", "calc.py")] || !edits[filepath.Join("/repo", "test_calc.py")] || len(edits) != 2 {
		t.Fatalf("edits = %v", edits)
	}
}

func TestForkLeavesOutTheMessagesItCopied(t *testing.T) {
	graph, report := build(t, fixture(t, "v2.sql"), forkOfFix)
	if report.Messages.Discarded["fork/copied_from_source"] != 8 || report.Messages.Discarded["context/fork_notice"] != 1 {
		t.Fatalf("discarded = %v", report.Messages.Discarded)
	}
	if len(graph.UserInputs) != 1 || len(graph.ToolUses) != 0 || len(graph.ModelInvocations) != 1 {
		t.Fatalf("fork graph: %d inputs, %d invocations, %d tools", len(graph.UserInputs), len(graph.ModelInvocations), len(graph.ToolUses))
	}
}

func TestV1SessionMapsStepByStep(t *testing.T) {
	graph, report := build(t, fixture(t, "v1.sql"), "ses_v1root")
	if len(graph.Sessions) != 2 || len(report.Notes) != 0 {
		t.Fatalf("sessions = %d, notes = %v", len(graph.Sessions), report.Notes)
	}
	input, output, cacheRead, cacheWrite := graphTokens(graph, SessionID("ses_v1root"))
	// Three steps: 100+200+50 in, (20+5)+30+10 out with reasoning.
	if input != 350 || output != 65 || cacheRead != 6000 || cacheWrite != 50 {
		t.Fatalf("tokens = %d %d %d %d", input, output, cacheRead, cacheWrite)
	}
	var root []session.ModelInvocation
	for _, m := range graph.ModelInvocations {
		if m.SessionID == SessionID("ses_v1root") {
			root = append(root, m)
		}
	}
	if len(root) != 3 || root[1].ParentModelInvocationID == nil || *root[1].ParentModelInvocationID != root[0].ID {
		t.Fatalf("root invocations = %+v", root)
	}
	statuses := map[string]session.ToolStatus{}
	for _, use := range graph.ToolUses {
		statuses[use.Name+":"+string(use.Verb)] = use.Status
	}
	if statuses["task:spawn_subagent"] != session.StatusOK || statuses["bash:execute"] != session.StatusOK || statuses["read:read"] != session.StatusOK {
		t.Fatalf("tools = %v", statuses)
	}
	if graph.UserInputs[0].Text != "Fix the parser and commit it" {
		t.Fatalf("prompt = %q", graph.UserInputs[0].Text)
	}
}

func TestUnlinkedSubagentIsLeftOutWithANote(t *testing.T) {
	store := opencodetest.New(t, t.TempDir())
	at := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	store.Session("ses_root", "", "/repo", at)
	store.User("ses_root", "Do it", at)
	store.Assistant("ses_root", at.Add(time.Second), "Done.")
	store.Session("ses_orphan", "ses_root", "/repo", at.Add(2*time.Second))
	store.User("ses_orphan", "Help", at.Add(2*time.Second))
	graph, report := build(t, store.Path, "ses_root")
	if len(graph.Sessions) != 1 || len(report.Notes) != 1 || report.Messages.Discarded["subagent/unlinked"] != 1 {
		t.Fatalf("sessions = %d, notes = %v, discarded = %v", len(graph.Sessions), report.Notes, report.Messages.Discarded)
	}
}
