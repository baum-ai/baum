package decisionlog

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features"
)

type directoryPage struct {
	Features   []timelineFeature `json:"features"`
	NextCursor *string           `json:"next_cursor"`
}

func (f *timelineFixture) directory(q url.Values) directoryPage {
	f.t.Helper()
	var page directoryPage
	if code := f.get("/api/timeline/features", q, &page); code != http.StatusOK {
		f.t.Fatalf("features %v = %d", q, code)
	}
	return page
}

func (p directoryPage) ids() string {
	var ids []string
	for _, f := range p.Features {
		ids = append(ids, f.ID)
	}
	return strings.Join(ids, ",")
}

func (p directoryPage) feature(id string) timelineFeature {
	for _, f := range p.Features {
		if f.ID == id {
			return f
		}
	}
	return timelineFeature{}
}

// Key is the stored attribution's key_eligible, never of a superseded
// decision; the decisions list, a feature's list row and detail and a
// decision's detail mark the same decisions.
func TestTimelineKeyDecisions(t *testing.T) {
	f := newTimelineFixture(t)
	// The rationale is read by attribution, which runs again.
	f.exec(`UPDATE decision SET rationale='CSV opens everywhere.' WHERE decision_id='d-s1'`)
	f.resolveFixtureDecisions(repo, []SessionKey{{Agent: "claude-code", ID: "s1"}})
	// d-s2 is routine; d-s2-old, superseded, carries a stale mark.
	f.exec(`UPDATE feature_decision SET key_eligible=0 WHERE decision_id='d-s2'`)
	f.exec(`UPDATE feature_decision SET key_eligible=1 WHERE decision_id='d-s2-old'`)
	if n := f.count(`SELECT count(*) FROM feature_decision WHERE decision_id='d-s2-old' AND key_eligible=1`); n != 1 {
		t.Fatalf("stale marks = %d", n)
	}
	page := f.directory(url.Values{"repository": {repo}})
	one, two := page.feature("F1"), page.feature("F2")
	if one.KeyCount != 1 || one.OtherCount != 0 || one.TopKeyDecision == nil || one.TopKeyDecision.ID != "d-s1" || !one.TopKeyDecision.Key ||
		*one.TopKeyDecision.Rationale != "CSV opens everywhere." {
		t.Fatalf("F1 = %+v", one)
	}
	// The superseded decision is neither key nor other.
	if two.KeyCount != 0 || two.OtherCount != 1 || two.TopKeyDecision != nil {
		t.Fatalf("F2 = %+v", two)
	}
	var detail struct {
		PullRequests []struct{ Decisions []timelineDecision } `json:"pull_requests"`
		Sessions     []timelineSession                        `json:"sessions"`
	}
	f.get("/api/timeline/features/F1", nil, &detail)
	if d := detail.PullRequests[1].Decisions[0]; d.ID != "d-s1" || !d.Key || d.Rationale == nil || *d.Rationale != "CSV opens everywhere." {
		t.Fatalf("F1's decision = %+v", d)
	}
	f.get("/api/timeline/features/F2", nil, &detail)
	for _, d := range detail.Sessions[0].Decisions {
		if d.Key || d.Rationale != nil {
			t.Fatalf("F2's %s = %+v", d.ID, d)
		}
	}
	list := func(q url.Values) map[string]bool {
		t.Helper()
		var answer struct{ Decisions []timelineDecision }
		if code := f.get("/api/timeline/decisions", q, &answer); code != http.StatusOK {
			t.Fatalf("decisions %v = %d", q, code)
		}
		keys := map[string]bool{}
		for _, d := range answer.Decisions {
			keys[d.ID] = d.Key
		}
		return keys
	}
	if got := list(url.Values{"superseded": {"1"}}); len(got) != 4 || !got["d-s1"] || got["d-s2"] || got["d-s2-old"] || !got["d-g1"] {
		t.Fatalf("every decision = %v", got)
	}
	if got := list(url.Values{"superseded": {"1"}, "importance": {"key"}}); len(got) != 2 || !got["d-s1"] || !got["d-g1"] {
		t.Fatalf("key decisions = %v", got)
	}
	if got := list(url.Values{"importance": {"key"}, "q": {"drafts"}}); len(got) != 0 {
		t.Fatalf("key decisions about drafts = %v", got)
	}
	if code := f.get("/api/timeline/decisions", url.Values{"importance": {"most"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("importance=most = %d", code)
	}
	var decision struct {
		Decisions []struct {
			ID        string
			Key       bool
			Rationale *string
		}
	}
	f.get("/api/timeline/decisions/d-s1", nil, &decision)
	if d := decision.Decisions[0]; !d.Key || *d.Rationale != "CSV opens everywhere." {
		t.Fatalf("d-s1 = %+v", d)
	}
	f.get("/api/timeline/decisions/d-s2", nil, &decision)
	for _, d := range decision.Decisions {
		if d.Key {
			t.Fatalf("%s is key", d.ID)
		}
	}
}

// Each view's boundary: changed_week holds a feature last active exactly 7
// days ago, shipped_recent one whose last pull request merged exactly 30
// days ago, older from a millisecond later, whatever activity followed.
func TestTimelineDirectoryViews(t *testing.T) {
	f := newTimelineFixture(t)
	// Pull request 2 merged at t0+2h; 1 merges at t0.
	f.exec(`UPDATE pull_request SET state='closed', merged_at=? WHERE number=1`, t0.UnixMilli())
	merged := t0.Add(2 * time.Hour)
	active := *f.directory(url.Values{"repository": {repo}}).feature("F1").LastActivityAt
	views := func(now time.Time) map[string]string {
		t.Helper()
		f.clock.now = now
		got := map[string]string{}
		for _, view := range append([]string{"", "all"}, featureViews...) {
			got[view] = f.directory(url.Values{"repository": {repo}, "view": {view}}).ids()
		}
		return got
	}
	// F2 (no pull request, in progress) is last active before F1.
	got := views(active.Add(changedWithin))
	if got[""] != "F1,F2" || got["all"] != "F1,F2" || got["in_progress"] != "F2" || got["changed_week"] != "F1" ||
		got["shipped_recent"] != "F1" || got["older"] != "" || got["abandoned"] != "" {
		t.Fatalf("a week on = %v", got)
	}
	if got = views(active.Add(changedWithin + time.Millisecond)); got["changed_week"] != "" || got["shipped_recent"] != "F1" {
		t.Fatalf("a week and a millisecond on = %v", got)
	}
	if got = views(merged.Add(shippedWithin)); got["shipped_recent"] != "F1" || got["older"] != "" {
		t.Fatalf("30 days on = %v", got)
	}
	if got = views(merged.Add(shippedWithin + time.Millisecond)); got["shipped_recent"] != "" || got["older"] != "F1" || got["in_progress"] != "F2" {
		t.Fatalf("30 days and a millisecond on = %v", got)
	}
	// A pull request updated long after it merged moves the feature into
	// changed_week, not back into shipped_recent.
	f.exec(`UPDATE pull_request SET updated_at=? WHERE number=2`, merged.Add(shippedWithin).UnixMilli())
	if got = views(merged.Add(shippedWithin + time.Millisecond)); got["changed_week"] != "F1" || got["older"] != "F1" || got["shipped_recent"] != "" {
		t.Fatalf("touched after shipping = %v", got)
	}
	f.exec(`UPDATE pull_request SET merged_at=NULL WHERE number IN (1, 2)`)
	f.exec(`UPDATE pull_request SET state='closed' WHERE number=2`)
	if got = views(merged.Add(shippedWithin + time.Millisecond)); got["abandoned"] != "F1" || got["older"] != "" {
		t.Fatalf("closed unmerged = %v", got)
	}
	if code := f.get("/api/timeline/features", url.Values{"view": {"pinned"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("view=pinned = %d", code)
	}
}

// Each order, paged: recent by last activity, key by most key decisions,
// title alphabetically with untitled features last; a cursor of another
// order than recent names the row it follows.
func TestTimelineDirectorySorts(t *testing.T) {
	f := newTimelineFixture(t)
	// F1 has no key decision, F2 and G1 one each.
	f.exec(`UPDATE feature_decision SET key_eligible=0 WHERE decision_id='d-s1'`)
	for sort, want := range map[string]string{"": "F1,F2,G1", "recent": "F1,F2,G1", "key": "F2,G1,F1", "title": "G1,F1,F2"} {
		var pages []string
		cursor := ""
		for range 5 {
			q := url.Values{"sort": {sort}, "limit": {"1"}}
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			page := f.directory(q)
			pages = append(pages, page.ids())
			if page.NextCursor == nil {
				break
			}
			cursor = *page.NextCursor
		}
		if got := strings.Join(pages, ","); got != want {
			t.Errorf("sort=%q pages = %s, want %s", sort, got, want)
		}
	}
	// A cursor holds its place when its row leaves the list.
	// G1 ends the first page: title G1|F1,F2, key F2,G1|F1.
	for sort, limit := range map[string]string{"title": "1", "key": "2"} {
		f.exec(`UPDATE feature SET merged_into=NULL WHERE id='G1'`)
		first := f.directory(url.Values{"sort": {sort}, "limit": {limit}})
		f.exec(`UPDATE feature SET merged_into='F1' WHERE id='G1'`)
		if next := f.directory(url.Values{"sort": {sort}, "limit": {"1"}, "cursor": {*first.NextCursor}}); next.ids() != "F1" {
			t.Errorf("sort=%s after %s, G1 merged away = %s, want F1", sort, first.ids(), next.ids())
		}
	}
	f.exec(`UPDATE feature SET merged_into=NULL WHERE id='G1'`)
	if code := f.get("/api/timeline/features", url.Values{"sort": {"key"}, "cursor": {"1|F1"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("a recent cursor on sort=key = %d", code)
	}
	var order struct{ Order string }
	if f.get("/api/timeline/features", url.Values{"sort": {"title"}}, &order); order.Order != "title" {
		t.Fatalf("order = %q", order.Order)
	}
	// Titles compare without case; a view and sort combine.
	f.exec(`UPDATE feature SET title='abacus' WHERE id='F2'`)
	if got := f.directory(url.Values{"sort": {"title"}, "view": {"in_progress"}}).ids(); got != "F2,G1,F1" {
		t.Fatalf("sort=title = %s", got)
	}
	if code := f.get("/api/timeline/features", url.Values{"sort": {"oldest"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("sort=oldest = %d", code)
	}
}

// Facets count views under every filter but view, and people under every
// filter but person.
func TestTimelineFacets(t *testing.T) {
	f := newTimelineFixture(t)
	f.exec(`UPDATE pull_request SET state='closed', merged_at=? WHERE number=1`, t0.UnixMilli())
	f.clock.now = t0.Add(365 * 24 * time.Hour)
	facets := func(q url.Values) (views map[string]int, people string) {
		t.Helper()
		var answer featureFacets
		if code := f.get("/api/timeline/facets", q, &answer); code != http.StatusOK {
			t.Fatalf("facets %v = %d", q, code)
		}
		var counts []string
		for _, p := range answer.People {
			counts = append(counts, p.Email+"="+strings.Repeat("|", *p.FeatureCount))
		}
		return answer.Views, strings.Join(counts, " ")
	}
	octo := noReply("octo")
	var all featureFacets
	f.get("/api/timeline/facets", nil, &all)
	if all.Repositories[repo] != 2 || all.Repositories[gadgets] != 1 {
		t.Fatalf("by repository = %v", all.Repositories)
	}
	views, people := facets(nil)
	if views["all"] != 3 || views["in_progress"] != 2 || views["older"] != 1 || views["changed_week"] != 0 || views["shipped_recent"] != 0 ||
		views["abandoned"] != 0 || people != "me@example.com=||| "+octo+"=|" {
		t.Fatalf("facets = %v %s", views, people)
	}
	// A person narrows the views, not the people; a view the people, not
	// the views.
	views, people = facets(url.Values{"person": {"octo@users.noreply.github.com"}, "view": {"in_progress"}})
	if views["all"] != 1 || views["older"] != 1 || views["in_progress"] != 0 || people != "me@example.com=||" {
		t.Fatalf("octo's in progress = %v %s", views, people)
	}
	// Any of the user's addresses names them.
	views, people = facets(url.Values{"person": {"ada@widgets.example"}, "view": {"older"}})
	if views["all"] != 3 || people != "me@example.com=| "+octo+"=|" {
		t.Fatalf("the user's older = %v %s", views, people)
	}
	// The other filters and the scope narrow both.
	views, people = facets(url.Values{"repository": {gadgets}})
	if views["all"] != 1 || views["in_progress"] != 1 || people != "me@example.com=|" {
		t.Fatalf("gadgets = %v %s", views, people)
	}
	views, people = facets(url.Values{"status": {"shipped"}, "q": {"widget"}})
	if views["all"] != 1 || views["older"] != 1 || people != "me@example.com=| "+octo+"=|" {
		t.Fatalf("shipped widget = %v %s", views, people)
	}
	// Each view's count is the length of its list under the same filters.
	for _, q := range []url.Values{{}, {"person": {octo}}, {"status": {"in_progress"}}, {"repository": {repo}, "q": {"widget"}}} {
		views, _ := facets(q)
		for _, view := range append([]string{"all"}, featureViews...) {
			list := url.Values{"view": {view}, "limit": {"500"}}
			for name, values := range q {
				list[name] = values
			}
			if n := len(f.directory(list).Features); views[view] != n {
				t.Errorf("%v view %s: facet %d, list %d", q, view, views[view], n)
			}
		}
	}
	if code := f.get("/api/timeline/facets", url.Values{"view": {"pinned"}}, nil); code != http.StatusBadRequest {
		t.Fatalf("view=pinned = %d", code)
	}
}

// A started Linear issue a pull request is for (named in its branch or
// title) keeps a merged feature in progress, in its row, its detail, the
// views and their counts; planned, completed and canceled issues, and one
// only mentioned in a description, don't. A feature is found by its issues'
// keys.
func TestTimelineLinearStatus(t *testing.T) {
	f := newTimelineFixture(t)
	f.exec(`UPDATE pull_request SET state='closed', merged_at=? WHERE number=1`, t0.UnixMilli())
	f.clock.now = t0.Add(365 * 24 * time.Hour)
	f.exec(`INSERT INTO pull_request_issue(repository, number, key, position, title, state_type, url, read_at, named_in) VALUES
(?, 1, 'DEMO-7', 0, 'Export as CSV', 'unstarted', 'https://linear.app/acme/issue/DEMO-7', 0, 'branch'),
(?, 2, 'DEMO-8', 0, 'Export drafts', 'completed', 'https://linear.app/acme/issue/DEMO-8', 0, 'text')`, repo, repo)
	state := func(want string) {
		t.Helper()
		row := f.directory(url.Values{"repository": {repo}}).feature("F1")
		var detail struct {
			Feature struct {
				Status features.Status
				Issues []IssueLink
			}
		}
		f.get("/api/timeline/features/F1", nil, &detail)
		var facets featureFacets
		f.get("/api/timeline/facets", url.Values{"repository": {repo}}, &facets)
		inProgress := f.directory(url.Values{"repository": {repo}, "view": {"in_progress"}}).ids()
		if string(row.Status) != want || detail.Feature.Status != row.Status || facets.Views["in_progress"] != len(strings.Split(inProgress, ",")) ||
			strings.Contains(inProgress, "F1") != (want == "in_progress") {
			t.Fatalf("%s: row %s, detail %s, in progress %q counted %d", want, row.Status, detail.Feature.Status, inProgress, facets.Views["in_progress"])
		}
		if strings.Join(row.IssueKeys, ",") != "DEMO-8,DEMO-7" || len(detail.Feature.Issues) != 2 || detail.Feature.Issues[0] !=
			(IssueLink{Key: "DEMO-7", Title: "Export as CSV", URL: "https://linear.app/acme/issue/DEMO-7", Named: true}) {
			t.Fatalf("issues: %v %+v", row.IssueKeys, detail.Feature.Issues)
		}
	}
	state("shipped")
	// An umbrella issue only mentioned in a description doesn't hold it.
	f.exec(`UPDATE pull_request_issue SET state_type='started' WHERE key='DEMO-8'`)
	state("shipped")
	f.exec(`UPDATE pull_request_issue SET state_type='completed' WHERE key='DEMO-8'`)
	f.exec(`UPDATE pull_request_issue SET state_type='started' WHERE key='DEMO-7'`)
	state("in_progress")
	f.exec(`UPDATE pull_request_issue SET named_in='title' WHERE key='DEMO-7'`)
	state("in_progress")
	f.exec(`UPDATE pull_request_issue SET state_type='canceled' WHERE key='DEMO-7'`)
	state("shipped")
	// One issue named by two pull requests, read at different times, is
	// listed once, named when either names it, before the one only
	// mentioned.
	f.exec(`INSERT INTO pull_request_issue(repository, number, key, position, title, state_type, url, read_at)
VALUES (?, 2, 'DEMO-7', 1, 'Export as CSV, renamed', 'canceled', 'https://linear.app/acme/issue/DEMO-7', 1)`, repo)
	var detail struct{ Feature struct{ Issues []IssueLink } }
	if f.get("/api/timeline/features/F1", nil, &detail); len(detail.Feature.Issues) != 2 || !detail.Feature.Issues[0].Named ||
		detail.Feature.Issues[1].Key != "DEMO-8" || detail.Feature.Issues[1].Named {
		t.Fatalf("issues = %+v", detail.Feature.Issues)
	}
	// As Linear writes it: demo-07 is DEMO-7.
	if got := f.directory(url.Values{"q": {"demo-07"}}).ids(); got != "F1" {
		t.Fatalf("q=demo-07 = %s", got)
	}
}
