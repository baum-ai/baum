package uiserver_test

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// seedUnits gives the browser fixture review units for the pull request
// page's "Part of" strip and the unit page: acme/demo#7 is in one unit, #12
// in two and #10 in none. The first unit also holds #3 (merged, known only to
// the decision log), the live-e2e session and Linear issues: DEMO-42, which
// Linear reads, DEMO-99, which it cannot, and DEMO-41, which #3's branch
// names. No unit holds two pull requests one list shows (#12 is only in
// saved history), so the lists keep their rows: tests that show a unit's row
// add one (e2e/units.spec.ts). A sprint unit of #3 and #7, which the chooser
// did not choose over the first unit, is that unit's other grouping ("Also
// grouped as"); the second unit is new since that choice, so it is chosen.
func seedUnits(groups *reviewgroups.Store, decided *decisionlog.Store) error {
	ctx := context.Background()
	merged := time.Now().Add(-48 * time.Hour)
	if err := decided.SavePulls(ctx, "acme/demo", []github.ListedPull{{Number: 3, Title: "Extract the review header", State: "closed",
		HeadRef: "sam/demo-41-review-header", HeadSHA: "3333333", BaseRef: "main", BaseSHA: "0000000",
		CreatedAt: merged.Add(-time.Hour), UpdatedAt: merged, MergedAt: &merged, ClosedAt: &merged}}, "", time.Time{}); err != nil {
		return err
	}
	pull := func(number int, method string, confidence float64, reason string) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(number), Method: method, Confidence: confidence, Reason: reason}
	}
	session := func(id, reason string) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.SessionRef(id), Method: decisionlog.MethodRootSession, Confidence: 1, Reason: reason}
	}
	issue := func(key string) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: key}, Method: decisionlog.MethodSessionNamed, Confidence: 0.9,
			Reason: "Named in the prompts and branch of session live-e2e."}
	}
	viewer := reviewgroups.Unit{Kind: reviewgroups.KindFeature, Title: "Reuse the hosted review viewer",
		Intent:  "Serve saved reviews with the hosted review viewer, so the local and hosted pages stay in step.",
		Reasons: []string{"Sessions joined through the pull requests they share: #7 (live-e2e)."},
		Members: []reviewgroups.Member{
			pull(3, decisionlog.MethodPullCreated, 1, "Opened by session live-e2e."),
			pull(7, decisionlog.MethodPullCreated, 1, "Opened by session live-e2e."),
			pull(12, "commit_ref", 0.95, "Holds commits made by session live-e2e (2)."),
			session("live-e2e", "The root session that opened #3 and #7 and made commits in #12."),
			issue("DEMO-42"), issue("DEMO-99"),
		}}
	saved, err := groups.ReplaceUnits(ctx, "acme/demo", "session", []reviewgroups.Unit{viewer})
	if err != nil {
		return err
	}
	if _, err := groups.ReplaceUnits(ctx, "acme/demo", "time_window", []reviewgroups.Unit{{Kind: reviewgroups.KindFeature, Title: "Sprint 48",
		Intent: "The work of sprint 48.", Reasons: []string{"Pull requests open or merged in sprint 48."},
		Members: []reviewgroups.Member{
			pull(3, decisionlog.MethodMergedInWindow, 1, "Merged in sprint 48."),
			pull(7, decisionlog.MethodOpenInWindow, 0.8, "Open in sprint 48."),
		}}}); err != nil {
		return err
	}
	if _, err := groups.ChooseUnits(ctx, "acme/demo", map[int]bool{7: true}); err != nil {
		return err
	}
	viewer.ID = saved[0].ID
	_, err = groups.ReplaceUnits(ctx, "acme/demo", "session", []reviewgroups.Unit{
		viewer,
		{Kind: reviewgroups.KindFix, Title: "Keep the review head readable when narrow",
			Intent:  "Stop the review page's head from wrapping into the rail on narrow windows.",
			Reasons: []string{"Session needs-e2e and the pull requests it opened or made commits in."},
			Members: []reviewgroups.Member{
				pull(3, "commit_ref", 0.95, "Holds commits made by session needs-e2e (1)."),
				pull(12, decisionlog.MethodPullCreated, 1, "Opened by session needs-e2e."),
				session("needs-e2e", "The root session that opened #12 and made commits in #3."),
			}},
	})
	return err
}

