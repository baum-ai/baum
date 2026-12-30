package decisionlog

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/features"
)

// The features directory's reads (README.md, "Timeline API"): which
// decisions are key, the features list's views and orders, and the counts
// behind them. Key is the stored attribution's key_eligible; reads never
// run a model.

// key reports whether the decision is key: its feature's attribution marked
// it key_eligible, and no later decision superseded it.
func (d attributedDecision) key() bool { return d.keyEligible && !d.Superseded }

// row is the decision as a feature's detail lists it, with its rationale.
func (d attributedDecision) row(repository string, person *Person) timelineDecision {
	row := summaryRow(d.Decision, repository, person)
	row.Key = d.key()
	if d.Rationale != "" {
		row.Rationale = &d.Rationale
	}
	return row
}

// countKeys fills the feature's key and other (neither key nor superseded)
// decision counts and its top
// key decision: of its key decisions, the newest its text names, else the
// newest. It runs after summarize, which orders the decisions newest first.
func (f *snapshotFeature) countKeys(repository string, self *Person) {
	var top *attributedDecision
	named := false
	for i, d := range f.decisions {
		if !d.key() {
			if !d.Superseded {
				f.row.OtherCount++
			}
			continue
		}
		f.row.KeyCount++
		if isNamed := slices.ContainsFunc(f.row.KeyDecisions, func(k timelineKeyDecision) bool { return k.ID == d.ID }); top == nil || isNamed && !named {
			top, named = &f.decisions[i], isNamed
		}
	}
	if top != nil {
		row := top.row(repository, self)
		f.row.TopKeyDecision = &row
	}
}

// keyDecisions are the ids of the repositories' key decisions, read from
// the placements a feature's list row and detail mark them from.
func (t *Timeline) keyDecisions(ctx context.Context, repositories []string) (map[string]bool, error) {
	keys := map[string]bool{}
	for _, repository := range repositories {
		version, err := liveVersion(ctx, t.Store.db, repository, false, t.Store.now())
		if err != nil {
			return nil, err
		}
		ids, err := collect(scanString)(t.Store.db.QueryContext(ctx, `SELECT fd.decision_id`+placedDecisions+` AND fd.key_eligible AND NOT d.superseded`,
			version, repository))
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			keys[id] = true
		}
	}
	return keys, nil
}

// featureViews are the features list's views besides every feature ("all").
var featureViews = []string{"in_progress", "changed_week", "shipped_recent", "older", "abandoned"}

const (
	changedWithin = 7 * 24 * time.Hour
	shippedWithin = 30 * 24 * time.Hour
)

// shippedAt is when the feature's last pull request merged, else its last
// activity.
func shippedAt(f *snapshotFeature) time.Time {
	var at time.Time
	for _, p := range f.pulls {
		if p.mergedAt.After(at) {
			at = p.mergedAt
		}
	}
	if at.IsZero() {
		return lastActive(f)
	}
	return at
}

// inView reports whether the feature is in the view at now; "" and "all"
// hold every feature. In progress and abandoned go by status, changed this
// week by last activity (else creation), and a shipped feature is shipped
// recently or earlier (older) by when it shipped.
func (f *snapshotFeature) inView(view string, now time.Time) bool {
	switch status := f.row.Status; view {
	case "in_progress":
		return status == features.StatusInProgress
	case "changed_week":
		return !lastActive(f).Before(now.Add(-changedWithin))
	case "shipped_recent":
		return status == features.StatusShipped && !shippedAt(f).Before(now.Add(-shippedWithin))
	case "older":
		return status == features.StatusShipped && shippedAt(f).Before(now.Add(-shippedWithin))
	case "abandoned":
		return status == features.StatusAbandoned
	}
	return true
}

// validView is view when it names one, else errTimelineQuery.
func validView(view string) (string, error) {
	if view == "" || view == "all" || slices.Contains(featureViews, view) {
		return view, nil
	}
	return "", errTimelineQuery
}

// featureSort is an order of the features list: recent (featureOrder), key
// (most key decisions first) or title (without case, untitled last), ties
// in featureOrder. Its cursor holds what it orders by, so a page follows on
// from its place whatever left the list meanwhile.
type featureSort struct {
	name string
	// value is what the order compares a feature by besides featureOrder.
	value func(*snapshotFeature) string
}

func sortTitle(f *snapshotFeature) string {
	if f.row.Title == nil {
		return ""
	}
	return strings.ToLower(*f.row.Title)
}

var featureSorts = map[string]featureSort{
	"recent": {name: "recent", value: func(*snapshotFeature) string { return "" }},
	"key":    {name: "key", value: func(f *snapshotFeature) string { return strconv.Itoa(f.row.KeyCount) }},
	"title":  {name: "title", value: sortTitle},
}

func (s featureSort) compare(a, b *snapshotFeature) int {
	switch s.name {
	case "key":
		return cmp.Or(cmp.Compare(b.row.KeyCount, a.row.KeyCount), featureOrder(a, b))
	case "title":
		ta, tb := sortTitle(a), sortTitle(b)
		if (ta == "") != (tb == "") {
			return strings.Compare(tb, ta)
		}
		return cmp.Or(strings.Compare(ta, tb), featureOrder(a, b))
	}
	return featureOrder(a, b)
}

