package reviewgroups

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/reviewindex"
)

func TestUnitsAPIDescribesThePullRequestsUnits(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	pull := func(n int, method string, confidence float64, reason string) Member {
		return Member{Ref: PullRequestRef(n), Method: method, Confidence: confidence, Reason: reason}
	}
	if _, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{
		{Kind: KindFeature, Title: "Viewer", Intent: "Reuse the viewer.", Reasons: []string{"one session"}, Members: []Member{
			pull(7, "pr_created", 1, "Opened by session s1."),
			pull(3, "pr_created", 1, "Opened by session s1."),
			{Ref: SessionRef("s1"), Method: "root_session", Confidence: 1, Reason: "The root session."},
			{Ref: Ref{Type: MemberLinearIssue, ID: "DEMO-42"}, Method: "prompt", Confidence: 0.9, Reason: "Named."},
			{Ref: Ref{Type: MemberLinearIssue, ID: "DEMO-99"}, Method: "prompt", Confidence: 0.9, Reason: "Named."},
		}},
		{Kind: KindFix, Title: "Other", Intent: "Fix it.", Members: []Member{pull(9, "commit_ref", 0.95, "Commits.")}},
	}); err != nil {
		t.Fatal(err)
	}
	s.Facts = func(_ context.Context, repository string, pulls []int, sessions, _ []string) (MemberFacts, error) {
		// The lookup reads the states alone first (Unit.isUnit).
		if repository != "acme/demo" || !reflect.DeepEqual(pulls, []int{3, 7}) || sessions != nil && !reflect.DeepEqual(sessions, []string{"s1"}) {
			t.Errorf("facts asked for %s %v %v", repository, pulls, sessions)
		}
		return MemberFacts{Pulls: map[int]PullFacts{3: {Title: "Extract the header", State: "merged", IssueKeys: []string{"DEMO-41", "UTF-8"}}},
			Sessions: map[string]SessionFacts{"s1": {Agent: "claude-code", Title: "Reuse"}}}, nil
	}
	api := &UnitsAPI{Store: s,
		Index: func(context.Context) (reviewindex.Snapshot, error) {
			return reviewindex.Snapshot{Entries: []reviewindex.Entry{
				{PullRequest: discovery.PullRequest{Repository: "acme/demo", Number: 7, Title: "Reuse the PR page", State: "OPEN", URL: "https://github.com/acme/demo/pull/7"}},
			}}, nil
		},
		// DEMO-42 was read lately, Linear did not find UTF-8, and DEMO-99 and
		// DEMO-41 were not read lately.
		Cached: func(keys []string) (map[string]integrations.Issue, []string) {
			if !reflect.DeepEqual(keys, []string{"DEMO-42", "DEMO-99", "DEMO-41", "UTF-8"}) {
				t.Errorf("cached issues asked for %v", keys)
			}
			return map[string]integrations.Issue{
				"DEMO-42": {Key: "DEMO-42", Title: "Navigation", State: "In progress", URL: "https://linear.app/acme/issue/DEMO-42"},
			}, []string{"DEMO-99", "DEMO-41"}
		},
		// The request for DEMO-99 failed.
		Issues: func(_ context.Context, keys []string) (map[string]integrations.Issue, []string) {
			if !reflect.DeepEqual(keys, []string{"DEMO-99", "DEMO-41"}) {
				t.Errorf("issues read for %v", keys)
			}
			return map[string]integrations.Issue{"DEMO-41": {Key: "DEMO-41", Title: "Header", State: "Done", URL: "https://linear.app/acme/issue/DEMO-41"}}, []string{"DEMO-99"}
		}}
	get := func(query string) (int, map[string][]UnitView) {
		rec := httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units?"+query, nil))
		var body map[string][]UnitView
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	code, body := get("repository=Acme/Demo&pr=7")
	if code != http.StatusOK || len(body["units"]) != 1 {
		t.Fatalf("units of #7: %d %+v", code, body)
	}
	u := body["units"][0]
	if u.Title != "Viewer" || u.Intent != "Reuse the viewer." || u.Kind != KindFeature || !reflect.DeepEqual(u.Reasons, []string{"one session"}) {
		t.Errorf("unit = %+v", u)
	}
	wantPulls := []UnitPullRequest{
		{Number: 3, Title: "Extract the header", State: "merged", URL: "https://github.com/acme/demo/pull/3", Why: Why{"pr_created", 1, "Opened by session s1."}},
		{Number: 7, Title: "Reuse the PR page", State: "open", URL: "https://github.com/acme/demo/pull/7", ReviewPage: true, Why: Why{"pr_created", 1, "Opened by session s1."}},
	}
	if !reflect.DeepEqual(u.PullRequests, wantPulls) {
		t.Errorf("pull requests = %+v", u.PullRequests)
	}
	wantIssues := []UnitIssue{
		{Key: "DEMO-42", Title: "Navigation", State: "In progress", URL: "https://linear.app/acme/issue/DEMO-42", Why: Why{"prompt", 0.9, "Named."}},
		{Key: "DEMO-99", Pending: true, Why: Why{"prompt", 0.9, "Named."}},
		{Key: "DEMO-41", Pending: true, Why: Why{"named_by", 0.9, "Named by the branch or title of #3."}},
	}
	if !reflect.DeepEqual(u.Issues, wantIssues) {
		t.Errorf("issues = %+v", u.Issues)
	}
	if want := []UnitSession{{ID: "s1", Agent: "claude-code", Title: "Reuse", Why: Why{"root_session", 1, "The root session."}}}; !reflect.DeepEqual(u.Sessions, want) {
		t.Errorf("sessions = %+v", u.Sessions)
	}

	if code, body := get("repository=acme/demo&pr=10"); code != http.StatusOK || body["units"] == nil || len(body["units"]) != 0 {
		t.Errorf("units of #10: %d %+v", code, body)
	}
	// #9's unit holds one pull request: no unit.
	if code, body := get("repository=acme/demo&pr=9"); code != http.StatusOK || len(body["units"]) != 0 {
		t.Errorf("units of #9: %d %+v", code, body)
	}
	if code, _ := get("repository=acme/demo"); code != http.StatusBadRequest {
		t.Errorf("no pr: %d", code)
	}

	// The page reads the pending issues from Linear. The request for DEMO-99
	// failed: it is unread, for the page to retry.
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/units/issues", strings.NewReader(`{"keys":["DEMO-99","DEMO-41"]}`)))
	var read struct {
		Issues map[string]integrations.Issue `json:"issues"`
		Unread []string                      `json:"unread"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &read); err != nil || rec.Code != http.StatusOK || len(read.Issues) != 1 || read.Issues["DEMO-41"].Title != "Header" || !reflect.DeepEqual(read.Unread, []string{"DEMO-99"}) {
		t.Errorf("issues read: %d %s", rec.Code, rec.Body)
	}

	// Without Linear connected nothing is read and nothing failed: a title
	// naming UTF-8 lists no issue and no error.
	api.Issues = func(context.Context, []string) (map[string]integrations.Issue, []string) { return nil, nil }
	rec = httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/units/issues", strings.NewReader(`{"keys":["UTF-8"]}`)))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"issues":{},"unread":[]}` {
		t.Errorf("not connected: %d %s", rec.Code, rec.Body)
	}
}

// GET /api/units/{id} answers one unit as its page shows it; an unknown ID
// is not found.
func TestUnitsAPIDescribesOneUnit(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	saved, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Kind: KindFix, Title: "Retry", Intent: "Retry failed uploads.", Members: []Member{
		{Ref: PullRequestRef(4), Method: "pr_created", Confidence: 1, Reason: "Opened by the session."},
		{Ref: PullRequestRef(8), Method: "pr_created", Confidence: 1, Reason: "Opened by the session."},
		{Ref: SessionRef("s2"), Method: "root_session", Confidence: 1, Reason: "The root session."},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	api := (&UnitsAPI{Store: s}).Handler()
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+saved[0].ID, nil))
	var body struct {
		Unit UnitView `json:"unit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("unit %d %s", rec.Code, rec.Body)
	}
	if u := body.Unit; u.ID != saved[0].ID || u.Title != "Retry" || u.Kind != KindFix || len(u.PullRequests) != 2 || u.PullRequests[0].Number != 4 ||
		u.PullRequests[0].URL != "https://github.com/acme/demo/pull/4" || len(u.Sessions) != 1 || u.Sessions[0].Reason != "The root session." {
		t.Errorf("unit = %+v", u)
	}
	if strings.Contains(rec.Body.String(), `"alternatives"`) {
		t.Errorf("a unit without alternatives lists some: %s", rec.Body)
	}
	// Another scoper's unit of #4, not chosen, is listed with why.
	other, err := s.ReplaceUnits(ctx, "acme/demo", "time_window", []Unit{{Title: "Week 12", Members: []Member{{Ref: PullRequestRef(4)}, {Ref: PullRequestRef(5)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", map[int]bool{4: true, 5: true, 8: true}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+saved[0].ID, nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("unit %d %s", rec.Code, rec.Body)
	}
	if alts := body.Unit.Alternatives; len(alts) != 1 || alts[0].ID != other[0].ID || alts[0].Scoper != "time_window" || alts[0].Title != "Week 12" ||
		len(alts[0].PullRequests) != 2 || alts[0].Choice != `"Retry" (agent session) was chosen over it. A sprint wins nothing by size over work a firmer unit holds.` || !alts[0].ChosenOver ||
		alts[0].ChosenWhy != "A sprint wins nothing by size over work a firmer unit holds." || len(alts[0].Alternatives) != 0 {
		t.Errorf("alternatives = %+v", alts)
	}
	// Renamed, the unit is named as it is now in the choice of the unit it
	// was chosen over.
	name := "Retry uploads"
	if _, err := s.UpdateWith(ctx, saved[0].ID, func(Group) (*string, []int, error) { return &name, nil, nil }); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+saved[0].ID, nil))
	body.Unit = UnitView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("unit %d %s", rec.Code, rec.Body)
	}
	if alts := body.Unit.Alternatives; len(alts) != 1 || alts[0].Choice != `"Retry uploads" (agent session, yours) was chosen over it. A unit a person changed wins.` ||
		!alts[0].ChosenOver || alts[0].ChosenWhy != "" {
		t.Errorf("alternatives after a rename = %+v", alts)
	}
	// A unit the person's change took work from is one of its alternatives,
	// chosen over by it with no rule to name.
	docs, err := s.ReplaceUnits(ctx, "acme/demo", "feature", []Unit{{Title: "Docs", Members: []Member{{Ref: PullRequestRef(7)}, {Ref: PullRequestRef(33)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateWith(ctx, saved[0].ID, func(g Group) (*string, []int, error) { return nil, append(g.Members, 7), nil }); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+saved[0].ID, nil))
	body.Unit = UnitView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("unit %d %s", rec.Code, rec.Body)
	}
	displaced := slices.IndexFunc(body.Unit.Alternatives, func(v UnitView) bool { return v.ID == docs[0].ID })
	if displaced < 0 || !body.Unit.Alternatives[displaced].ChosenOver || body.Unit.Alternatives[displaced].ChosenWhy != "" {
		t.Errorf("displaced unit among %+v", body.Unit.Alternatives)
	}
	// A unit combined into another names it.
	more, err := s.ReplaceUnits(ctx, "acme/demo", "session", []Unit{{Title: "More", Members: []Member{{Ref: PullRequestRef(6)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Combine(ctx, saved[0].ID, more[0].ID); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+more[0].ID, nil))
	want := `{"combined_into":{"id":"` + saved[0].ID + `","title":"Retry uploads"}}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("combined unit: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/missing", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Errorf("missing unit: %d %s", rec.Code, rec.Body)
	}
	// A unit its scoper dropped says it was a unit; one with saved reviews
	// still opens, read only.
	dropped, err := s.ReplaceUnits(ctx, "acme/demo", "linear", []Unit{{Title: "Gone", Members: []Member{{Ref: PullRequestRef(31)}}}, {Title: "Reviewed", Members: []Member{{Ref: PullRequestRef(32)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, dropped[1].ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 32, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceUnits(ctx, "acme/demo", "linear", nil); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+dropped[0].ID, nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"unit_removed"`) {
		t.Errorf("removed unit: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+dropped[1].ID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+dropped[1].ID+`"`) {
		t.Errorf("removed unit with saved reviews: %d %s", rec.Code, rec.Body)
	}
	// A chosen unit of one pull request is no unit: not a unit, and read
	// only once it has saved reviews.
	single, err := s.ReplaceUnits(ctx, "acme/demo", "linear_issue", []Unit{{Title: "One", Members: []Member{{Ref: PullRequestRef(40)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseUnits(ctx, "acme/demo", map[int]bool{40: true}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+single[0].ID, nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_a_unit"`) {
		t.Errorf("unit of one pull request: %d %s", rec.Code, rec.Body)
	}
	if err := s.Put(ctx, single[0].ID, 0, groupReview(t, "acme/demo", 1, ReviewedMember{Number: 40, HeadSHA: "aaaaaaa", ReviewVersion: 1})); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+single[0].ID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+single[0].ID+`"`) {
		t.Errorf("unit of one pull request with saved reviews: %d %s", rec.Code, rec.Body)
	}
	// A unit of two that another unit was chosen over, without saved
	// reviews, is not found: it is no unit left with one pull request.
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/"+other[0].ID, nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Errorf("unit not chosen: %d %s", rec.Code, rec.Body)
	}
}

func TestUnitsAPIAnswersWhatFailedInTheScopersLastRuns(t *testing.T) {
	api := &UnitsAPI{Store: openStore(t)}
	read := func() string {
		rec := httptest.NewRecorder()
		api.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/units/scopers?repository=acme/demo", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return strings.TrimSpace(rec.Body.String())
	}
	if got := read(); got != `{"failures":{}}` {
		t.Fatal(got)
	}
	api.Failures = func(repository string) map[string]string {
		return map[string]string{"time_window": repository + ": no default branch"}
	}
	if got := read(); got != `{"failures":{"time_window":"acme/demo: no default branch"}}` {
		t.Fatal(got)
	}
}