// fixtureUnitFacts reads the decision log's pull requests and names the
// fixture's sessions, whose scopes were never extracted.
func fixtureUnitFacts(decided *decisionlog.Store) func(context.Context, string, []int, []string, []string) (reviewgroups.MemberFacts, error) {
	return func(ctx context.Context, repository string, pulls []int, sessions, commits []string) (reviewgroups.MemberFacts, error) {
		facts, err := decided.UnitFacts(ctx, repository, pulls, sessions, commits)
		facts.Sessions["live-e2e"] = reviewgroups.SessionFacts{Agent: "claude-code", Title: "Reuse the hosted PR page"}
		facts.Sessions["needs-e2e"] = reviewgroups.SessionFacts{Agent: "claude-code", Title: "Narrow review head"}
		return facts, err
	}
}

// fixtureLinearRead holds the keys fixtureUnitIssues read, as the provider's
// cache does: DEMO-41 found, any other key not found.
var fixtureLinearRead sync.Map

// fixtureCachedIssues has read DEMO-42 lately, and what fixtureUnitIssues
// read since, so DEMO-41 and DEMO-99 are read when their unit is drawn.
func fixtureCachedIssues(keys []string) (map[string]integrations.Issue, []string) {
	found := map[string]integrations.Issue{}
	var unread []string
	for _, key := range keys {
		_, read := fixtureLinearRead.Load(key)
		switch {
		case key == "DEMO-42" || read && fixtureLinearIssues[key].Key != "":
			found[key] = fixtureLinearIssues[key]
		case !read:
			unread = append(unread, key)
		}
	}
	return found, unread
}

// fixtureLinearIssues are the issues the fixture's Linear knows.
var fixtureLinearIssues = map[string]integrations.Issue{
	"DEMO-41": {Key: "DEMO-41", Title: "Extract the review header", State: "Done", URL: "https://linear.app/acme/issue/DEMO-41"},
	"DEMO-42": {Key: "DEMO-42", Title: "Improve review navigation", State: "In progress", URL: fixtureIssueURL},
}

// fixtureUnitIssues reads DEMO-41 and DEMO-42, as a connected Linear would;
// no request fails.
func fixtureUnitIssues(_ context.Context, keys []string) (map[string]integrations.Issue, []string) {
	out := map[string]integrations.Issue{}
	for _, key := range keys {
		fixtureLinearRead.Store(key, true)
		if issue, ok := fixtureLinearIssues[key]; ok {
			out[key] = issue
		}
	}
	return out, nil
}

// approvalUnitTitle names the fixture's unit for approving through the real
// handler (e2e/units.spec.ts): it holds #9, open and reviewed at its head,
// #41, merged and known only to the decision log, and #40, reviewed but
// known nowhere. #9 is the only one the lists show, so they keep their rows.
const approvalUnitTitle = "Approve the fork's change"

func seedApprovalUnit(groups *reviewgroups.Store, decided *decisionlog.Store, versions *store.Store, head string) error {
	ctx := context.Background()
	merged := time.Now().Add(-72 * time.Hour)
	if err := decided.SavePulls(ctx, "acme/demo", []github.ListedPull{{Number: 41, Title: "Name the fork's remote", State: "closed",
		HeadRef: "sam/fork-remote", HeadSHA: "4141414", BaseRef: "main", BaseSHA: "0000000",
		CreatedAt: merged.Add(-time.Hour), UpdatedAt: merged, MergedAt: &merged, ClosedAt: &merged}}, "", time.Time{}); err != nil {
		return err
	}
	pull := func(number int) reviewgroups.Member {
		return reviewgroups.Member{Ref: reviewgroups.PullRequestRef(number), Method: "issue_named", Confidence: 1, Reason: "Names DEMO-77."}
	}
	units, err := groups.ReplaceUnits(ctx, "acme/demo", "linear_issue", []reviewgroups.Unit{{Kind: reviewgroups.KindFeature,
		Title: approvalUnitTitle, Intent: "Let a fork's pull request be reviewed and approved.", Reasons: []string{"Pull requests naming DEMO-77."},
		Members: []reviewgroups.Member{pull(9), pull(41), pull(40)}}})
	if err != nil {
		return err
	}
	// The unit's review is the fixture's review of #7, covering the members.
	latest, err := versions.Latest(ctx, store.Key{Repository: "acme/demo", Number: 7})
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(latest.Document, &doc); err != nil {
		return err
	}
	review := doc["review"].(map[string]any)
	review["version"], review["previous_version"] = 1, nil
	doc["stack"] = map[string]any{"title": approvalUnitTitle, "members": []reviewgroups.ReviewedMember{
		{Number: 9, HeadSHA: head, ReviewVersion: 1}, {Number: 41, HeadSHA: "4141414", ReviewVersion: 1}, {Number: 40, HeadSHA: "4040404", ReviewVersion: 1}}}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return groups.Put(ctx, units[0].ID, 0, store.Version{Metadata: store.Metadata{Version: 1, Head: head,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339), Backend: "claude", Model: "claude-sonnet-4-5"}, Document: raw})
}
