package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Carry-over (README.md, "Carry-over"): what people set on the features of
// the version a rebuild replaces is put on the rebuilt ones, found by their
// pull requests, in the transaction of the switch.

// Why something is not carried.
const (
	notRebuilt   = "none of its pull requests are in the rebuilt changes"
	tooLittle    = "no rebuilt change holds enough of its pull requests"
	takenByOther = "the rebuilt change with its pull requests continues another change"
	rejectGone   = "the change it was rejected from is gone"
	replaced     = "a person set another on the change with most of its pull requests since"
)

// carriedFeature is a feature carried over, with what people set on it.
// Created is one made again, for its pinned pull requests or to hold it
// apart from another. Several may be carried to one Feature, when pinned
// pull requests follow a merge.
type carriedFeature struct {
	From     string   `json:"from"`
	Feature  string   `json:"feature"`
	Title    string   `json:"title"`
	Created  bool     `json:"created,omitempty"`
	Pulls    []int    `json:"pull_requests,omitempty"`
	Fields   []string `json:"fields,omitempty"`
	Override string   `json:"area_override,omitempty"`
}

// carriedRejection is a rejection carried over: what is not in which
// rebuilt feature, or area, with the titles of the features it names. Retry
// is whether it is to be placed again.
type carriedRejection struct {
	Kind      string `json:"kind"`
	Item      string `json:"item"`
	ItemTitle string `json:"item_title,omitempty"`
	Rejected  string `json:"rejected"`
	Title     string `json:"title,omitempty"`
	Retry     bool   `json:"retry,omitempty"`
}

// notCarried is what a rebuild could not keep: a feature's title,
// description or area, or a rejection of an item, with why. Waiting is set
// for what the next rebuilds try again.
type notCarried struct {
	What      string `json:"what"`
	Feature   string `json:"feature"`
	Title     string `json:"title"`
	Value     string `json:"value,omitempty"`
	Item      string `json:"item,omitempty"`
	ItemTitle string `json:"item_title,omitempty"`
	Reason    string `json:"reason"`
	Waiting   bool   `json:"waiting,omitempty"`
}

// carriedOver is a carried_over record's detail.
type carriedOver struct {
	Version    int64              `json:"version"`
	Previous   int64              `json:"previous_version"`
	Features   []carriedFeature   `json:"features"`
	NoFeature  []int              `json:"no_feature"`
	Rejections []carriedRejection `json:"rejections"`
	NotCarried []notCarried       `json:"not_carried"`
}

// carryFeature is a feature of either version as carry-over reads it.
type carryFeature struct {
	id, title, description, digest, mergedInto, override string
	// pinned are the fields a person set, of title and description.
	pinned []string
	// pulls are its pull requests and held those of them a person pinned.
	pulls, held []int
}

// edited is whether a person set something on the feature itself.
func (f *carryFeature) edited() bool {
	return f.hasText() || len(f.held) > 0
}

// hasText is whether a person set its title, description or area.
func (f *carryFeature) hasText() bool { return len(f.pinned) > 0 || f.override != "" }

// fieldArea is the area a person set, among the fields waiting.
const fieldArea = "area"

// fields are the fields a person set, the area among them.
func (f *carryFeature) fields() []string {
	out := slices.Clone(f.pinned)
	if f.override != "" {
		out = append(out, fieldArea)
	}
	return out
}

// give puts the fields a person set on from on the feature.
func (f *carryFeature) give(from *carryFeature, fields []string) {
	for _, field := range fields {
		switch field {
		case "title":
			f.title = from.title
		case "description":
			f.description = from.description
		case fieldArea:
			f.override = from.override
			continue
		}
		f.pinned = append(f.pinned, field)
	}
	slices.Sort(f.pinned)
}

func (f *carryFeature) value(field string) string {
	return map[string]string{"title": f.title, "description": f.description, fieldArea: f.override}[field]
}