// cursor names the feature's place: its last activity, then for key and
// title the value it is ordered by, escaped, and its id.
func (s featureSort) cursor(f *snapshotFeature) *string {
	id := f.row.ID
	if s.name != "recent" {
		id = url.QueryEscape(s.value(f)) + "|" + id
	}
	return cursorOf(lastActive(f), id)
}

// after is the place a cursor names, as a feature to compare with.
func (s featureSort) after(c *listCursor) (*snapshotFeature, error) {
	f := &snapshotFeature{createdAt: c.at, row: timelineFeature{ID: c.id}}
	if s.name == "recent" {
		return f, nil
	}
	raw, id, ok := strings.Cut(c.id, "|")
	value, err := url.QueryUnescape(raw)
	if !ok || id == "" || err != nil {
		return nil, errTimelineQuery
	}
	f.row.ID = id
	if s.name == "key" {
		if f.row.KeyCount, err = strconv.Atoi(value); err != nil {
			return nil, errTimelineQuery
		}
	} else if value != "" {
		f.row.Title = &value
	}
	return f, nil
}

// order is how the answer names it.
func (s featureSort) order() string {
	if s.name == "recent" {
		return "newest"
	}
	return s.name
}

// directory keeps the listed features in the view asked for, in the sort
// asked for, which it answers with.
func (t *Timeline) directory(listed *[]*snapshotFeature, q url.Values) (featureSort, error) {
	view, err := validView(strings.TrimSpace(q.Get("view")))
	if err != nil {
		return featureSort{}, err
	}
	sort, ok := featureSorts[cmp.Or(strings.TrimSpace(q.Get("sort")), "recent")]
	if !ok {
		return featureSort{}, errTimelineQuery
	}
	now := t.Store.now()
	*listed = slices.DeleteFunc(*listed, func(f *snapshotFeature) bool { return !f.inView(view, now) })
	slices.SortFunc(*listed, sort.compare)
	return sort, nil
}

type featureFacets struct {
	Views  map[string]int `json:"views"`
	People []personCount  `json:"people"`
	// Repositories counts All's features by repository.
	Repositories map[string]int `json:"repositories"`
}

// facets answers /facets for the list's filters: each view's count under
// every filter but view, and each person's under every filter but person.
func (t *Timeline) facets(ctx context.Context, repositories []string, q url.Values) (featureFacets, error) {
	view, err := validView(strings.TrimSpace(q.Get("view")))
	if err != nil {
		return featureFacets{}, err
	}
	rest := url.Values{}
	for name, values := range q {
		if name != "person" {
			rest[name] = values
		}
	}
	listed, err := t.listed(ctx, repositories, rest)
	if err != nil {
		return featureFacets{}, err
	}
	if statuses := multi(q, "status"); len(statuses) > 0 {
		listed = slices.DeleteFunc(listed, func(f *snapshotFeature) bool { return !slices.Contains(statuses, string(f.row.Status)) })
	}
	// The person filter as listed applies it.
	person := strings.ToLower(strings.TrimSpace(q.Get("person")))
	if self := t.reader().self(ctx); person != "" && self.is(person) {
		person = strings.ToLower(self.Email)
	}
	now := t.Store.now()
	facets := featureFacets{Views: map[string]int{"all": 0}, Repositories: map[string]int{}}
	var inView []*snapshotFeature
	for _, name := range featureViews {
		facets.Views[name] = 0
	}
	for _, f := range listed {
		if person == "" || slices.ContainsFunc(f.row.People, func(p Person) bool { return strings.EqualFold(p.Email, person) }) {
			facets.Views["all"]++
			if f.row.Repository != nil {
				facets.Repositories[f.row.Repository.FullName]++
			}
			for _, name := range featureViews {
				if f.inView(name, now) {
					facets.Views[name]++
				}
			}
		}
		if f.inView(view, now) {
			inView = append(inView, f)
		}
	}
	facets.People = countPeople(inView)
	return facets, nil
}

// countPeople is everyone among the people of the features, with how many,
// most first, then by address.
func countPeople(listed []*snapshotFeature) []personCount {
	counts := map[string]*personCount{}
	for _, f := range listed {
		for _, p := range f.row.People {
			key := strings.ToLower(p.Email)
			if counts[key] == nil {
				zero := 0
				counts[key] = &personCount{Person: p, FeatureCount: &zero}
			}
			*counts[key].FeatureCount++
		}
	}
	people := make([]personCount, 0, len(counts))
	for _, p := range counts {
		people = append(people, *p)
	}
	slices.SortFunc(people, func(a, b personCount) int {
		return cmp.Or(cmp.Compare(*b.FeatureCount, *a.FeatureCount), strings.Compare(strings.ToLower(a.Email), strings.ToLower(b.Email)))
	})
	return people
}
