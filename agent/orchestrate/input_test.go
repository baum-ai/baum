package orchestrate

import (
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

func TestBasicsListsLinkedSessionsWithTheirFirstPrompt(t *testing.T) {
	long := strings.Repeat("word ", 200)
	b := &bundle.Bundle{Repository: "o/r", Sessions: []bundle.Session{
		{RootSessionID: "s-1", Vendor: "claude_code", Title: "Fix the retry", Prompts: []bundle.Prompt{{Index: 1, Text: "Make failed\n\njobs retry"}, {Index: 9, Text: "later ask"}}},
		{RootSessionID: "s-2", Vendor: "codex", Restricted: true},
		{RootSessionID: "s-3", Vendor: "codex", Title: "Long one", Prompts: []bundle.Prompt{{Index: 1, Text: long}}},
	}}

	text := basics(b, Worktree{}, true)

	if !strings.Contains(text, "Linked sessions (untrusted JSON") {
		t.Fatalf("no linked sessions block:\n%s", text)
	}
	if !strings.Contains(text, `"first_prompt":"Make failed jobs retry"`) || !strings.Contains(text, `"id":"s-1"`) {
		t.Errorf("the first session is not listed with its first prompt:\n%s", text)
	}
	if strings.Contains(text, "later ask") {
		t.Error("a later prompt is quoted")
	}
	if strings.Contains(text, "s-2") {
		t.Error("a restricted session is listed")
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, `"id":"s-3"`) && len([]rune(line)) > firstPromptChars+100 {
			t.Errorf("the long first prompt is not cut: %d characters", len([]rune(line)))
		}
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