func carryFeatures(ctx context.Context, tx *sql.Tx, version int64, repository string) (map[string]*carryFeature, map[int]string, error) {
	list, err := collect(func(rows *sql.Rows) (*carryFeature, error) {
		f := &carryFeature{}
		var pinned string
		if err := rows.Scan(&f.id, &f.title, &f.description, &f.digest, &f.mergedInto, &f.override, &pinned); err != nil {
			return f, err
		}
		return f, json.Unmarshal([]byte(pinned), &f.pinned)
	})(tx.QueryContext(ctx, `SELECT id, title, description, digest, COALESCE(merged_into, ''), area_override, pinned_json FROM feature WHERE version_id=? AND repository=?`, version, repository))
	if err != nil {
		return nil, nil, err
	}
	byID := map[string]*carryFeature{}
	for _, f := range list {
		byID[f.id] = f
	}
	type pull struct {
		number  int
		feature string
		held    bool
	}
	pulls, err := collect(func(rows *sql.Rows) (pull, error) {
		var p pull
		return p, rows.Scan(&p.number, &p.feature, &p.held)
	})(tx.QueryContext(ctx, `SELECT fp.number, fp.feature_id, pin.number IS NOT NULL FROM feature_pull fp LEFT JOIN feature_pull_pin pin
ON pin.version_id=fp.version_id AND pin.repository=fp.repository AND pin.number=fp.number WHERE fp.version_id=? AND fp.repository=? ORDER BY fp.number`, version, repository))
	in := map[int]string{}
	for _, p := range pulls {
		in[p.number] = p.feature
		if f := byID[p.feature]; f != nil {
			f.pulls = append(f.pulls, p.number)
			if p.held {
				f.held = append(f.held, p.number)
			}
		}
	}
	return byID, in, err
}

// holding is a feature with how many of some pull requests it holds.
type holding struct {
	feature string
	count   int
}

// holdings are the features holding the pull requests, those with more
// first, then by the first of them.
func holdings(pulls []int, in map[int]string) []holding {
	var out []holding
	at := map[string]int{}
	for _, n := range pulls {
		id := in[n]
		if id == "" {
			continue
		}
		i, ok := at[id]
		if !ok {
			i, at[id] = len(out), len(out)
			out = append(out, holding{feature: id})
		}
		out[i].count++
	}
	slices.SortStableFunc(out, func(a, b holding) int { return cmp.Compare(b.count, a.count) })
	return out
}

// minCarryShare is the share of a feature's pull requests that makes
// another its continuation (continues).
const minCarryShare = 0.5

// continues is whether n, with count of the pull requests of the old
// feature f, is that feature still: they are its half, or they are half of
// all f had, placed or not, and no other old feature has more in it (most).
func continues(f, n *carryFeature, count, most int) bool {
	return float64(count) >= minCarryShare*float64(len(n.pulls)) || float64(count) >= minCarryShare*float64(len(f.pulls)) && count >= most
}

// mostFrom is, for each feature of in, the most pull requests any one
// feature of oldIn has in it.
func mostFrom(oldIn, in map[int]string) map[string]int {
	counts, most := map[[2]string]int{}, map[string]int{}
	for n, to := range in {
		if from := oldIn[n]; from != "" {
			counts[[2]string{from, to}]++
			most[to] = max(most[to], counts[[2]string{from, to}])
		}
	}
	return most
}

// claim is an old feature's on a feature of another version, with count of
// its pull requests.
type claim struct {
	old   *carryFeature
	id    string
	count int
}

// follows is, for a feature with pinned pull requests, the one its work went
// to: of its pull requests not pinned, placed or not, at least half are in it
// and more than in any other. When another has more of all of them, the pinned
// included, it is that one, by the same measure. It is "" when they are spread
// out, or all pinned.
func (f *carryFeature) follows(in map[int]string) string {
	if len(f.held) == 0 {
		return ""
	}
	rest := slices.DeleteFunc(slices.Clone(f.pulls), func(n int) bool { return slices.Contains(f.held, n) })
	to, all := mainly(rest, in), holdings(f.pulls, in)
	if to == "" || all[slices.IndexFunc(all, func(h holding) bool { return h.feature == to })].count == all[0].count {
		return to
	}
	return mainly(f.pulls, in)
}

// mainly is the feature holding at least half of the pull requests, placed or
// not, and more than any other, "" for none.
func mainly(pulls []int, in map[int]string) string {
	h := holdings(pulls, in)
	if len(h) == 0 || float64(h[0].count) < minCarryShare*float64(len(pulls)) || len(h) > 1 && h[1].count == h[0].count {
		return ""
	}
	return h[0].feature
}

