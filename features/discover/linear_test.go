package discover

import (
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features"
)

func TestHistoryDigestShowsLinearIssuesAndTrimsThemFirstOfTheLines(t *testing.T) {
	pulls := []HistoryPullRequest{{Number: 1, Opened: time.Unix(0, 0), Merged: true, Title: "Export", Paths: []string{"a"}}}
	if HasLinear(pulls) || strings.Contains(string(HistoryDigest("acme/app", pulls)), "issues\":[") {
		t.Fatal("Linear context without any")
	}
	pulls[0].Issues = []features.Issue{{Key: "TEAM-1", Title: "CSV", Description: "left out", Project: "Exports"}}
	digest := string(HistoryDigest("acme/app", pulls))
	if !HasLinear(pulls) || !strings.Contains(digest, `"issues":[{"key":"TEAM-1","title":"CSV","project":"Exports"}]`) {
		t.Fatal(digest)
	}
	trimmed := string(HistoryDigestWithin("acme/app", pulls, len(digest)-10))
	if strings.Contains(trimmed, "TEAM-1") || !strings.Contains(trimmed, `"issues":1`) || !strings.Contains(trimmed, `"n":1`) {
		t.Fatal(trimmed)
	}
	if !strings.Contains(PublicLinearPrompt, features.LinearNote) || strings.Contains(PublicPrompt, "Linear") {
		t.Fatal("prompts")
	}
}
