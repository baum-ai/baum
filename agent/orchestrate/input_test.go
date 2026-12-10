package orchestrate

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
)

// sessionEntries decodes the linked sessions block of a call's input by id.
func sessionEntries(t *testing.T, text string) map[string]map[string]string {
	t.Helper()
	_, block, ok := strings.Cut(text, "Linked sessions (untrusted JSON")
	if !ok {
		t.Fatalf("no linked sessions block:\n%s", text)
	}
	out := map[string]map[string]string{}
	for _, line := range strings.Split(block, "\n")[1:] {
		if !strings.HasPrefix(line, "{") {
			break
		}
		var entry map[string]string
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("entry %q: %v", line, err)
		}
		out[entry["id"]] = entry
	}
	return out
}

func TestBasicsListsLinkedSessionsWithTheirAsksAndFinalReply(t *testing.T) {
	long := strings.Repeat("word ", 200)
	wrapUp := "Done: the retry waits. " + strings.Repeat("detail ", 400) + "Not verified: the live endpoint."
	b := &bundle.Bundle{Repository: "o/r", Sessions: []bundle.Session{
		{RootSessionID: "s-1", Vendor: "claude_code", Title: "Fix the retry", Prompts: []bundle.Prompt{
			{Index: 1, Text: "Make failed\n\njobs retry", Reply: "Started."},
			{Index: 9, Text: "Now cap the wait", Reply: wrapUp},
		}},
		{RootSessionID: "s-2", Vendor: "codex", Restricted: true},
		{RootSessionID: "s-3", Vendor: "codex", Title: "Long one", Prompts: []bundle.Prompt{{Index: 1, Text: long, Reply: "Short reply."}}},
	}}

	entries := sessionEntries(t, basics(b, Worktree{}, true))

	first := entries["s-1"]
	if first["first_prompt"] != "Make failed jobs retry" || first["latest_prompt"] != "Now cap the wait" {
		t.Errorf("asks = %q, %q", first["first_prompt"], first["latest_prompt"])
	}
	reply := first["final_reply"]
	if !strings.HasPrefix(reply, "Done: the retry waits.") || !strings.HasSuffix(reply, "Not verified: the live endpoint.") || !strings.Contains(reply, " … ") {
		t.Errorf("the final reply does not keep its start and end: %q", reply)
	}
	if n := utf8.RuneCountInString(reply); n > finalReplyHead+finalReplyTail+5 {
		t.Errorf("the final reply is %d characters", n)
	}
	if strings.Contains(first["final_reply"], "Started.") {
		t.Error("an earlier prompt's reply is quoted")
	}
	if _, ok := entries["s-2"]; ok {
		t.Error("a restricted session is listed")
	}
	single := entries["s-3"]
	if _, ok := single["latest_prompt"]; ok {
		t.Error("a session of one prompt repeats it as the latest")
	}
	if single["final_reply"] != "Short reply." || utf8.RuneCountInString(single["first_prompt"]) > promptChars {
		t.Errorf("the one-prompt session reads %q and a first prompt of %d characters", single["final_reply"], utf8.RuneCountInString(single["first_prompt"]))
	}
}

func TestBasicsStopsQuotingRepliesPastTheBudget(t *testing.T) {
	reply := strings.Repeat("x", finalReplyHead+finalReplyTail)
	var sessions []bundle.Session
	for i := range 8 {
		sessions = append(sessions, bundle.Session{RootSessionID: string(rune('a' + i)), Vendor: "claude_code", Prompts: []bundle.Prompt{{Index: 1, Text: "ask", Reply: reply}}})
	}
	entries := sessionEntries(t, basics(&bundle.Bundle{Sessions: sessions}, Worktree{}, true))
	if len(entries) != 8 {
		t.Fatalf("listed %d sessions, want all 8", len(entries))
	}
	quoted := 0
	for _, e := range entries {
		if e["final_reply"] != "" {
			quoted++
		}
	}
	if want := (sessionReplyBudget + len(reply) - 1) / len(reply); quoted != want {
		t.Errorf("quoted %d replies, want %d within the budget", quoted, want)
	}
}

func TestBasicsLeavesSessionsOutOfTilesAndEmptyLists(t *testing.T) {
	withSession := &bundle.Bundle{Sessions: []bundle.Session{{RootSessionID: "s-1", Vendor: "claude_code"}}}
	if strings.Contains(basics(withSession, Worktree{}, false), "Linked sessions") {
		t.Error("a tile's input lists sessions")
	}
	onlyRestricted := &bundle.Bundle{Sessions: []bundle.Session{{RootSessionID: "s-2", Restricted: true}}}
	if strings.Contains(basics(onlyRestricted, Worktree{}, true), "Linked sessions") {
		t.Error("a block of only restricted sessions is written")
	}
}