// claims are the features that are the old one's continuation, best first:
// only the one its work went to when there is one (follows), else
// those with most of its pinned pull requests, then with most of all of
// them, then the smaller, then the one with the first pull request.
func claims(f *carryFeature, of map[string]*carryFeature, in map[int]string, most map[string]int) []claim {
	var out []claim
	to := f.follows(in)
	for _, h := range holdings(f.pulls, in) {
		if to != "" && h.feature != to {
			continue
		}
		if n := of[h.feature]; n != nil && continues(f, n, h.count, most[h.feature]) {
			out = append(out, claim{f, h.feature, h.count})
		}
	}
	held := map[string]int{}
	for _, h := range holdings(f.held, in) {
		held[h.feature] = h.count
	}
	slices.SortStableFunc(out, func(a, b claim) int {
		return cmp.Or(cmp.Compare(held[b.id], held[a.id]), cmp.Compare(b.count, a.count), cmp.Compare(len(of[a.id].pulls), len(of[b.id].pulls)))
	})
	return out
}

// beats orders the claims on one feature, which all have as many of their
// pull requests in it (continues leaves one with fewer than another none):
// one a person set something on first, then one that cannot be made again
// (without pinned pull requests), then by the first pull request.
func (c claim) beats(d claim) bool {
	if c.old.edited() != d.old.edited() {
		return c.old.edited()
	}
	if c, d := len(c.old.held) > 0, len(d.old.held) > 0; c != d {
		return d
	}
	return c.old.pulls[0] < d.old.pulls[0]
}

// matchFeatures gives the old features the rebuilt ones they claim, one to
// one: one whose claim another beats has its next one, so the result is
// the same in any order.
func matchFeatures(olds []*carryFeature, rebuilt map[string]*carryFeature, in map[int]string, most map[string]int) map[string]string {
	holder := map[string]claim{}
	for _, f := range olds {
		for left := claims(f, rebuilt, in, most); len(left) > 0; {
			c := left[0]
			other, taken := holder[c.id]
			if taken && !c.beats(other) {
				left = left[1:]
				continue
			}
			holder[c.id] = c
			if !taken {
				break
			}
			// The one beaten goes on with its claims after this one.
			left = claims(other.old, rebuilt, in, most)
			left = left[1+slices.IndexFunc(left, func(l claim) bool { return l.id == c.id }):]
		}
	}
	match := map[string]string{}
	for id, c := range holder {
		match[c.old.id] = id
	}
	return match
}

// oldRejection is a row of feature_rejection of the version replaced.
type oldRejection struct {
	id, at                            int64
	kind, item, rejected, note, login string
	final                             sql.NullString
	retry                             bool
}

// carryOver puts what people set on the features of version previous on
// those of version, which the caller has just made current, and records it
// (README.md, "Carry-over"). It writes nothing when people set nothing.
func carryOver(ctx context.Context, tx *sql.Tx, repository string, previous, version int64, now time.Time) error {
	old, oldIn, err := carryFeatures(ctx, tx, previous, repository)
	if err != nil {
		return err
	}
	rebuilt, in, err := carryFeatures(ctx, tx, version, repository)
	if err != nil {
		return err
	}
	pins, err := pinnedPulls(ctx, tx, previous, repository)
	if err != nil {
		return err
	}
	slices.Sort(pins)
	rejections, err := collect(func(rows *sql.Rows) (oldRejection, error) {
		var r oldRejection
		return r, rows.Scan(&r.id, &r.kind, &r.item, &r.rejected, &r.final, &r.note, &r.login, &r.at, &r.retry)
	})(tx.QueryContext(ctx, `SELECT id, kind, item, rejected_feature, final_feature, note, login, at, retry FROM feature_rejection WHERE version_id=? AND repository=? ORDER BY id`, previous, repository))
	if err != nil {
		return err
	}
	// root is the feature itself, or the one it was merged into.
	root := func(id string) string {
		for range len(old) {
			f := old[id]
			if f == nil || f.mergedInto == "" {
				break
			}
			id = f.mergedInto
		}
		return id
	}
	var olds []*carryFeature
	for _, id := range slices.Sorted(maps.Keys(old)) {
		if f := old[id]; f.mergedInto == "" {
			olds = append(olds, f)
		}
	}
	waiting, err := waitingEdits(ctx, tx, repository, previous, version, oldIn)
	if err != nil {
		return err
	}
	// match is the rebuilt feature of each old one, and split the one it is
	// split off. follow is the one a rebuild merged an old feature with
	// pinned pull requests into, which they go to, unless a person set
	// something on it. What waits for it is put on it here, so it is made
	// again with that. standing is the one an old
	// feature is for a rejection: its match, else the one it follows, else
	// the one holding most of its pull requests, which several may share.
	most := mostFrom(oldIn, in)
	match, split, follow := matchFeatures(olds, rebuilt, in, most), map[string]string{}, map[string]string{}
	for _, f := range olds {
		if to := f.follows(in); match[f.id] == "" && to != "" {
			follow[f.id] = to
		}
	}
	// given are the waiting fields put on old features, by the feature they
	// waited on and, until that is made again, the old one.
	var given []carriedFeature
	for i, w := range waiting {
		id, take := w.taker(old, oldIn)
		if follow[id] == "" {
			continue
		}
		old[id].give(w.feature, take)
		given = append(given, w.carried(id, take))
		waiting[i].open = slices.DeleteFunc(w.open, func(s string) bool { return slices.Contains(take, s) })
		if err := setWaiting(ctx, tx, w.feature.id, waiting[i].open); err != nil {
			return err
		}
	}
	maps.DeleteFunc(follow, func(id, _ string) bool { return old[id].hasText() })
	standing := func(id string) string {
		id = root(id)
		f := old[id]
		if match[id] != "" || f == nil || split[id] != "" {
			return match[id]
		}
		if follow[id] != "" {
			return follow[id]
		}
		if h := holdings(f.pulls, in); len(h) > 0 {
			return h[0].feature
		}
		return ""
	}
	// Two features, or a pinned pull request's and another, a person holds
	// apart are not one rebuilt feature: the one with fewer pull requests in
	// it, which has no match, is split off. One with pinned pull requests
	// does not follow into it but is made again, also when one of its other
	// pull requests was rejected.
	var apart []string
	for _, r := range rejections {
		a, b, pinned := "", root(r.rejected), true
		switch r.kind {
		case kindPull:
			number, _ := strconv.Atoi(r.item)
			_, pinned = slices.BinarySearch(pins, number)
			a = oldIn[number]
		case kindFeature:
			a = root(r.item)
		}
		shared := standing(a)
		if a == b || shared == "" || shared != standing(b) {
			continue
		}
		if follow[a] != "" || follow[b] != "" {
			apart = append(apart, a, b)
			continue
		}
		if !pinned {
			continue
		}
		var off *carryFeature
		fewest := 0
		for _, f := range []*carryFeature{old[a], old[b]} {
			if match[f.id] != "" {
				continue
			}
			if len(f.held) > 0 {
				off = nil
				break
			}
			if n := holdings(f.pulls, in)[0].count; off == nil || n < fewest {
				off, fewest = f, n
			}
		}
		if off != nil {
			split[off.id] = shared
		}
	}
	for _, id := range apart {
		delete(follow, id)
	}

	out := carriedOver{Version: version, Previous: previous, Features: []carriedFeature{}, NoFeature: []int{}, Rejections: []carriedRejection{}, NotCarried: []notCarried{}}
	marked, emptied := []string{}, []string{}
	for _, f := range olds {
		id, created := cmp.Or(match[f.id], follow[f.id]), false
		moves := f.held
		if off := split[f.id]; off != "" {
			moves = slices.DeleteFunc(slices.Clone(f.pulls), func(n int) bool { return in[n] != off })
		}
		if id == "" && len(moves) > 0 {
			// These belong together: it is made again with them.
			id, created = uuid.NewString(), true
			match[f.id] = id
			if _, err := tx.ExecContext(ctx, `INSERT INTO feature(id, version_id, repository, title, description, digest, changed_at, created_at, updated_at)
SELECT ?, ?, repository, title, description, digest, ?, created_at, ? FROM feature WHERE id=?`, id, version, now.UnixMilli(), now.UnixMilli(), f.id); err != nil {
				return err
			}
		}
		if id == "" {
			if !f.hasText() {
				continue
			}
			reason := notRebuilt
			if len(claims(f, rebuilt, in, most)) > 0 {
				reason = takenByOther
			} else if len(holdings(f.pulls, in)) > 0 {
				reason = tooLittle
			}
			// Without pull requests no rebuild could find it again.
			waiting := len(f.pulls) > 0
			for _, field := range f.fields() {
				out.NotCarried = append(out.NotCarried, notCarried{What: field, Feature: f.id, Title: f.title, Value: f.value(field), Reason: reason, Waiting: waiting})
			}
			if waiting {
				if err := setWaiting(ctx, tx, f.id, f.fields()); err != nil {
					return err
				}
			}
			continue
		}
		for _, number := range moves {
			left, err := carryPull(ctx, tx, previous, version, repository, number, id)
			if err != nil {
				return err
			}
			if left != id {
				marked, emptied = append(marked, id, left), append(emptied, left)
				linked, err := movedSessionFeatures(ctx, tx, version, repository, []int{number})
				if err != nil {
					return err
				}
				marked = append(marked, linked...)
			}
			in[number] = id
		}
		if follow[f.id] != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET carried_into=? WHERE id=?`, id, f.id); err != nil {
				return err
			}
			out.Features = append(out.Features, carriedFeature{From: f.id, Feature: id, Pulls: moves})
			continue
		}
		set := func(field string) bool { return slices.Contains(f.pinned, field) }
		fields, _ := json.Marshal(orEmpty(f.pinned))
		if _, err := tx.ExecContext(ctx, `UPDATE feature SET title=CASE WHEN ?1 THEN ?2 ELSE title END, description=CASE WHEN ?3 THEN ?4 ELSE description END,
pinned_json=?5, area_override=?6, carried_from=?7, updated_at=?8 WHERE id=?9`,
			set("title"), f.title, set("description"), f.description, string(fields), f.override, f.id, now.UnixMilli(), id); err != nil {
			return err
		}
		if f.edited() || created {
			carried := carriedFeature{From: f.id, Feature: id, Created: created, Pulls: moves, Fields: f.pinned, Override: f.override}
			for i, g := range given {
				if g.Feature != f.id {
					continue
				}
				given[i].Feature = id
				carried.Fields = slices.DeleteFunc(slices.Clone(carried.Fields), func(s string) bool { return slices.Contains(g.Fields, s) })
				if g.Override != "" {
					carried.Override = ""
				}
			}
			out.Features = append(out.Features, carried)
		}
	}
	out.Features = append(out.Features, given...)
	// Pull requests pinned in no feature.
	for _, number := range pins {
		if oldIn[number] != "" {
			continue
		}
		left, err := removePull(ctx, tx, version, repository, number, "", now)
		if err != nil {
			return err
		}
		emptied = append(emptied, left)
		delete(in, number)
		out.NoFeature = append(out.NoFeature, number)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO feature_pull_pin(version_id, repository, number, login, at)
SELECT ?, repository, number, login, at FROM feature_pull_pin WHERE version_id=? AND repository=?`, version, previous, repository); err != nil {
		return err
	}
	if err := markFeatures(ctx, tx, marked, now); err != nil {
		return err
	}
	for _, id := range emptied {
		if id != "" {
			if err := dropEmpty(ctx, tx, version, repository, id); err != nil {
				return err
			}
		}
	}

	if err := carryWaiting(ctx, tx, repository, version, waiting, &out, now); err != nil {
		return err
	}

	pinned := map[int]bool{}
	for _, number := range pins {
		pinned[number] = true
	}
	titles, err := featureTitles(ctx, tx, version, repository)
	if err != nil {
		return err
	}
	// Titles as they are now that all are carried.
	for i, f := range out.Features {
		out.Features[i].Title = titles[f.Feature]
	}
	// titleOf is the title of id, else of the old feature it was.
	titleOf := func(id, was string) string {
		if f := old[root(was)]; titles[id] == "" && f != nil {
			return f.title
		}
		return titles[id]
	}
	for _, r := range rejections {
		kept := r
		open := r.retry && !r.final.Valid
		reason := ""
		if r.kind != kindArea {
			if kept.rejected = standing(r.rejected); kept.rejected == "" {
				kept.rejected, reason = r.rejected, notRebuilt
				if old[root(r.rejected)] == nil {
					reason = rejectGone
				}
			}
			if final := standing(r.final.String); r.final.Valid && final != "" {
				kept.final.String = final
			}
		}
		switch {
		case r.kind == kindPull && open:
			// Still to be placed again, also when no rebuilt feature is the
			// one it was rejected from.
			reason = ""
		case reason != "":
		case r.kind == kindPull:
			number, _ := strconv.Atoi(r.item)
			if in[number] == kept.rejected && !pinned[number] {
				// The rebuild put it back where a person said it is not.
				kept.retry, kept.final = true, sql.NullString{}
			}
		case r.kind == kindFeature:
			if kept.item = standing(r.item); kept.item == "" {
				kept.item, reason = r.item, notRebuilt
			}
		}
		if reason != "" {
			left := notCarried{What: "rejection", Feature: r.rejected, Title: titleOf("", r.rejected), Item: r.kind + ":" + r.item, Reason: reason}
			if r.kind == kindFeature {
				left.ItemTitle = titleOf("", r.item)
			}
			out.NotCarried = append(out.NotCarried, left)
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feature_rejection(version_id, repository, kind, item, rejected_feature, final_feature, note, login, at, retry)
VALUES (?,?,?,?,?,?,?,?,?,?)`, version, repository, kept.kind, kept.item, kept.rejected, kept.final, kept.note, kept.login, kept.at, kept.retry); err != nil {
			return err
		}
		carried := carriedRejection{Kind: kept.kind, Item: kept.item, Rejected: kept.rejected, Title: titleOf(kept.rejected, r.rejected), Retry: kept.retry && !kept.final.Valid}
		if r.kind == kindFeature {
			carried.ItemTitle = titleOf(kept.item, r.item)
		}
		out.Rejections = append(out.Rejections, carried)
	}
	if len(out.Features)+len(out.NoFeature)+len(out.Rejections)+len(out.NotCarried) == 0 {
		return nil
	}
	return addChange(ctx, tx, repository, AreaChange{Kind: ChangeCarriedOver, Actor: ActorCode, Reason: out.reason(len(pins))}, out, now)
}

// featureTitles are the titles of the version's features, by id.
func featureTitles(ctx context.Context, tx *sql.Tx, version int64, repository string) (map[string]string, error) {
	list, err := collect(func(rows *sql.Rows) ([2]string, error) {
		var t [2]string
		return t, rows.Scan(&t[0], &t[1])
	})(tx.QueryContext(ctx, `SELECT id, title FROM feature WHERE version_id=? AND repository=?`, version, repository))
	titles := map[string]string{}
	for _, t := range list {
		titles[t[0]] = t[1]
	}
	return titles, err
}

// setWaiting records the fields of a feature a rebuild found no feature
// for (feature.waiting_json), for the next ones.
func setWaiting(ctx context.Context, tx *sql.Tx, id string, fields []string) error {
	data, _ := json.Marshal(orEmpty(fields))
	_, err := tx.ExecContext(ctx, `UPDATE feature SET waiting_json=? WHERE id=?`, string(data), id)
	return err
}

// waitingEdit is a feature of an earlier version with fields no rebuild
// found a feature for yet: those still open, and those a person replaced
// since. in are the features of its version's pull requests.
type waitingEdit struct {
	feature        *carryFeature
	in             map[int]string
	open, replaced []string
}

// taker is the continuation of the feature among of, by in, that takes
// fields still open, the first where a person did not set them all, and
// which it takes; "" for none.
func (w waitingEdit) taker(of map[string]*carryFeature, in map[int]string) (string, []string) {
	for _, c := range claims(w.feature, of, in, mostFrom(w.in, in)) {
		set := of[c.id].fields()
		if take := slices.DeleteFunc(slices.Clone(w.open), func(s string) bool { return slices.Contains(set, s) }); len(take) > 0 {
			return c.id, take
		}
	}
	return "", nil
}

// carried is the record of the fields put on the feature to.
func (w waitingEdit) carried(to string, fields []string) carriedFeature {
	c := carriedFeature{From: w.feature.id, Feature: to, Fields: slices.DeleteFunc(slices.Clone(fields), func(s string) bool { return s == fieldArea })}
	if slices.Contains(fields, fieldArea) {
		c.Override = w.feature.override
	}
	return c
}

// waitingEdits are the titles, descriptions and areas rebuilds before that
// to version found no feature for, the newest first. One a person set
// since, on the feature of version previous with most of their pull
// requests (by oldIn), is replaced.
func waitingEdits(ctx context.Context, tx *sql.Tx, repository string, previous, version int64, oldIn map[int]string) ([]waitingEdit, error) {
	type row struct {
		version int64
		id      string
		fields  []string
	}
	list, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		var fields string
		if err := rows.Scan(&r.version, &r.id, &fields); err != nil {
			return r, err
		}
		return r, json.Unmarshal([]byte(fields), &r.fields)
	})(tx.QueryContext(ctx, `SELECT f.version_id, f.id, f.waiting_json FROM feature f JOIN feature_version v ON v.id=f.version_id
WHERE f.repository=? AND f.version_id NOT IN (?,?) AND f.waiting_json != '[]' ORDER BY v.switched_at DESC, v.id DESC, f.id`, repository, previous, version))
	if err != nil || len(list) == 0 {
		return nil, err
	}
	set, err := personSet(ctx, tx, repository)
	if err != nil {
		return nil, err
	}
	var out []waitingEdit
	var read map[string]*carryFeature
	var readIn map[int]string
	var readVersion int64
	for _, r := range list {
		if r.version != readVersion {
			if read, readIn, err = carryFeatures(ctx, tx, r.version, repository); err != nil {
				return nil, err
			}
			readVersion = r.version
		}
		w := waitingEdit{feature: read[r.id], in: readIn}
		h := holdings(w.feature.pulls, oldIn)
		for _, field := range r.fields {
			if len(h) > 0 && float64(h[0].count) >= minCarryShare*float64(len(w.feature.pulls)) && set[[2]string{h[0].feature, field}] {
				w.replaced = append(w.replaced, field)
			} else {
				w.open = append(w.open, field)
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// carryWaiting puts the waiting titles, descriptions and areas on their
// continuations in version, each where a person set none, and adds them to
// out. The fields of one feature go to one continuation, the first that
// takes any. One replaced is given up.
func carryWaiting(ctx context.Context, tx *sql.Tx, repository string, version int64, waiting []waitingEdit, out *carriedOver, now time.Time) error {
	if len(waiting) == 0 {
		return nil
	}
	rebuilt, in, err := carryFeatures(ctx, tx, version, repository)
	if err != nil {
		return err
	}
	for _, w := range waiting {
		f, fields := w.feature, w.open
		for _, field := range w.replaced {
			out.NotCarried = append(out.NotCarried, notCarried{What: field, Feature: f.id, Title: f.title, Value: f.value(field), Reason: replaced})
		}
		to, take := w.taker(rebuilt, in)
		if to != "" {
			n := rebuilt[to]
			n.give(f, take)
			data, _ := json.Marshal(orEmpty(n.pinned))
			if _, err := tx.ExecContext(ctx, `UPDATE feature SET title=?, description=?, pinned_json=?, area_override=?,
carried_from=CASE WHEN carried_from='' THEN ? ELSE carried_from END, updated_at=? WHERE id=?`,
				n.title, n.description, string(data), n.override, f.id, now.UnixMilli(), to); err != nil {
				return err
			}
			out.Features = append(out.Features, w.carried(to, take))
			fields = slices.DeleteFunc(fields, func(s string) bool { return slices.Contains(take, s) })
		}
		if len(w.replaced)+len(take) > 0 {
			if err := setWaiting(ctx, tx, f.id, fields); err != nil {
				return err
			}
		}
	}
	return nil
}

// personSetQuery reads the features and fields a person set, or gave back
// for an area, while their version was in use: a rebuild writes no such
// record. One undone and its undo leave the area as it was.
const personSetQuery = `SELECT DISTINCT json_extract(c.detail_json, '$.feature'), CASE c.kind WHEN ?2 THEN 'title' WHEN ?3 THEN 'description' ELSE 'area' END
FROM feature_area_change c WHERE c.repository=?1 AND (c.kind IN (?2, ?3) OR json_type(c.detail_json, '$.area_override')='text')
AND NOT EXISTS (SELECT 1 FROM feature_area_change u WHERE u.responds_to=c.id AND u.responds_to != '' AND u.kind=?4)
AND NOT (c.kind=?4 AND EXISTS (SELECT 1 FROM feature_area_change a WHERE a.id=c.responds_to
  AND json_extract(a.detail_json, '$.feature')=json_extract(c.detail_json, '$.feature')))`

// personSet are the features and fields of personSetQuery.
func personSet(ctx context.Context, tx *sql.Tx, repository string) (map[[2]string]bool, error) {
	list, err := collect(func(rows *sql.Rows) ([2]string, error) {
		var s [2]string
		return s, rows.Scan(&s[0], &s[1])
	})(tx.QueryContext(ctx, personSetQuery, repository, ChangeFeatureRenamed, ChangeFeatureDescribed, ChangeUndone))
	set := map[[2]string]bool{}
	for _, s := range list {
		set[s] = true
	}
	return set, err
}

// carryPull puts the pull request in feature id of version, as it was
// placed in version previous, or only moves it when the rebuild placed it,
// at the head and paths it was placed with. It returns the feature it was
// in, "" for none.
func carryPull(ctx context.Context, tx *sql.Tx, previous, version int64, repository string, number int, id string) (string, error) {
	var left string
	err := tx.QueryRowContext(ctx, `SELECT feature_id FROM feature_pull WHERE version_id=? AND repository=? AND number=?`, version, repository, number).Scan(&left)
	if err != nil && !errors.Is(err, sql.ErrNoRows) || left == id {
		return left, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at,
assigned_head_sha, assigned_paths_json, assigned_merged, checked_head_sha)
SELECT ?1, repository, number, ?2, assigned_by, assigned_at, assigned_head_sha, assigned_paths_json, assigned_merged, checked_head_sha
FROM feature_pull WHERE version_id=?3 AND repository=?4 AND number=?5
ON CONFLICT(version_id, repository, number) DO UPDATE SET feature_id=excluded.feature_id, assigned_by=excluded.assigned_by, assigned_at=excluded.assigned_at`,
		version, id, previous, repository, number); err != nil {
		return left, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM feature_settle WHERE version_id=? AND repository=? AND kind=? AND item=?`, version, repository, kindPull, strconv.Itoa(number))
	return left, err
}

// reason says what was carried, with how many pinned pull requests.
func (c carriedOver) reason(pins int) string {
	var parts []string
	texts, set := 0, 0
	for _, f := range c.Features {
		texts += len(f.Fields)
		if f.Override != "" {
			set++
		}
	}
	for _, p := range []struct {
		n         int
		one, many string
	}{{pins, "pinned pull request", "pinned pull requests"}, {texts, "title or description", "titles and descriptions"},
		{set, "set area", "set areas"}, {len(c.Rejections), "rejection", "rejections"}} {
		switch {
		case p.n == 1:
			parts = append(parts, "1 "+p.one)
		case p.n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.many))
		}
	}
	text := "Carried nothing over to the rebuilt changes"
	if len(parts) > 0 {
		text = "Carried over to the rebuilt changes: " + strings.Join(parts, ", ")
	}
	waiting := 0
	for _, n := range c.NotCarried {
		if n.Waiting {
			waiting++
		}
	}
	if waiting > 0 {
		text += fmt.Sprintf("; %d waiting for a later rebuild", waiting)
	}
	if n := len(c.NotCarried) - waiting; n > 0 {
		text += fmt.Sprintf("; %d not carried", n)
	}
	return text
}

// carriedToQuery reads the feature one was carried over to, or that its
// pinned pull requests followed into, and whether it is the latter; naming
// what the index feature_carried_from leaves out makes SQLite use it.
const carriedToQuery = `SELECT id, 0 FROM feature WHERE carried_from=?1 AND carried_from != ''
UNION ALL SELECT f.id, 1 FROM feature o JOIN feature f ON f.id=o.carried_into WHERE o.id=?1`

// carriedTo is the feature id was carried over to, over as many rebuilds
// as there were, else id itself, and whether one of them merged it into
// another, which its pinned pull requests followed into.
func carriedTo(ctx context.Context, q querier, id string) (string, bool, error) {
	merged := false
	for id != "" {
		var next string
		var followed bool
		err := q.QueryRowContext(ctx, carriedToQuery, id).Scan(&next, &followed)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return id, merged, err
		}
		id, merged = next, merged || followed
	}
	return id, merged, nil
}
