package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features/adaptive"
	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/features/consolidate"
	"github.com/baum-ai/baum/internal/repos"
)

// entry is the newest top-level change record of the kind, about the pull
// request number when it is not 0.
func (f *featureFixture) entry(kind string, number int) AreaChange {
	f.t.Helper()
	for _, c := range f.changes() {
		var d struct {
			Pull int `json:"pull_request"`
		}
		_ = json.Unmarshal(c.Detail, &d)
		if c.Kind == kind && (number == 0 || d.Pull == number) {
			return c
		}
	}
	f.t.Fatalf("no %s record for #%d in %+v", kind, number, f.changes())
	return AreaChange{}
}

func (f *featureFixture) respond(c AreaChange, r Response) (bool, error) {
	f.t.Helper()
	return f.store.Respond(context.Background(), c.ID, "paul", r)
}

func (f *featureFixture) mustRespond(c AreaChange, r Response) {
	f.t.Helper()
	if _, err := f.respond(c, r); err != nil {
		f.t.Fatalf("%s %s: %v", r.Action, c.Kind, err)
	}
}

func (f *featureFixture) pinnedPull(number int) bool {
	f.t.Helper()
	var n int
	if err := f.store.db.QueryRow(`SELECT count(*) FROM feature_pull_pin WHERE number=?`, number).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n == 1
}

func (f *featureFixture) assignedBy(number int) string {
	f.t.Helper()
	var by string
	_ = f.store.db.QueryRow(`SELECT assigned_by FROM feature_pull WHERE number=?`, number).Scan(&by)
	return by
}

func (f *featureFixture) featureExists(id string) bool {
	f.t.Helper()
	var n int
	if err := f.store.db.QueryRow(`SELECT count(*) FROM feature WHERE id=?`, id).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n == 1
}

// response is the only response to the record, checked as a person's.
func (f *featureFixture) response(c AreaChange, kind string) AreaChange {
	f.t.Helper()
	got, err := f.store.AreaChange(context.Background(), c.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(got.Responses) == 0 {
		f.t.Fatalf("no response to %+v", got)
	}
	r := got.Responses[len(got.Responses)-1]
	if r.Kind != kind || r.Actor != ActorPerson || r.Login != "paul" || r.RespondsTo != c.ID || !r.At.Equal(f.clock.now) {
		f.t.Fatalf("response %+v, want %s", r, kind)
	}
	return r
}

// threePulls places 1 in Widgets (started), 2 in Widget sync (started) and
// 3 in Widgets (placed).
func (f *featureFixture) threePulls() (widgets, sync string) {
	f.t.Helper()
	widgets, sync, _ = f.twoFeatures()
	var inputs []string
	f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h3", []string{"a", "b"})
	f.backend.assign = pickTitle(&inputs, "Widgets")
	f.assign(FeatureOptions{})
	if f.featureOf(3) != widgets {
		f.t.Fatalf("pull request 3 in %s", f.featureOf(3))
	}
	return widgets, sync
}

// Keep pins a placement where the model put it: a later large update does
// not move it.
func TestRespondKeepPinsPlacement(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, _ := f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	f.mustRespond(placed, Response{Action: ResponseKeep})
	if !f.pinnedPull(3) || f.featureOf(3) != widgets {
		t.Fatalf("pull request 3 in %s, pinned %v", f.featureOf(3), f.pinnedPull(3))
	}
	if r := f.response(placed, ChangeKept); r.Reason != "Kept #3 in Widgets" {
		t.Fatalf("reason %q", r.Reason)
	}
	f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h4", []string{"x", "y", "z"})
	if got := f.pending(); len(got) != 0 {
		t.Fatalf("pending = %v", got)
	}
	// The response is not listed on its own.
	if slices.ContainsFunc(f.changes(), func(c AreaChange) bool { return c.RespondsTo != "" }) {
		t.Fatalf("a response listed on its own: %+v", f.changes())
	}
}

// Move puts a pull request in another feature, a new one or none, as a
// person's pinned placement.
func TestRespondMovePlacement(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	f.mustRespond(placed, Response{Action: ResponseMove, Target: sync})
	if f.featureOf(3) != sync || !f.pinnedPull(3) || f.assignedBy(3) != assignedByPerson {
		t.Fatalf("pull request 3 in %s by %s, pinned %v", f.featureOf(3), f.assignedBy(3), f.pinnedPull(3))
	}
	var d struct{ From, To string }
	if r := f.response(placed, ChangeMoved); json.Unmarshal(r.Detail, &d) != nil || d.From != widgets || d.To != sync || r.Reason != "Put #3 in Widget sync" {
		t.Fatalf("response %+v", r)
	}
	f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h4", []string{"x", "y", "z"})
	if got := f.pending(); len(got) != 0 {
		t.Fatalf("pending = %v", got)
	}
	f.mustRespond(placed, Response{Action: ResponseMove, Target: TargetNew})
	created := f.featureOf(3)
	var title string
	_ = f.store.db.QueryRow(`SELECT title FROM feature WHERE id=?`, created).Scan(&title)
	if created == sync || created == widgets || title != "Export more widgets" {
		t.Fatalf("new feature %s titled %q", created, title)
	}
	f.mustRespond(placed, Response{Action: ResponseMove, Target: TargetNone})
	if f.featureOf(3) != "" || !f.pinnedPull(3) || len(f.pending()) != 0 {
		t.Fatalf("pull request 3 in %q, pending %v", f.featureOf(3), f.pending())
	}
	if r := f.response(placed, ChangeMoved); r.Reason != "Left #3 out of any change" {
		t.Fatalf("response %+v", r)
	}
	if _, err := f.respond(placed, Response{Action: ResponseMove, Target: "nope"}); !errors.Is(err, ErrResponse) {
		t.Fatalf("an unknown target: %v", err)
	}
	if _, err := f.respond(placed, Response{Action: ResponseMove}); !errors.Is(err, ErrResponse) {
		t.Fatalf("no target: %v", err)
	}
}

// Undo puts a moved pull request back where it was, pinned; once it has
// moved again, Undo is refused.
func TestRespondUndoPlacement(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	var inputs []string
	f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h4", []string{"q", "r", "s"})
	f.backend.assign = pickTitle(&inputs, "Widget sync")
	f.assign(FeatureOptions{})
	moved := f.entry(ChangePullMoved, 3)
	f.mustRespond(moved, Response{Action: ResponseUndo})
	if f.featureOf(3) != widgets || !f.pinnedPull(3) {
		t.Fatalf("pull request 3 in %s, pinned %v", f.featureOf(3), f.pinnedPull(3))
	}
	f.response(moved, ChangeUndone)
	// It is no longer where the change put it.
	if _, err := f.respond(moved, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("a second undo: %v", err)
	}
	if _, err := f.respond(moved, Response{Action: ResponseKeep}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("keep after an undo: %v", err)
	}
	// Undo of a placement from no feature leaves it in none.
	f.mustRespond(moved, Response{Action: ResponseMove, Target: sync})
	f.pull(4, "Widget sync retries", t0.Add(4*time.Minute), "h5", []string{"q"})
	f.assign(FeatureOptions{})
	f.mustRespond(f.entry(ChangePullPlaced, 4), Response{Action: ResponseUndo})
	if f.featureOf(4) != "" || !f.pinnedPull(4) || f.featureOf(3) != sync {
		t.Fatalf("pull request 4 in %q, 3 in %q", f.featureOf(4), f.featureOf(3))
	}
}

// Undo of a feature the model started for a pull request deletes it once
// it is empty; moving its only pull request away does too, and a feature
// with other pull requests stays.
func TestRespondStartedFeatureDeletedWhenEmptied(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	f.mustRespond(f.entry(ChangeFeatureStarted, 2), Response{Action: ResponseUndo})
	if f.featureOf(2) != "" || f.featureExists(sync) {
		t.Fatalf("pull request 2 in %q, feature kept %v", f.featureOf(2), f.featureExists(sync))
	}
	// Widgets still holds 3.
	f.mustRespond(f.entry(ChangeFeatureStarted, 1), Response{Action: ResponseMove, Target: TargetNone})
	if f.featureOf(1) != "" || !f.featureExists(widgets) {
		t.Fatalf("pull request 1 in %q, widgets kept %v", f.featureOf(1), f.featureExists(widgets))
	}
	f.mustRespond(f.entry(ChangePullPlaced, 3), Response{Action: ResponseWrong, Target: TargetNew})
	if f.featureOf(3) == widgets || f.featureExists(widgets) {
		t.Fatalf("pull request 3 in %s; widgets is not started by #3, kept %v", f.featureOf(3), f.featureExists(widgets))
	}
}

const wrongNote = "Secret note: this belongs with the sync work"

// Wrong with Put it in… records the rejection with who, when, the item,
// the rejected and the final feature and the note, and puts the pull
// request in the target, pinned; the note is never answered.
func TestRespondWrongPutIn(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	if _, err := f.respond(placed, Response{Action: ResponseWrong, Target: widgets}); !errors.Is(err, ErrResponse) {
		t.Fatalf("put back in the rejected feature: %v", err)
	}
	f.mustRespond(placed, Response{Action: ResponseWrong, Target: sync, Note: wrongNote})
	var kind, item, rejected, note, login string
	var final sql.NullString
	var at int64
	var retry bool
	if err := f.store.db.QueryRow(`SELECT kind, item, rejected_feature, final_feature, note, login, at, retry FROM feature_rejection`).
		Scan(&kind, &item, &rejected, &final, &note, &login, &at, &retry); err != nil {
		t.Fatal(err)
	}
	if kind != kindPull || item != "3" || rejected != widgets || final.String != sync || note != wrongNote || login != "paul" || at != f.clock.now.UnixMilli() || retry {
		t.Fatalf("rejection %s %s %s %v %q %s %d %v", kind, item, rejected, final, note, login, at, retry)
	}
	if f.featureOf(3) != sync || !f.pinnedPull(3) {
		t.Fatalf("pull request 3 in %s, pinned %v", f.featureOf(3), f.pinnedPull(3))
	}
	if r := f.response(placed, ChangeWrong); strings.Contains(string(r.Detail), "Secret") || strings.Contains(r.Reason, "Secret") {
		t.Fatalf("the note is in the record: %+v", r)
	}
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}}}).Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/timeline/areas/changes?repository="+repo, nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "Secret") || !strings.Contains(w.Body.String(), `"wrong"`) {
		t.Fatalf("changes: %d %s", w.Code, w.Body)
	}
}

// Wrong with a retry takes the pull request out of the feature and asks
// the model to place it again without it, which wakes the feature log; no
// model call, placement, text or consolidation, ever reads the note.
func TestRespondWrongRetry(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	woken, changed := 0, 0
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }, Changed: func() { changed++ }, Wake: func() { woken++ }}).Handler()
	placed := f.entry(ChangePullPlaced, 3)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/timeline/areas/changes/"+placed.ID+"/respond",
		strings.NewReader(`{"action":"wrong","retry":true,"note":"`+wrongNote+`"}`)))
	if w.Code != 200 || woken != 1 || changed != 1 || strings.Contains(w.Body.String(), "Secret") {
		t.Fatalf("respond: %d %s, woken %d, changed %d", w.Code, w.Body, woken, changed)
	}
	var answer struct{ Change AreaChange }
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.Change.ID != placed.ID || len(answer.Change.Responses) != 1 ||
		answer.Change.Responses[0].Kind != ChangeWrong {
		t.Fatalf("answer %+v (%v)", answer, err)
	}
	var final sql.NullString
	var retry bool
	if err := f.store.db.QueryRow(`SELECT final_feature, retry FROM feature_rejection`).Scan(&final, &retry); err != nil || final.Valid || !retry {
		t.Fatalf("rejection final %v retry %v (%v)", final, retry, err)
	}
	if f.featureOf(3) != "" || f.pinnedPull(3) {
		t.Fatalf("pull request 3 in %q, pinned %v", f.featureOf(3), f.pinnedPull(3))
	}
	if got := f.pending(); !slices.Equal(got, []string{"retry:3"}) {
		t.Fatalf("pending = %v", got)
	}
	var inputs []string
	f.backend.assign = pickTitle(&inputs, "Widget sync")
	f.assign(FeatureOptions{})
	if f.featureOf(3) != sync || len(inputs) != 1 || offered(t, inputs[0], "Widgets") {
		t.Fatalf("retry placed 3 in %s; inputs %v", f.featureOf(3), inputs)
	}
	if err := f.store.db.QueryRow(`SELECT final_feature FROM feature_rejection`).Scan(&final); err != nil || final.String != sync {
		t.Fatalf("final %v (%v)", final, err)
	}
	// Text and consolidation read no note either.
	var texts, merges []string
	f.backend.text = func() (string, error) {
		texts = append(texts, f.backend.textInput)
		return `{"title":"Widget export","description":"Lets people export widgets.","digest":"Exports widgets.","key_decisions":[]}`, nil
	}
	f.backend.merge = func(user string) (string, error) { merges = append(merges, user); return `{"groups":[]}`, nil }
	f.clock.now = f.clock.now.Add(time.Hour)
	f.summarize(FeatureOptions{Manual: true})
	f.consolidate(FeatureOptions{Manual: true})
	if len(texts) == 0 || len(merges) == 0 {
		t.Fatalf("texts %d, merges %d", len(texts), len(merges))
	}
	for _, user := range slices.Concat(inputs, texts, merges) {
		if strings.Contains(user, "Secret") {
			t.Fatalf("the note reached the model: %s", user)
		}
	}
	_ = widgets
}

// mergedPair consolidates B (pull request 2 and a session) into A, with C
// merged into B before and A split from Z, and returns the merge record.
func (f *featureFixture) mergedPair() AreaChange {
	f.t.Helper()
	version := f.live()
	f.pull(1, "One", t0, "h1", []string{"a.go"})
	f.pull(2, "Two", t0, "h2", []string{"a.go"})
	f.feature(version, "A", 1)
	f.feature(version, "B", 2)
	f.feature(version, "C")
	f.exec(`UPDATE feature SET merged_into='B' WHERE id='C'`)
	f.exec(`INSERT INTO feature_session(version_id, repository, agent, session_id, feature_id, assigned_at) VALUES (?,?,'claude-code','s1','B',7)`, version, repo)
	f.exec(`UPDATE feature SET split_from='Z', split_at=5 WHERE id='A'`)
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(f.t, user)
		if refs["Feature A"] == "" || refs["Feature B"] == "" {
			return `{"groups":[]}`, nil
		}
		return mergeReply(refs["Feature A"], refs["Feature B"]), nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 1 {
		f.t.Fatalf("report = %+v", got)
	}
	return f.entry(ChangeFeatureMerged, 0)
}

// Undo of a merge separates the features as they were, holds them apart
// and pins the duplicate's pull requests; Keep pins them in the survivor;
// Move is refused; a merge changed since cannot be undone.
func TestRespondMerge(t *testing.T) {
	t.Run("undo", func(t *testing.T) {
		f := newFeatureFixture(t)
		merged := f.mergedPair()
		if _, err := f.respond(merged, Response{Action: ResponseMove, Target: "A"}); !errors.Is(err, ErrResponse) {
			t.Fatalf("move: %v", err)
		}
		f.mustRespond(merged, Response{Action: ResponseWrong, Note: wrongNote})
		var into, aliasInto sql.NullString
		var session, splitFrom string
		var splitAt, assignedAt int64
		_ = f.store.db.QueryRow(`SELECT merged_into FROM feature WHERE id='B'`).Scan(&into)
		_ = f.store.db.QueryRow(`SELECT merged_into FROM feature WHERE id='C'`).Scan(&aliasInto)
		_ = f.store.db.QueryRow(`SELECT feature_id, assigned_at FROM feature_session WHERE session_id='s1'`).Scan(&session, &assignedAt)
		_ = f.store.db.QueryRow(`SELECT split_from, split_at FROM feature WHERE id='A'`).Scan(&splitFrom, &splitAt)
		if into.Valid || aliasInto.String != "B" || session != "B" || assignedAt != 7 || splitFrom != "Z" || splitAt != 5 {
			t.Fatalf("merged_into %v, C into %v, session in %s at %d, split %s %d", into, aliasInto, session, assignedAt, splitFrom, splitAt)
		}
		if f.featureOf(2) != "B" || f.assignedBy(2) != assignedByAssigner || !f.pinnedPull(2) {
			t.Fatalf("pull request 2 in %s by %s, pinned %v", f.featureOf(2), f.assignedBy(2), f.pinnedPull(2))
		}
		var kind, item, rejected, note string
		if err := f.store.db.QueryRow(`SELECT kind, item, rejected_feature, note FROM feature_rejection`).Scan(&kind, &item, &rejected, &note); err != nil ||
			kind != kindFeature || item != "B" || rejected != "A" || note != wrongNote {
			t.Fatalf("rejection %s %s %s %q (%v)", kind, item, rejected, note, err)
		}
		f.response(merged, ChangeWrong)
		// Held apart from now on, and no longer as the merge left it.
		f.clock.now = f.clock.now.Add(8 * 24 * time.Hour)
		if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 0 || got.HeldMerges != 1 {
			t.Fatalf("again: %+v", got)
		}
		if _, err := f.respond(merged, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("a second undo: %v", err)
		}
	})
	t.Run("keep", func(t *testing.T) {
		f := newFeatureFixture(t)
		merged := f.mergedPair()
		f.mustRespond(merged, Response{Action: ResponseKeep})
		if f.featureOf(2) != "A" || !f.pinnedPull(2) {
			t.Fatalf("pull request 2 in %s, pinned %v", f.featureOf(2), f.pinnedPull(2))
		}
		f.response(merged, ChangeKept)
	})
	t.Run("changed since", func(t *testing.T) {
		f := newFeatureFixture(t)
		merged := f.mergedPair()
		f.exec(`UPDATE feature_pull SET feature_id='Z' WHERE number=2`)
		if _, err := f.respond(merged, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo: %v", err)
		}
		if f.featureOf(2) != "Z" || len(f.entry(ChangeFeatureMerged, 0).Responses) != 0 {
			t.Fatalf("a refused undo changed something")
		}
	})
}

// splitFeature splits A (32 pull requests) into a part with 1 to 12 and A
// with the rest, and returns the part and the split record.
func (f *featureFixture) splitPair() (string, AreaChange) {
	f.t.Helper()
	version := f.live()
	var numbers []int
	for i := 1; i <= 32; i++ {
		f.pull(i, fmt.Sprintf("Change %d", i), t0.Add(time.Duration(i)*time.Hour), fmt.Sprintf("h%d", i), []string{"a.go"})
		numbers = append(numbers, i)
	}
	f.feature(version, "A", numbers...)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	f.backend.split = func(string) (string, error) {
		var first, second []string
		for i := 1; i <= 32; i++ {
			if i <= 12 {
				first = append(first, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			} else {
				second = append(second, fmt.Sprintf("%q", fmt.Sprintf("P%d", i)))
			}
		}
		return `{"parts":[{"title":"Small","description":"The small part.","pull_requests":[` + strings.Join(first, ",") +
			`]},{"title":"Large","description":"The large part.","pull_requests":[` + strings.Join(second, ",") + `]}]}`, nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Split != 1 {
		f.t.Fatalf("report = %+v", got)
	}
	return f.featureOf(1), f.entry(ChangeFeatureSplit, 0)
}

// Undo of a split puts it back together, pinned, deletes the part and
// restores the feature's text; Keep pins each part; Wrong and Move are
// refused; a part changed since cannot be undone.
func TestRespondSplit(t *testing.T) {
	t.Run("undo", func(t *testing.T) {
		f := newFeatureFixture(t)
		part, split := f.splitPair()
		for _, action := range []string{ResponseWrong, ResponseMove} {
			if _, err := f.respond(split, Response{Action: action, Target: "A"}); !errors.Is(err, ErrResponse) {
				t.Fatalf("%s: %v", action, err)
			}
		}
		f.mustRespond(split, Response{Action: ResponseUndo})
		var title string
		_ = f.store.db.QueryRow(`SELECT title FROM feature WHERE id='A'`).Scan(&title)
		if f.featureOf(1) != "A" || f.featureOf(32) != "A" || f.featureExists(part) || title != "Feature A" || !f.pinnedPull(1) || !f.pinnedPull(32) {
			t.Fatalf("1 in %s, part kept %v, title %q", f.featureOf(1), f.featureExists(part), title)
		}
		f.response(split, ChangeUndone)
		// The pins keep it whole on the next split.
		f.clock.now = f.clock.now.Add(8 * 24 * time.Hour)
		if got := f.consolidate(FeatureOptions{Manual: true}); got.Split != 0 || f.featureOf(1) != "A" {
			t.Fatalf("again: %+v", got)
		}
	})
	t.Run("keep", func(t *testing.T) {
		f := newFeatureFixture(t)
		part, split := f.splitPair()
		f.mustRespond(split, Response{Action: ResponseKeep})
		if f.featureOf(1) != part || !f.pinnedPull(1) || !f.pinnedPull(32) {
			t.Fatalf("1 in %s", f.featureOf(1))
		}
	})
	t.Run("changed since", func(t *testing.T) {
		f := newFeatureFixture(t)
		part, split := f.splitPair()
		f.exec(`UPDATE feature_pull SET feature_id='A' WHERE number=1`)
		if _, err := f.respond(split, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo: %v", err)
		}
		if !f.featureExists(part) {
			t.Fatal("a refused undo deleted the part")
		}
	})
}

// A person can rename and describe a feature: each pinned and a record,
// and kept when its text is written again.
func TestFeatureEditRoute(t *testing.T) {
	f := newFeatureFixture(t)
	feature := f.placed()
	changed := 0
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }, Changed: func() { changed++ }}).Handler()
	do := func(target, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("PATCH", target, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("PATCH %s: %d %s", target, w.Code, w.Body)
		}
		return w.Body.String()
	}
	do("/api/timeline/features/"+feature, `{"title":"CSV export","description":"Download widgets as CSV."}`, 200)
	if body := do("/api/timeline/features/"+feature, `{"title":" "}`, 400); !strings.Contains(body, `"message":"A title of 1 to`) {
		t.Fatalf("error %s", body)
	}
	do("/api/timeline/features/nope", `{"title":"X"}`, 404)
	if changed != 1 {
		t.Fatalf("changed %d", changed)
	}
	var kinds []string
	for _, c := range f.changes() {
		if c.Actor == ActorPerson {
			kinds = append(kinds, c.Kind)
			if c.Login != "paul" {
				t.Fatalf("record %+v", c)
			}
		}
	}
	if !slices.Equal(kinds, []string{ChangeFeatureRenamed, ChangeFeatureDescribed}) && !slices.Equal(kinds, []string{ChangeFeatureDescribed, ChangeFeatureRenamed}) {
		t.Fatalf("kinds %v", kinds)
	}
	f.clock.now = f.clock.now.Add(time.Hour)
	f.markAll(feature)
	f.summarize(FeatureOptions{Manual: true})
	var title, description, pinned string
	_ = f.store.db.QueryRow(`SELECT title, description, pinned_json FROM feature WHERE id=?`, feature).Scan(&title, &description, &pinned)
	if title != "CSV export" || description != "Download widgets as CSV." || pinned != `["description","title"]` {
		t.Fatalf("after the text: %q %q %s", title, description, pinned)
	}
}

// The respond route: a 404 for an unknown record, a 400 with why for a
// response that cannot be made, a 409 with what changed for a stale one.
func TestRespondRoute(t *testing.T) {
	f := newFeatureFixture(t)
	f.threePulls()
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }}).Handler()
	do := func(id, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/timeline/areas/changes/"+id+"/respond", strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("respond %s: %d %s", body, w.Code, w.Body)
		}
		return w.Body.String()
	}
	placed := f.entry(ChangePullPlaced, 3)
	do("nope", `{"action":"keep"}`, 404)
	if body := do(placed.ID, `{"action":"maybe"}`, 400); !strings.Contains(body, `"message":"The action is keep`) {
		t.Fatalf("error %s", body)
	}
	do(placed.ID, `{"action":"undo"}`, 200)
	if body := do(placed.ID, `{"action":"undo"}`, 409); !strings.Contains(body, `"message":"Pull request #3 has moved since"`) {
		t.Fatalf("error %s", body)
	}
	responses := f.entry(ChangePullPlaced, 3).Responses
	if len(responses) != 1 {
		t.Fatalf("responses %+v", responses)
	}
	do(responses[0].ID, `{"action":"keep"}`, 400)
}

// Areas: Keep pins the model's change, Undo applies its inverse, pinned,
// and Wrong and Move put its paths in another area; the code's changes
// take Keep only.
func TestRespondAreaEntries(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
	byArea, area := f.areaRecord, f.area
	created := byArea(ChangeCreate, reviews)
	f.mustRespond(created, Response{Action: ResponseKeep})
	if got := area(reviews).Pinned; !slices.Equal(got, []string{PinDescription, PinName, PinParent, PinPaths, PinState}) {
		t.Fatalf("pinned %v", got)
	}
	f.response(created, ChangeKept)
	if _, err := f.respond(byArea(ChangeCreate, inbox), Response{Action: ResponseWrong, Retry: true}); !errors.Is(err, ErrResponse) {
		t.Fatalf("an area retry: %v", err)
	}
	// Wrong: the inbox area's paths belong in Reviews.
	f.mustRespond(byArea(ChangeCreate, inbox), Response{Action: ResponseWrong, Target: reviews, Note: wrongNote})
	if a := area(inbox); a.State != AreaRetired || a.MergedInto != reviews || !slices.Contains(area(reviews).Paths, "app/inbox") {
		t.Fatalf("inbox %+v, reviews %+v", a, area(reviews))
	}
	var kind, rejected, final, note string
	if err := f.store.db.QueryRow(`SELECT kind, rejected_feature, final_feature, note FROM feature_rejection`).Scan(&kind, &rejected, &final, &note); err != nil ||
		kind != kindArea || rejected != inbox || final != reviews || note != wrongNote {
		t.Fatalf("rejection %s %s %s %q (%v)", kind, rejected, final, note, err)
	}
	if f.primary("inbox") != reviews {
		t.Fatalf("the inbox feature is in %s", f.primary("inbox"))
	}
	// Neither a retired area nor one a person kept is undone.
	for _, c := range []AreaChange{byArea(ChangeCreate, inbox), created} {
		if _, err := f.respond(c, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo of %s: %v", c.Area, err)
		}
	}
	// The code's records take Keep only.
	i := slices.IndexFunc(f.changes(), func(c AreaChange) bool { return c.Actor == ActorCode })
	if i < 0 {
		t.Fatalf("no record by the code in %+v", f.changes())
	}
	followed := f.changes()[i]
	if _, err := f.respond(followed, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponse) {
		t.Fatalf("undo of the code's record: %v", err)
	}
	f.mustRespond(followed, Response{Action: ResponseKeep})
	f.response(followed, ChangeKept)
}

func (f *featureFixture) areaRecord(kind, area string) AreaChange {
	f.t.Helper()
	for _, c := range f.changes() {
		if c.Kind == kind && c.Area == area {
			return c
		}
	}
	f.t.Fatalf("no %s record of %s", kind, area)
	return AreaChange{}
}

func (f *featureFixture) area(id string) FeatureArea {
	f.t.Helper()
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	for _, a := range list {
		if a.ID == id {
			return a
		}
	}
	f.t.Fatalf("no area %s", id)
	return FeatureArea{}
}

// Undo of an area the model created retires it, unless it changed since:
// its paths, an area merged into it.
func TestRespondUndoCreatedArea(t *testing.T) {
	for name, change := range map[string]func(f *featureFixture, reviews, inbox string){
		"unchanged": func(*featureFixture, string, string) {},
		"paths": func(f *featureFixture, _, inbox string) {
			f.exec(`UPDATE feature_area SET paths_json='["app/inbox","lib"]' WHERE id=?`, inbox)
		},
		"merged into": func(f *featureFixture, reviews, inbox string) {
			f.exec(`UPDATE feature_area SET state='retired', merged_into=? WHERE id=?`, inbox, reviews)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, clone, _ := areaSetup(t)
			f.areas(clone)
			reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
			change(f, reviews, inbox)
			_, err := f.respond(f.areaRecord(ChangeCreate, inbox), Response{Action: ResponseUndo})
			if name == "unchanged" {
				if err != nil || f.area(inbox).State != AreaRetired || !slices.Contains(f.area(inbox).Pinned, PinState) {
					t.Fatalf("undo: %v, inbox %+v", err, f.area(inbox))
				}
				return
			}
			if !errors.Is(err, ErrResponseStale) || f.area(inbox).State != AreaActive {
				t.Fatalf("undo: %v, inbox %+v", err, f.area(inbox))
			}
		})
	}
}

// Wrong on an area the model created merges only the paths it still holds
// into the target: a path a person moved since stays where it is.
func TestRespondWrongCreatedAreaKeepsMovedPaths(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	reviews, inbox := f.areaID("Reviews"), f.areaID("Inbox")
	mail, err := f.store.CreateArea(context.Background(), repo, "paul", "Mail", "", []string{"app/inbox"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.mustRespond(f.areaRecord(ChangeCreate, inbox), Response{Action: ResponseWrong, Target: reviews})
	if slices.Contains(f.area(reviews).Paths, "app/inbox") || !slices.Equal(f.area(mail.ID).Paths, []string{"app/inbox"}) || f.area(inbox).State != AreaRetired {
		t.Fatalf("reviews %v, mail %v", f.area(reviews).Paths, f.area(mail.ID).Paths)
	}
}

// Undo of the model's split of a large area gives the paths back while
// they are where it put them; a split takes Move but no Wrong.
func TestRespondUndoAreaSplit(t *testing.T) {
	f := newFeatureFixture(t)
	ctx := context.Background()
	big, err := f.store.CreateArea(ctx, repo, "paul", "Big", "", []string{"x", "y", "z"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	split, err := f.store.CreateArea(ctx, repo, "paul", "Part", "", []string{"y", "z"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.store.CreateArea(ctx, repo, "paul", "Other", "", []string{"o"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.inTx(ctx, func(tx *sql.Tx) error {
		return addChange(ctx, tx, repo, AreaChange{Kind: ChangeSplit, Actor: ActorModel, Area: big.ID, Reason: "too much"},
			map[string]any{"removed": []string{"y", "z"}, "to": map[string]string{"y": split.ID, "z": split.ID}}, f.clock.now)
	}); err != nil {
		t.Fatal(err)
	}
	record := f.areaRecord(ChangeSplit, big.ID)
	if _, err := f.respond(record, Response{Action: ResponseWrong, Target: other.ID}); !errors.Is(err, ErrResponse) {
		t.Fatalf("wrong: %v", err)
	}
	// z moved on since.
	if err := f.store.UpdateArea(ctx, other.ID, "paul", AreaUpdate{AddPaths: []string{"z"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.respond(record, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo after z moved: %v", err)
	}
	if err := f.store.UpdateArea(ctx, split.ID, "paul", AreaUpdate{AddPaths: []string{"z"}}); err != nil {
		t.Fatal(err)
	}
	f.mustRespond(record, Response{Action: ResponseUndo})
	if !slices.Equal(f.area(big.ID).Paths, []string{"x", "y", "z"}) || len(f.area(split.ID).Paths) != 0 {
		t.Fatalf("big %v, part %v", f.area(big.ID).Paths, f.area(split.ID).Paths)
	}
}

// The model's paths added to an area can be undone or moved to another.
func TestRespondAreaPaths(t *testing.T) {
	f := newFeatureFixture(t)
	write := func(c AreaChange, detail map[string]any) AreaChange {
		t.Helper()
		if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
			return addChange(context.Background(), tx, repo, c, detail, f.clock.now)
		}); err != nil {
			t.Fatal(err)
		}
		return f.changes()[0]
	}
	var one, two FeatureArea
	var err error
	if one, err = f.store.CreateArea(context.Background(), repo, "paul", "One", "", []string{"a", "b"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if two, err = f.store.CreateArea(context.Background(), repo, "paul", "Two", "", []string{"c"}, "", ""); err != nil {
		t.Fatal(err)
	}
	added := write(AreaChange{Kind: ChangePaths, Actor: ActorModel, Area: one.ID, Reason: "b too"}, map[string]any{"added": []string{"b"}})
	f.mustRespond(added, Response{Action: ResponseMove, Target: two.ID})
	list, _ := f.store.FeatureAreas(context.Background(), repo)
	paths := map[string][]string{}
	for _, a := range list {
		paths[a.Name] = a.Paths
	}
	if !slices.Equal(paths["One"], []string{"a"}) || !slices.Equal(paths["Two"], []string{"b", "c"}) {
		t.Fatalf("paths %v", paths)
	}
	f.response(added, ChangeMoved)
	if _, err := f.respond(added, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo of paths moved since: %v", err)
	}
	added = write(AreaChange{Kind: ChangePaths, Actor: ActorModel, Area: two.ID, Reason: "d"}, map[string]any{"added": []string{"d"}})
	f.exec(`UPDATE feature_area SET paths_json='["b","c","d"]' WHERE id=?`, two.ID)
	f.mustRespond(added, Response{Action: ResponseUndo})
	list, _ = f.store.FeatureAreas(context.Background(), repo)
	for _, a := range list {
		if a.ID == two.ID && !slices.Equal(a.Paths, []string{"b", "c"}) {
			t.Fatalf("two %+v", a)
		}
	}
}

// A person's answer while the model is asked wins: the model's reply then
// writes nothing for a pull request pinned meanwhile, nor for a retry
// whose rejection a person closed.
func TestPlacementYieldsToAPersonMidCall(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync, version := f.twoFeatures()
	f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h3", []string{"a", "b"})
	f.backend.assign = func(string) (string, error) {
		f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, login, at) VALUES (?,?,3,'paul',0)`, version, repo)
		return choose("new", "", "Other"), nil
	}
	before := len(f.changes())
	f.assign(FeatureOptions{})
	var others int
	_ = f.store.db.QueryRow(`SELECT count(*) FROM feature WHERE title='Other'`).Scan(&others)
	if f.featureOf(3) != "" || others != 0 || len(f.changes()) != before {
		t.Fatalf("pull request 3 in %q, %d new features, %d records", f.featureOf(3), others, len(f.changes())-before)
	}
	// A retry a person answered with Put it in… meanwhile.
	f.exec(`DELETE FROM feature_pull_pin`)
	f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,3,?,'assigner',0)`, version, repo, widgets)
	retry := f.reject(3, widgets, true)
	f.exec(`DELETE FROM feature_pull WHERE number=3`)
	var inputs []string
	pick := pickTitle(&inputs, "Widget sync")
	f.backend.assign = func(user string) (string, error) {
		f.exec(`UPDATE feature_rejection SET final_feature='' WHERE id=?`, retry)
		return pick(user)
	}
	f.assign(FeatureOptions{})
	if len(inputs) != 1 || f.featureOf(3) != "" {
		t.Fatalf("inputs %d, pull request 3 in %q (sync %s)", len(inputs), f.featureOf(3), sync)
	}
}

// Move after Wrong with a retry ends the retry in the person's target.
func TestRespondMoveEndsRetry(t *testing.T) {
	f := newFeatureFixture(t)
	_, sync := f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	f.mustRespond(placed, Response{Action: ResponseWrong, Retry: true})
	f.mustRespond(placed, Response{Action: ResponseMove, Target: sync})
	var final sql.NullString
	if err := f.store.db.QueryRow(`SELECT final_feature FROM feature_rejection`).Scan(&final); err != nil || final.String != sync {
		t.Fatalf("final %v (%v)", final, err)
	}
	if got := f.pending(); len(got) != 0 || f.featureOf(3) != sync {
		t.Fatalf("pending %v, pull request 3 in %s", got, f.featureOf(3))
	}
}

// Wrong is refused once the pull request left the feature the change put it
// in; Keep and Wrong follow that feature into one it was merged into.
func TestRespondWrongNeedsThePlacement(t *testing.T) {
	f := newFeatureFixture(t)
	widgets, sync := f.threePulls()
	placed := f.entry(ChangePullPlaced, 3)
	f.exec(`UPDATE feature SET merged_into=? WHERE id=?`, sync, widgets)
	f.exec(`UPDATE feature_pull SET feature_id=? WHERE feature_id=?`, sync, widgets)
	if _, err := f.respond(placed, Response{Action: ResponseWrong, Target: sync}); !errors.Is(err, ErrResponse) {
		t.Fatalf("wrong into the feature it was merged into: %v", err)
	}
	f.mustRespond(placed, Response{Action: ResponseKeep})
	f.exec(`UPDATE feature_pull SET feature_id='elsewhere' WHERE number=3`)
	for _, r := range []Response{{Action: ResponseWrong, Retry: true}, {Action: ResponseWrong, Target: TargetNone}} {
		if _, err := f.respond(placed, r); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("%+v: %v", r, err)
		}
	}
	var n int
	_ = f.store.db.QueryRow(`SELECT count(*) FROM feature_rejection`).Scan(&n)
	if n != 0 || f.featureOf(3) != "elsewhere" {
		t.Fatalf("%d rejections, pull request 3 in %s", n, f.featureOf(3))
	}
}

// Undo of a split points scope context the split gave a part back at the
// feature.
func TestRespondUndoSplitRehomesScopes(t *testing.T) {
	f := newFeatureFixture(t)
	part, split := f.splitPair()
	f.exec(`INSERT INTO feature_scope_target(scope_id, version_id, repository, target_id, state, reason, source_json) VALUES ('s1',?,?,?,'active','','{}')`, f.live(), repo, part)
	f.mustRespond(split, Response{Action: ResponseUndo})
	var target string
	if err := f.store.db.QueryRow(`SELECT target_id FROM feature_scope_target WHERE scope_id='s1'`).Scan(&target); err != nil || target != "A" {
		t.Fatalf("target %q (%v)", target, err)
	}
}

// PATCH on a merged feature edits the one it was merged into; an empty or
// unchanged edit changes nothing.
func TestFeatureEditMergedAndUnchanged(t *testing.T) {
	f := newFeatureFixture(t)
	version := f.live()
	f.feature(version, "A")
	f.feature(version, "B")
	f.exec(`UPDATE feature SET merged_into='A' WHERE id='B'`)
	changed := 0
	handler := (&Timeline{Store: f.store, Registry: timelineRegistry{prefs: repos.DefaultPreferences(), list: []repos.Repository{{Repository: repo}}},
		Login: func(context.Context) string { return "paul" }, Changed: func() { changed++ }}).Handler()
	do := func(body string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/timeline/features/B", strings.NewReader(body)))
		var answer map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &answer); w.Code != 200 || err != nil {
			t.Fatalf("PATCH %s: %d %s", body, w.Code, w.Body)
		}
		return answer
	}
	if got := do(`{"title":"Renamed"}`); got["id"] != "A" || got["title"] != "Renamed" {
		t.Fatalf("answer %v", got)
	}
	for _, body := range []string{``, `{}`, `{"title":"Renamed","description":"Does A."}`} {
		do(body)
	}
	if n := len(f.changes()); changed != 1 || n != 1 {
		t.Fatalf("changed %d, records %d", changed, n)
	}
}

// A pull request Wrong took out of a feature and the retry put in another
// holds the two apart: consolidation does not merge the first into the
// second.
func TestRespondRetryHoldsTheFeaturesApart(t *testing.T) {
	f := newFeatureFixture(t)
	f.threePulls()
	f.mustRespond(f.entry(ChangePullPlaced, 3), Response{Action: ResponseWrong, Retry: true})
	var inputs []string
	f.backend.assign = pickTitle(&inputs, "Widget sync")
	f.assign(FeatureOptions{})
	f.backend.merge = func(user string) (string, error) {
		refs := mergeRefs(t, user)
		return mergeReply(refs["Widget sync"], refs["Widgets"]), nil
	}
	if got := f.consolidate(FeatureOptions{Manual: true}); got.Merged != 0 || got.HeldMerges != 1 {
		t.Fatalf("report = %+v", got)
	}
}

// Keep of a split or a merge pins what is still where it put it, whatever
// changed since.
func TestRespondKeepAfterLaterChanges(t *testing.T) {
	t.Run("split", func(t *testing.T) {
		f := newFeatureFixture(t)
		part, split := f.splitPair()
		f.pull(33, "Change 33", t0, "h33", []string{"a.go"})
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,33,?,'assigner',0)`, f.live(), repo, part)
		f.exec(`UPDATE feature_pull SET feature_id='A' WHERE number=12`)
		title := "Renamed part"
		if _, err := f.store.EditFeature(context.Background(), part, "paul", FeatureEdit{Title: &title}); err != nil {
			t.Fatal(err)
		}
		f.mustRespond(split, Response{Action: ResponseKeep})
		if !f.pinnedPull(1) || !f.pinnedPull(32) || f.pinnedPull(12) || f.pinnedPull(33) {
			t.Fatalf("pins 1 %v, 32 %v, 12 %v, 33 %v", f.pinnedPull(1), f.pinnedPull(32), f.pinnedPull(12), f.pinnedPull(33))
		}
		f.response(split, ChangeKept)
	})
	t.Run("merge", func(t *testing.T) {
		f := newFeatureFixture(t)
		merged := f.mergedPair()
		f.exec(`UPDATE feature_pull SET feature_id='Z' WHERE number=2`)
		f.mustRespond(merged, Response{Action: ResponseKeep})
		if f.pinnedPull(2) {
			t.Fatal("a pull request no longer in the survivor was pinned")
		}
		f.response(merged, ChangeKept)
	})
}

// A placement in flight when a person marks the pull request wrong is not
// written and is reported as held: whatever it names while their retry is
// open, nor into a feature they rejected it from, also one that feature was
// merged into during the call.
func TestPlacementYieldsToWrongMidCall(t *testing.T) {
	type fixture struct {
		*featureFixture
		widgets, sync string
		placed        AreaChange
	}
	wrongRetry := func(f fixture) { f.mustRespond(f.placed, Response{Action: ResponseWrong, Retry: true}) }
	for _, c := range []struct {
		name string
		// before runs before the call and during while the model is asked.
		before, during func(fixture)
		// reply is the title the model picks: a candidate's, else a new
		// feature's.
		reply string
		// pending is what is placed next.
		pending []string
	}{
		{name: "retry, the rejected feature", during: wrongRetry, reply: "Widgets", pending: []string{"retry:3"}},
		{name: "retry, another feature", during: wrongRetry, reply: "Widget sync", pending: []string{"retry:3"}},
		{name: "retry, a new feature", during: wrongRetry, reply: "Other", pending: []string{"retry:3"}},
		{name: "rejected only", during: func(f fixture) {
			f.exec(`DELETE FROM feature_pull WHERE number=3`)
			f.reject(3, f.widgets, false)
		}, reply: "Widgets", pending: []string{"opened:3"}},
		{name: "rejected feature merged into the chosen one", before: func(f fixture) {
			f.exec(`DELETE FROM feature_pull WHERE number=3`)
			f.reject(3, f.widgets, false)
		}, during: func(f fixture) {
			f.exec(`UPDATE feature SET merged_into=? WHERE id=?`, f.sync, f.widgets)
		}, reply: "Widget sync", pending: []string{"opened:3"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := fixture{featureFixture: newFeatureFixture(t)}
			f.widgets, f.sync = f.threePulls()
			f.placed = f.entry(ChangePullPlaced, 3)
			f.pull(3, "Export more widgets", t0.Add(3*time.Minute), "h4", []string{"x", "y", "z"})
			if c.before != nil {
				c.before(f)
			}
			records := len(f.changes())
			var inputs []string
			pick := pickTitle(&inputs, c.reply)
			f.backend.assign = func(user string) (string, error) {
				c.during(f)
				return pick(user)
			}
			report := f.assign(FeatureOptions{})
			if len(inputs) != 1 || offered(t, inputs[0], c.reply) != (c.reply != "Other") {
				t.Fatalf("%d calls, %q offered wrongly: %v", len(inputs), c.reply, inputs)
			}
			if len(report.Items) != 1 || report.Items[0].Outcome != FeatureHeld || report.Items[0].Feature != "" || report.Items[0].FeatureTitle != "" {
				t.Fatalf("report = %+v", report.Items)
			}
			var others int
			_ = f.store.db.QueryRow(`SELECT count(*) FROM feature WHERE title='Other'`).Scan(&others)
			if f.featureOf(3) != "" || others != 0 || len(f.changes()) != records {
				t.Fatalf("pull request 3 in %q, %d new features, %d new records", f.featureOf(3), others, len(f.changes())-records)
			}
			if got := f.pending(); !slices.Equal(got, c.pending) {
				t.Fatalf("pending = %v, want %v", got, c.pending)
			}
		})
	}
}

// A build goes on past a pull request held by a person's choice.
func TestBuildSkipsAHeldPlacement(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(30 * 24 * time.Hour)
	f.history(10)
	f.backend.merge = func(string) (string, error) { return `{"groups":[]}`, nil }
	f.backend.batch = func(user string) (string, error) {
		f.exec(`INSERT OR IGNORE INTO feature_pull_pin(version_id, repository, number, login, at)
SELECT id, repository, 7, 'paul', 0 FROM feature_version WHERE state=?`, VersionBuilding)
		return batchReply(t, user, ""), nil
	}
	report := f.build(BuildOptions{})
	if !report.Current || report.Placed != 9 || report.Skipped != 1 || report.Failed != 0 || f.featureOf(7) != "" {
		t.Fatalf("report = %+v", report)
	}
}

// splitAreas applies a suggestion that moves site/src and lib from the
// large area Big to Site, which holds site/src through site already, and
// docs to Guides, and returns the areas and the split's record. None is
// pinned.
func (f *featureFixture) splitAreas() (big, site, guides string, split AreaChange) {
	f.t.Helper()
	ctx := context.Background()
	big, site, guides = "area_big", "area_site", "area_guides"
	if err := f.store.inTx(ctx, func(tx *sql.Tx) error {
		return errors.Join(
			saveArea(ctx, tx, FeatureArea{ID: big, Repository: repo, Name: "Big", Paths: []string{"core", "docs", "lib", "site/src"}, State: AreaActive}, f.clock.now),
			saveArea(ctx, tx, FeatureArea{ID: site, Repository: repo, Name: "Site", Paths: []string{"site"}, State: AreaActive}, f.clock.now),
			saveArea(ctx, tx, FeatureArea{ID: guides, Repository: repo, Name: "Guides", Paths: []string{"guides"}, State: AreaActive}, f.clock.now))
	}); err != nil {
		f.t.Fatal(err)
	}
	f.suggest(big, areas.Suggested{ID: site, Paths: []string{"site/src", "lib"}}, areas.Suggested{ID: guides, Paths: []string{"docs"}})
	split = f.areaRecord(ChangeSplit, big)
	if got := f.area(site).Paths; !slices.Equal(got, []string{"lib", "site"}) {
		f.t.Fatalf("site %v", got)
	}
	return big, site, guides, split
}

// suggest applies a suggestion with the area large.
func (f *featureFixture) suggest(large string, suggested ...areas.Suggested) {
	f.t.Helper()
	ctx := context.Background()
	plan := areaPlan{has: func(string) bool { return true }, large: map[string]bool{large: true}, version: f.live(),
		who: AreaChange{Actor: ActorModel}, now: f.clock.now}
	if err := f.store.areaEdit(ctx, repo, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		_, _, err := plan.apply(ctx, tx, repo, byID, areas.Reply{Areas: suggested})
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

// Keep on the model's split of a large area pins the paths of the area and
// of each area they went to, also where a folder above holds one, so a
// later suggestion leaves them there. Undo gives them all back. Both are
// refused once a path moved away.
func TestRespondAreaSplitAsApplied(t *testing.T) {
	t.Run("keep", func(t *testing.T) {
		f := newFeatureFixture(t)
		big, site, guides, split := f.splitAreas()
		f.mustRespond(split, Response{Action: ResponseKeep})
		for _, id := range []string{big, site, guides} {
			if a := f.area(id); !slices.Equal(a.Pinned, []string{PinPaths}) {
				t.Fatalf("%s pinned %v", a.Name, a.Pinned)
			}
		}
		f.suggest(site, areas.Suggested{ID: guides, Paths: []string{"lib"}})
		if got := f.area(site).Paths; !slices.Equal(got, []string{"lib", "site"}) {
			t.Fatalf("a later suggestion left site %v", got)
		}
	})
	t.Run("undo", func(t *testing.T) {
		f := newFeatureFixture(t)
		big, site, guides, split := f.splitAreas()
		f.mustRespond(split, Response{Action: ResponseUndo})
		if b, s, g := f.area(big).Paths, f.area(site).Paths, f.area(guides).Paths; !slices.Equal(b, []string{"core", "docs", "lib", "site/src"}) ||
			!slices.Equal(s, []string{"site"}) || !slices.Equal(g, []string{"guides"}) {
			t.Fatalf("big %v, site %v, guides %v", b, s, g)
		}
	})
	for _, moved := range []string{"lib", "site/src"} {
		t.Run(moved+" moved away", func(t *testing.T) {
			f := newFeatureFixture(t)
			big, _, guides, split := f.splitAreas()
			if err := f.store.UpdateArea(context.Background(), guides, "paul", AreaUpdate{AddPaths: []string{moved}}); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{ResponseKeep, ResponseUndo} {
				if _, err := f.respond(split, Response{Action: action}); !errors.Is(err, ErrResponseStale) {
					t.Fatalf("%s: %v", action, err)
				}
			}
			if got := f.area(big).Pinned; len(got) != 0 {
				t.Fatalf("a refused response pinned %v", got)
			}
		})
	}
}

// modelMade makes an area and its create record as the model, or as the
// code from a history build's scope, makes them: nothing pinned.
func (f *featureFixture) modelMade(actor, name, parent string, paths ...string) (FeatureArea, AreaChange) {
	f.t.Helper()
	ctx := context.Background()
	a := FeatureArea{ID: "area_" + strings.ToLower(name), Repository: repo, Name: name, Paths: paths, State: AreaActive, ParentID: parent}
	if err := f.store.areaEdit(ctx, repo, func(tx *sql.Tx, _ map[string]*FeatureArea) error {
		return errors.Join(saveArea(ctx, tx, a, f.clock.now), addChange(ctx, tx, repo, AreaChange{Kind: ChangeCreate, Actor: actor, Area: a.ID, Reason: "made " + name},
			map[string]any{"name": name, "paths": paths, "parent": parent}, f.clock.now))
	}); err != nil {
		f.t.Fatal(err)
	}
	return a, f.areaRecord(ChangeCreate, a.ID)
}

// middle is App > Middle > Leaf, App a person's and the others the model's,
// each with two features, and their create records.
func middle(t *testing.T) (f *featureFixture, names map[string]string, app, mid, leaf string, midMade, leafMade AreaChange) {
	t.Helper()
	f, ids := nestedFixture(t, map[string][][]string{
		"app1": {{"app/a.go"}}, "app2": {{"app/b.go"}}, "mid1": {{"app/mid/a.go"}}, "mid2": {{"app/mid/b.go"}},
		"leaf1": {{"app/mid/leaf/a.go"}}, "leaf2": {{"app/mid/leaf/b.go"}}, "other": {{"other/o.go"}},
	}, []nestedArea{{"App", "app", ""}, {"Other", "other", ""}})
	m, midMade := f.modelMade(ActorModel, "Middle", ids["App"], "app/mid")
	l, leafMade := f.modelMade(ActorModel, "Leaf", m.ID, "app/mid/leaf")
	ids["Middle"], ids["Leaf"] = m.ID, l.ID
	return f, namesOf(ids), ids["App"], m.ID, l.ID, midMade, leafMade
}

// Undo of an area the model created moves the areas inside it up to its
// parent, as retiring does, its features to the area now holding their
// code; a restore takes the areas back. An area moved up so is still as the
// model made it, and can be undone too.
func TestRespondUndoCreatedParent(t *testing.T) {
	f, names, app, mid, leaf, midMade, _ := middle(t)
	f.mustRespond(midMade, Response{Action: ResponseUndo})
	if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Other": "none", "Leaf": "App"}) {
		t.Fatalf("undone %v", p)
	}
	if l := f.area(leaf); len(l.Pinned) != 0 || !slices.Equal(l.Paths, []string{"app/mid/leaf"}) {
		t.Fatalf("leaf %+v", l)
	}
	if h := f.homes(); h["mid1"] != app || h["leaf1"] != leaf || h["app1"] != app {
		t.Fatalf("homes %v", h)
	}
	made, err := f.store.AreaChange(context.Background(), midMade.ID)
	if err != nil || len(made.Responses) != 1 {
		t.Fatalf("responses %+v %v", made.Responses, err)
	}
	if d := detailOf(t, made.Responses[0]); d["parent"] != app || fmt.Sprint(d["children"]) != fmt.Sprint([]any{leaf}) {
		t.Fatalf("detail %v", d)
	}
	if err := f.store.RestoreArea(context.Background(), mid, "paul", ""); err != nil {
		t.Fatal(err)
	}
	if p := parents(f, names); p["Middle"] != "App" || p["Leaf"] != "Middle" || f.homes()["mid1"] != mid {
		t.Fatalf("restored %v, homes %v", p, f.homes())
	}

	f, names, app, _, _, midMade, leafMade := middle(t)
	f.mustRespond(midMade, Response{Action: ResponseUndo})
	f.mustRespond(leafMade, Response{Action: ResponseUndo})
	if p := parents(f, names); len(p) != 2 || f.homes()["leaf1"] != app {
		t.Fatalf("both undone %v, homes %v", p, f.homes())
	}
}

// Move and Wrong of an area the model created merge it into the target as a
// person's merge does: the target takes the areas inside it, and first its
// place when it sits inside it.
func TestRespondMoveCreatedParent(t *testing.T) {
	for _, action := range []string{ResponseMove, ResponseWrong} {
		f, names, _, mid, leaf, midMade, _ := middle(t)
		other := f.areaID("Other")
		f.mustRespond(midMade, Response{Action: action, Target: other})
		if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Other": "none", "Leaf": "Other"}) {
			t.Fatalf("%s: parents %v", action, p)
		}
		if a := f.area(mid); a.State != AreaRetired || a.MergedInto != other || !slices.Equal(f.area(other).Paths, []string{"app/mid", "other"}) {
			t.Fatalf("%s: middle %+v, other %v", action, a, f.area(other).Paths)
		}
		if h := f.homes(); h["mid1"] != other || h["leaf1"] != leaf {
			t.Fatalf("%s: homes %v", action, h)
		}

		// Into the area inside it.
		f, names, _, _, leaf, midMade, _ = middle(t)
		f.mustRespond(midMade, Response{Action: action, Target: leaf})
		if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Other": "none", "Leaf": "App"}) {
			t.Fatalf("%s into a child: parents %v", action, p)
		}
		if h := f.homes(); h["mid1"] != leaf || h["leaf1"] != leaf {
			t.Fatalf("%s into a child: homes %v", action, h)
		}
	}
}

// Moving an area pins where it sits, so Undo of its creation is refused;
// an area moved into it since is no change to it, and moves up. Keep pins
// where it sits too.
func TestRespondCreatedAfterNesting(t *testing.T) {
	f, names, _, mid, _, midMade, leafMade := middle(t)
	ctx := context.Background()
	other := f.areaID("Other")
	if err := f.store.UpdateArea(ctx, other, "paul", AreaUpdate{ParentID: &mid}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.UpdateArea(ctx, f.area("area_leaf").ID, "paul", AreaUpdate{ParentID: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.respond(leafMade, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo of an area a person moved: %v", err)
	}
	f.mustRespond(midMade, Response{Action: ResponseUndo})
	if p := parents(f, names); !maps.Equal(p, map[string]string{"App": "none", "Other": "App", "Leaf": "none"}) {
		t.Fatalf("parents %v", p)
	}
	f, _, _, mid, _, midMade, _ = middle(t)
	f.mustRespond(midMade, Response{Action: ResponseKeep})
	if !f.area(mid).pinned(PinParent) {
		t.Fatalf("kept %+v", f.area(mid))
	}
}

// A person's change of the tree takes Keep only, which leaves the tree as
// it is: they are reverted by the edit that does so.
func TestRespondTreeEdits(t *testing.T) {
	f, ids := nestedSetup(t)
	names, ctx := namesOf(ids), context.Background()
	if err := errors.Join(
		f.store.UpdateArea(ctx, ids["Tools"], "paul", AreaUpdate{ParentID: ptr(ids["App"])}),
		f.store.RetireArea(ctx, ids["Reviews"], "paul", ""), f.store.RestoreArea(ctx, ids["Reviews"], "paul", ""),
		f.store.MergeArea(ctx, ids["Inbox"], ids["Reviews"], "paul", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SplitArea(ctx, ids["App"], "paul", "Shell", "", []string{"app/main.go"}, ptr(ids["App"]), ""); err != nil {
		t.Fatal(err)
	}
	before, homes := parents(f, names), f.homes()
	for _, kind := range []string{ChangeNest, ChangeRetire, ChangeRestore, ChangeMerge, ChangeSplit} {
		record := lastOf(f, kind)
		for _, r := range []Response{{Action: ResponseUndo}, {Action: ResponseMove, Target: ids["Panel"]}, {Action: ResponseWrong, Target: ids["Panel"]}} {
			if _, err := f.respond(record, r); !errors.Is(err, ErrResponse) {
				t.Fatalf("%s of a %s: %v", r.Action, kind, err)
			}
		}
		f.mustRespond(record, Response{Action: ResponseKeep})
		f.response(record, ChangeKept)
	}
	if !maps.Equal(parents(f, names), before) || !maps.Equal(f.homes(), homes) {
		t.Fatalf("parents %v, were %v", parents(f, names), before)
	}
}

// Paths the model added to an area inside another, or split out of a large
// one into an area inside it, go back to the area above or to the one
// picked; where the areas sit stays.
func TestRespondNestedPaths(t *testing.T) {
	f, names, app, mid, leaf, _, _ := middle(t)
	ctx := context.Background()
	write := func(kind, area string, detail map[string]any) AreaChange {
		t.Helper()
		if err := f.store.inTx(ctx, func(tx *sql.Tx) error {
			return addChange(ctx, tx, repo, AreaChange{Kind: kind, Actor: ActorModel, Area: area}, detail, f.clock.now)
		}); err != nil {
			t.Fatal(err)
		}
		return f.areaRecord(kind, area)
	}
	before := parents(f, names)
	// Leaf's path as one the model split out of Middle.
	split := write(ChangeSplit, mid, map[string]any{"removed": []string{"app/mid/leaf"}, "to": map[string]string{"app/mid/leaf": leaf}})
	f.mustRespond(split, Response{Action: ResponseUndo})
	if h := f.homes(); h["leaf1"] != mid || !slices.Contains(f.area(mid).Paths, "app/mid/leaf") {
		t.Fatalf("split undone: homes %v, middle %v", h, f.area(mid).Paths)
	}
	// Leaf was made for that path alone.
	delete(before, "Leaf")
	// Middle's path moves to the area above it, then is taken out of that.
	added := write(ChangePaths, mid, map[string]any{"added": []string{"app/mid"}})
	f.mustRespond(added, Response{Action: ResponseMove, Target: app})
	if h := f.homes(); h["mid1"] != app || h["leaf1"] != mid {
		t.Fatalf("paths moved: homes %v", h)
	}
	added = write(ChangePaths, mid, map[string]any{"added": []string{"app/mid/leaf"}})
	f.mustRespond(added, Response{Action: ResponseUndo})
	if h := f.homes(); h["leaf1"] != app || len(f.area(mid).Paths) != 0 {
		t.Fatalf("paths undone: homes %v", h)
	}
	if got := parents(f, names); !maps.Equal(got, before) {
		t.Fatalf("parents %v, were %v", got, before)
	}
}

// An area seeded from a history build is answered as one the model created,
// and is listed as new.
func TestRespondSeededArea(t *testing.T) {
	seeded := func() (*featureFixture, string, FeatureArea, AreaChange) {
		f, ids := nestedFixture(t, map[string][][]string{"app": {{"app/a.go"}}, "cap1": {{"app/cap/a.go"}}, "cap2": {{"app/cap/b.go"}}},
			[]nestedArea{{"App", "app", ""}})
		a, made := f.modelMade(ActorCode, "Cap", ids["App"], "app/cap")
		return f, ids["App"], a, made
	}
	f, _, a, made := seeded()
	list, err := f.store.AreaChanges(context.Background(), repo, "", ChangeFilterNew, 10)
	if err != nil || len(list) != 1 || list[0].ID != made.ID {
		t.Fatalf("new %+v %v", list, err)
	}
	f.mustRespond(made, Response{Action: ResponseKeep})
	if got := f.area(a.ID).Pinned; !slices.Equal(got, []string{PinDescription, PinName, PinParent, PinPaths, PinState}) {
		t.Fatalf("pinned %v", got)
	}
	f, app, a, made := seeded()
	f.mustRespond(made, Response{Action: ResponseUndo})
	if f.area(a.ID).State != AreaRetired || f.homes()["cap1"] != app {
		t.Fatalf("undone %+v, homes %v", f.area(a.ID), f.homes())
	}
	for _, action := range []string{ResponseMove, ResponseWrong} {
		f, app, a, made = seeded()
		f.mustRespond(made, Response{Action: action, Target: app})
		if got := f.area(a.ID); got.MergedInto != app || f.homes()["cap1"] != app || !slices.Equal(f.area(app).Paths, []string{"app", "app/cap"}) {
			t.Fatalf("%s: %+v, homes %v", action, got, f.homes())
		}
	}
}

// seedFixture has three features, two with their code in app/cap/in, whose
// live version holds a scope, and the area App. rebuild makes a new live
// version with another scope; each is seeded by an areas' pass.
func seedFixture(t *testing.T) (f *featureFixture, app FeatureArea, clone string, rebuild func(key, title string, paths ...string)) {
	t.Helper()
	f = newFeatureFixture(t)
	files := []string{"app/a.go", "app/cap/in/a.go", "app/cap/in/b.go"}
	content := map[string]string{}
	for i, file := range files {
		content[file] = "package x\n"
		f.pull(i+1, fmt.Sprint("Pull ", i), t0, "h", nil)
	}
	_, clone = areaClone(t, content)
	app, err := f.store.CreateArea(context.Background(), repo, "paul", "App", "", []string{"app"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return f, app, clone, func(key, title string, paths ...string) {
		t.Helper()
		f.exec(`UPDATE feature_version SET state='retired'`)
		f.exec(`INSERT INTO feature_version(repository, state, created_at) VALUES (?, 'current', 0)`, repo)
		version := f.live()
		for i, file := range files {
			f.feature(version, fmt.Sprint(key, i), i+1)
			f.exec(`UPDATE feature_pull SET assigned_paths_json=? WHERE version_id=? AND number=?`, `["`+file+`"]`, version, i+1)
		}
		scope, _ := json.Marshal(adaptive.Scope{Key: key, Title: title, Paths: paths})
		f.exec(`INSERT INTO feature_scope(feature_id,version_id,repository,revision,scope_json)VALUES(?,?,?,'rev',?)`, key+"1", version, repo, string(scope))
		f.footprints()
	}
}

// A seeded area a person undid or put in another is not seeded again, by
// its own version or by a rebuild that names its scope anew, on its paths
// or ones below them; a broader folder is another area.
func TestUndoneSeedsStayGone(t *testing.T) {
	for _, action := range []string{ResponseUndo, ResponseMove, ResponseWrong} {
		for _, c := range []struct {
			name, seed string
			rebuilt    []string
			again      int
		}{
			{"same", "app/cap", []string{"app/cap"}, 0},
			{"folder below", "app/cap", []string{"app/cap/in"}, 0},
			{"files below", "app/cap", []string{"app/cap/in/a.go", "app/cap/in/b.go"}, 0},
			{"broader", "app/cap/in", []string{"app/cap"}, 1},
		} {
			// Put in App, the path below keeps the folder above it from
			// being seeded, as any area's path does.
			if c.again > 0 && action != ResponseUndo {
				c.again = 0
			}
			t.Run(action+" "+c.name, func(t *testing.T) {
				f, app, clone, rebuild := seedFixture(t)
				rebuild("cap", "Capability", c.seed)
				if report := f.areas(clone); report.Seeded != 1 {
					t.Fatalf("seeded %+v", report)
				}
				seed := f.areaID("Capability")
				r := Response{Action: action}
				if action != ResponseUndo {
					r.Target = app.ID
				}
				f.mustRespond(f.areaRecord(ChangeCreate, seed), r)
				if report := f.areas(clone); report.Seeded != 0 {
					t.Fatalf("the same version seeded %+v", report)
				}
				rebuild("other", "The capability", c.rebuilt...)
				if report := f.areas(clone); report.Seeded != c.again || f.area(seed).State != AreaRetired {
					t.Fatalf("the rebuild seeded %+v, want %d", report, c.again)
				}
			})
		}
	}
}

// Of the retired areas not seeded, one the model created keeps its own
// paths from a seed, not those below; one a person made keeps none.
func TestRetiredAreasAndSeeds(t *testing.T) {
	for _, c := range []struct {
		name, actor, path string
		seeded            int
	}{
		{"a person's", ActorPerson, "app/cap", 1},
		{"the model's", ActorModel, "app/cap", 0},
		{"below the model's", ActorModel, "app/cap/in", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, app, clone, rebuild := seedFixture(t)
			misc, _ := f.modelMade(c.actor, "Misc", app.ID, "app/cap")
			if err := f.store.RetireArea(context.Background(), misc.ID, "paul", ""); err != nil {
				t.Fatal(err)
			}
			rebuild("billing", "Billing", c.path)
			if report := f.areas(clone); report.Seeded != c.seeded {
				t.Fatalf("seeded %+v, want %d", report, c.seeded)
			}
		})
	}
}

// splitInTwo is Big, whose paths y and z the model split into the areas Y
// and Z it created, with the create records and the split's.
func splitInTwo(t *testing.T, to bool) (f *featureFixture, big FeatureArea, y, z, split AreaChange) {
	t.Helper()
	f, ids := nestedFixture(t, map[string][][]string{"x": {{"x/a.go"}}, "y": {{"y/a.go"}}, "z": {{"z/a.go"}}}, []nestedArea{{"Big", "x", ""}})
	ctx := context.Background()
	areaY, y := f.modelMade(ActorModel, "Y", ids["Big"], "y")
	areaZ, z := f.modelMade(ActorModel, "Z", ids["Big"], "z")
	detail := map[string]any{"removed": []string{"y", "z"}}
	if to {
		detail["to"] = map[string]string{"y": areaY.ID, "z": areaZ.ID}
	}
	if err := f.store.inTx(ctx, func(tx *sql.Tx) error {
		return addChange(ctx, tx, repo, AreaChange{Kind: ChangeSplit, Actor: ActorModel, Area: ids["Big"]}, detail, f.clock.now)
	}); err != nil {
		t.Fatal(err)
	}
	return f, f.area(ids["Big"]), y, z, f.areaRecord(ChangeSplit, ids["Big"])
}

// Undo of an area the model split out of another gives its paths back to
// that area; the split can still be undone for the rest, also when every
// path is back.
func TestRespondUndoSplitArea(t *testing.T) {
	f, big, y, z, split := splitInTwo(t, true)
	f.mustRespond(y, Response{Action: ResponseUndo})
	if got := f.area(big.ID); !slices.Equal(got.Paths, []string{"x", "y"}) || !got.pinned(PinPaths) || f.primary("y") != big.ID {
		t.Fatalf("big %+v, y in %s", got, f.primary("y"))
	}
	made, err := f.store.AreaChange(context.Background(), y.ID)
	if err != nil || len(made.Responses) != 2 || made.Responses[0].Kind != ChangePaths || made.Responses[0].Area != big.ID || made.Responses[0].Reason != "Gave y back to Big" {
		t.Fatalf("responses %+v %v", made.Responses, err)
	}
	f.mustRespond(split, Response{Action: ResponseUndo})
	if got := f.area(big.ID).Paths; !slices.Equal(got, []string{"x", "y", "z"}) || f.primary("z") != big.ID || f.area(z.Area).State != AreaRetired {
		t.Fatalf("big %v, z in %s", got, f.primary("z"))
	}

	f, big, y, z, split = splitInTwo(t, true)
	for _, c := range []AreaChange{y, z, split} {
		f.mustRespond(c, Response{Action: ResponseUndo})
	}
	if got := f.area(big.ID).Paths; !slices.Equal(got, []string{"x", "y", "z"}) {
		t.Fatalf("big %v", got)
	}

	// Moved to another area since, a path still refuses the split's undo.
	f, _, y, z, split = splitInTwo(t, true)
	f.mustRespond(y, Response{Action: ResponseUndo})
	if _, err := f.store.CreateArea(context.Background(), repo, "paul", "Other", "", []string{"z"}, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.respond(split, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo after z moved: %v", err)
	}
}

// Paths are not given back to a source retired since, nor by a split record
// that does not say where they went.
func TestRespondUndoSplitAreaWithoutSource(t *testing.T) {
	f, big, y, _, _ := splitInTwo(t, true)
	if err := f.store.RetireArea(context.Background(), big.ID, "paul", ""); err != nil {
		t.Fatal(err)
	}
	f.mustRespond(y, Response{Action: ResponseUndo})
	if got := f.area(big.ID); got.State != AreaRetired || !slices.Equal(got.Paths, []string{"x"}) || f.primary("y") != "" {
		t.Fatalf("big %+v", got)
	}

	f, big, y, _, split := splitInTwo(t, false)
	f.mustRespond(y, Response{Action: ResponseUndo})
	if got := f.area(big.ID).Paths; !slices.Equal(got, []string{"x"}) {
		t.Fatalf("big %v", got)
	}
	if _, err := f.respond(split, Response{Action: ResponseUndo}); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo of a split without to: %v", err)
	}
}

// splitNew is Big after a suggestion split it into new areas: Site, which
// has app/site/src/ui of Big's only through its own app/site, and Lib, with
// app/lib itself. Lib sits in Big, Site in Big or at the top. Other holds
// other, and nothing of Big, Site or Lib is pinned.
func splitNew(t *testing.T, siteInBig bool) (f *featureFixture, ids map[string]string, split AreaChange) {
	t.Helper()
	f, ids = nestedFixture(t, map[string][][]string{"x": {{"x/a.go"}}, "ui": {{"app/site/src/ui/a.go"}}, "page": {{"app/site/page.go"}}, "lib": {{"app/lib/a.go"}}},
		[]nestedArea{{"Big", "x", ""}, {"Other", "other", ""}})
	f.exec(`UPDATE feature_area SET paths_json='["app/lib","app/site/src/ui","x"]', pinned_json='[]' WHERE id=?`, ids["Big"])
	parent := ""
	if siteInBig {
		parent = ids["Big"]
	}
	ctx := context.Background()
	plan := areaPlan{has: func(string) bool { return true }, weight: areas.WeightAt(map[string]float64{"app/site/page.go": 1, "app/site/src/ui/a.go": 1, "app/lib/a.go": 1}),
		large: map[string]bool{ids["Big"]: true}, version: f.live(), who: AreaChange{Actor: ActorModel}, now: f.clock.now}
	if err := f.store.areaEdit(ctx, repo, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		_, _, err := plan.apply(ctx, tx, repo, byID, areas.Reply{Areas: []areas.Suggested{
			{Name: "Site", Parent: parent, Paths: []string{"app/site", "app/site/src/ui"}}, {Name: "Lib", Parent: ids["Big"], Paths: []string{"app/lib"}}}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ids["Site"], ids["Lib"] = f.areaID("Site"), f.areaID("Lib")
	if got := f.area(ids["Site"]); !slices.Equal(got.Paths, []string{"app/site"}) || got.ParentID != parent || f.primary("ui") != got.ID ||
		!slices.Equal(f.area(ids["Big"]).Paths, []string{"x"}) {
		t.Fatalf("site %+v, big %v, ui in %s", got, f.area(ids["Big"]).Paths, f.primary("ui"))
	}
	return f, ids, f.areaRecord(ChangeSplit, ids["Big"])
}

// A path the model split into an area that has it through a folder of its
// own goes back to the source when that area is undone, and counts as back
// when the split is undone then. An area with a folder above does not keep
// it; one that took the path, or a folder closer to it, does, and the split
// is then refused.
func TestRespondUndoSplitAreaUnderAFolder(t *testing.T) {
	undo := Response{Action: ResponseUndo}
	for _, c := range []struct {
		name, taken string
		back        bool
		page        string
	}{
		{"nothing taken", "", true, ""},
		{"a folder above", "app", true, "Other"},
		{"a closer folder", "app/site/src", false, ""},
		{"the path", "app/site/src/ui", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, ids, split := splitNew(t, true)
			if c.taken != "" {
				if err := f.store.UpdateArea(context.Background(), ids["Other"], "paul", AreaUpdate{AddPaths: []string{c.taken}}); err != nil {
					t.Fatal(err)
				}
			}
			f.mustRespond(f.areaRecord(ChangeCreate, ids["Site"]), undo)
			if !c.back {
				if got := f.area(ids["Big"]).Paths; !slices.Equal(got, []string{"x"}) || f.primary("ui") != ids["Other"] {
					t.Fatalf("big %v, homes %v", got, f.homes())
				}
				if _, err := f.respond(split, undo); !errors.Is(err, ErrResponseStale) {
					t.Fatalf("undo of the split: %v", err)
				}
				return
			}
			if got := f.area(ids["Big"]).Paths; !slices.Equal(got, []string{"app/site/src/ui", "x"}) || f.primary("ui") != ids["Big"] || f.primary("page") != ids[c.page] {
				t.Fatalf("big %v, homes %v", got, f.homes())
			}
			f.mustRespond(split, undo)
			if got := f.area(ids["Big"]).Paths; !slices.Equal(got, []string{"app/lib", "app/site/src/ui", "x"}) || f.primary("lib") != ids["Big"] {
				t.Fatalf("split undone: big %v, homes %v", got, f.homes())
			}
		})
	}
}

// The same holds wherever the two areas sit: the destination inside the
// source, or the source inside the destination, where undoing the
// destination also moves the source up. Undoing only the split moves no
// area and leaves the destination its folder.
func TestRespondUndoSplitNested(t *testing.T) {
	undo := Response{Action: ResponseUndo}
	for _, siteInBig := range []bool{true, false} {
		for _, first := range []string{ChangeCreate, ChangeSplit} {
			t.Run(fmt.Sprintf("destination inside %v, %s", siteInBig, first), func(t *testing.T) {
				f, ids, split := splitNew(t, siteInBig)
				names := namesOf(ids)
				if !siteInBig {
					if err := f.store.UpdateArea(context.Background(), ids["Big"], "paul", AreaUpdate{ParentID: ptr(ids["Site"])}); err != nil {
						t.Fatal(err)
					}
				}
				want := parents(f, names)
				paths := []string{"app/lib", "app/site/src/ui", "x"}
				if first == ChangeCreate {
					f.mustRespond(f.areaRecord(ChangeCreate, ids["Site"]), undo)
					delete(want, "Site")
					want["Big"] = "none"
					paths = []string{"app/site/src/ui", "x"}
				} else {
					f.mustRespond(split, undo)
					// Lib was made for the code split alone.
					delete(want, "Lib")
					if got := f.area(ids["Site"]).Paths; !slices.Equal(got, []string{"app/site"}) || f.primary("page") != ids["Site"] {
						t.Fatalf("site %v, homes %v", got, f.homes())
					}
				}
				if got := parents(f, names); !maps.Equal(got, want) {
					t.Fatalf("parents %v, want %v", got, want)
				}
				if got := f.area(ids["Big"]).Paths; !slices.Equal(got, paths) || f.primary("ui") != ids["Big"] {
					t.Fatalf("big %v, homes %v", got, f.homes())
				}
			})
		}
	}
	// The destination an area that was there before, holding the source.
	f, ids := nestedFixture(t, map[string][][]string{"lib": {{"app/lib/a.go"}}, "core": {{"app/core/a.go"}}}, []nestedArea{{"App", "app", ""}, {"Core", "app/core", "App"}})
	f.exec(`UPDATE feature_area SET paths_json='["app/core","app/lib","docs"]', pinned_json='[]' WHERE id=?`, ids["Core"])
	f.suggest(ids["Core"], areas.Suggested{ID: ids["App"], Paths: []string{"app/lib", "docs"}})
	if f.primary("lib") != ids["App"] || !slices.Equal(f.area(ids["App"]).Paths, []string{"app", "docs"}) {
		t.Fatalf("app %v, homes %v", f.area(ids["App"]).Paths, f.homes())
	}
	f.mustRespond(f.areaRecord(ChangeSplit, ids["Core"]), undo)
	if p := parents(f, namesOf(ids)); p["Core"] != "App" || f.primary("lib") != ids["Core"] || !slices.Equal(f.area(ids["App"]).Paths, []string{"app"}) {
		t.Fatalf("parents %v, homes %v", p, f.homes())
	}
}

// Undo of the paths the model added to an area that was there before gives
// those its suggestion split out of another back to that one, and the
// split's own undo then counts them as back. Undone the other way round,
// the paths are back already, unless a person moved them since.
func TestRespondUndoPathsFromASplit(t *testing.T) {
	undo := Response{Action: ResponseUndo}
	ctx := context.Background()
	// want fails unless Big, Site and Guides hold those paths.
	want := func(t *testing.T, f *featureFixture, big, site, guides string) {
		t.Helper()
		for id, paths := range map[string]string{"area_big": big, "area_site": site, "area_guides": guides} {
			if got := strings.Join(f.area(id).Paths, " "); got != paths {
				t.Fatalf("%s holds %q, want %q", id, got, paths)
			}
		}
	}
	t.Run("paths, then the split", func(t *testing.T) {
		f := newFeatureFixture(t)
		big, site, _, split := f.splitAreas()
		added := f.areaRecord(ChangePaths, site)
		f.mustRespond(added, undo)
		want(t, f, "core lib", "site", "docs guides")
		if !f.area(big).pinned(PinPaths) {
			t.Fatal("the source is not pinned")
		}
		answered, err := f.store.AreaChange(ctx, added.ID)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(answered.Responses, func(c AreaChange) bool { return c.Kind == ChangePaths && c.Area == big })
		if i < 0 {
			t.Fatalf("responses %+v", answered.Responses)
		}
		if d := detailOf(t, answered.Responses[i]); d["from"] != site || fmt.Sprint(d["added"]) != "[lib]" {
			t.Fatalf("detail %v", d)
		}
		f.mustRespond(split, undo)
		want(t, f, "core docs lib site/src", "site", "guides")
	})
	t.Run("the split, then paths", func(t *testing.T) {
		f := newFeatureFixture(t)
		_, site, _, split := f.splitAreas()
		added := f.areaRecord(ChangePaths, site)
		f.mustRespond(split, undo)
		f.mustRespond(added, undo)
		want(t, f, "core docs lib site/src", "site", "guides")
	})
	t.Run("the split, a person's edit, then paths", func(t *testing.T) {
		f := newFeatureFixture(t)
		_, site, guides, split := f.splitAreas()
		added := f.areaRecord(ChangePaths, site)
		f.mustRespond(split, undo)
		if err := f.store.UpdateArea(ctx, guides, "paul", AreaUpdate{AddPaths: []string{"lib"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.respond(added, undo); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("undo of the paths: %v", err)
		}
	})
	t.Run("under a folder added", func(t *testing.T) {
		f := newFeatureFixture(t)
		big, site, _, _ := f.splitAreas()
		f.clock.now = f.clock.now.Add(time.Hour)
		f.exec(`UPDATE feature_area SET paths_json='["core","web/ui"]' WHERE id=?`, big)
		f.suggest(big, areas.Suggested{ID: site, Paths: []string{"web", "web/ui"}})
		want(t, f, "core", "lib site web", "docs guides")
		f.mustRespond(f.areaRecord(ChangePaths, site), undo)
		want(t, f, "core web/ui", "lib site", "docs guides")
	})
	t.Run("source retired", func(t *testing.T) {
		f := newFeatureFixture(t)
		big, site, _, _ := f.splitAreas()
		added := f.areaRecord(ChangePaths, site)
		if err := f.store.RetireArea(ctx, big, "paul", ""); err != nil {
			t.Fatal(err)
		}
		f.mustRespond(added, undo)
		want(t, f, "core", "site", "docs guides")
		if f.area(big).State != AreaRetired {
			t.Fatal("the source is active again")
		}
	})
	// Code the model found under no area, also code an earlier suggestion
	// split out of Big, goes to no area.
	for _, p := range []string{"extra", "lib"} {
		t.Run(p+" not from a split", func(t *testing.T) {
			f := newFeatureFixture(t)
			_, site, _, _ := f.splitAreas()
			f.clock.now = f.clock.now.Add(time.Hour)
			f.exec(`UPDATE feature_area SET paths_json='["site"]' WHERE id=?`, site)
			f.suggest("", areas.Suggested{ID: site, Paths: []string{p}})
			want(t, f, "core", p+" site", "docs guides")
			f.mustRespond(f.areaRecord(ChangePaths, site), undo)
			want(t, f, "core", "site", "docs guides")
		})
	}
}

// suggestNew applies a suggestion with the area large, which may make areas:
// every file of the fixture's features weighs 1, and the source entries its
// areas name were sent.
func (f *featureFixture) suggestNew(large string, suggested ...areas.Suggested) {
	f.t.Helper()
	ctx := context.Background()
	files, err := collect(scanString)(f.store.db.QueryContext(ctx, `SELECT path FROM feature_footprint`))
	if err != nil {
		f.t.Fatal(err)
	}
	weights := map[string]float64{}
	for _, file := range files {
		weights[file] = 1
	}
	f.clock.now = f.clock.now.Add(time.Hour)
	plan := areaPlan{has: func(string) bool { return true }, weight: areas.WeightAt(weights), large: map[string]bool{large: true}, version: f.live(),
		who: AreaChange{Actor: ActorModel}, now: f.clock.now}
	for _, a := range suggested {
		for _, id := range a.Sources {
			plan.sources = append(plan.sources, areas.SourceEntry{ID: id})
		}
	}
	if err := f.store.areaEdit(ctx, repo, func(tx *sql.Tx, byID map[string]*FeatureArea) error {
		_, _, err := plan.apply(ctx, tx, repo, byID, areas.Reply{Areas: suggested})
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
}

// activeAreas are the active areas, "name<parent: paths" each.
func (f *featureFixture) activeAreas() []string {
	f.t.Helper()
	list, err := f.store.FeatureAreas(context.Background(), repo)
	if err != nil {
		f.t.Fatal(err)
	}
	names, nesting := map[string]string{}, areaNesting(list)
	for _, a := range list {
		names[a.ID] = a.Name
	}
	out := []string{}
	for _, a := range list {
		if a.State == AreaActive {
			out = append(out, a.Name+"<"+names[nesting[a.ID]]+": "+strings.Join(a.Paths, " "))
		}
	}
	return out
}

// Undo of the model's area changes from newest to oldest is never refused,
// and after each suggestion's the map is as it was before it, over splits
// in a chain, areas inside others, paths added to an area there before and
// an area left without paths.
func TestUndoAreaChangesNewestToOldest(t *testing.T) {
	f, _ := nestedFixture(t, map[string][][]string{"core": {{"core/a.go"}}, "pay": {{"app/pay/a.go"}}, "card": {{"app/pay/card/a.go"}}, "mail": {{"app/mail/a.go"}},
		"lib": {{"lib/a.go"}}, "web": {{"web/a.go"}}, "extra": {{"extra/a.go"}}}, nil)
	var before [][]string
	var since []int
	suggest := func(large string, suggested ...areas.Suggested) {
		t.Helper()
		before, since = append(before, f.activeAreas()), append(since, len(f.changes()))
		if large != "" {
			large = f.areaID(large)
		}
		f.suggestNew(large, suggested...)
	}
	suggest("", areas.Suggested{Name: "Big", Paths: []string{"core", "app/pay", "app/mail", "lib"}}, areas.Suggested{Name: "Site", Paths: []string{"web"}})
	// Pay is made and added to by one reply, and takes code under no area too.
	suggest("Big", areas.Suggested{Name: "Pay", Parent: "Big", Paths: []string{"app/pay", "extra"}}, areas.Suggested{Name: "Site", Paths: []string{"lib"}},
		areas.Suggested{Name: "Pay", Paths: []string{"app/mail"}})
	suggest("Pay", areas.Suggested{Name: "Card", Parent: "Pay", Paths: []string{"app/pay/card"}}, areas.Suggested{Name: "Mail", Parent: "Pay", Paths: []string{"app/mail"}})
	suggest("Mail", areas.Suggested{Name: "Inbox", Parent: "Mail", Paths: []string{"app/mail"}})
	want := []string{"Big<: core", "Card<Pay: app/pay/card", "Inbox<Mail: app/mail", "Mail<Pay: ", "Pay<Big: app/pay extra", "Site<: lib web"}
	if got := f.activeAreas(); !slices.Equal(got, want) {
		t.Fatalf("suggested %q", got)
	}
	log := f.changes()
	for i := len(before) - 1; i >= 0; i-- {
		if err := f.undoModel(log[:len(log)-since[i]]); err != nil {
			t.Fatal(err)
		}
		log = log[len(log)-since[i]:]
		if got := f.activeAreas(); !slices.Equal(got, before[i]) {
			t.Fatalf("suggestion %d undone: %q, want %q", i, got, before[i])
		}
	}
}

// splitTwice is A, which the model created and then split its path c out of
// into C, with the records of both.
func splitTwice(t *testing.T) (f *featureFixture, a, c, madeA, madeC, split AreaChange) {
	t.Helper()
	f, _ = nestedFixture(t, map[string][][]string{"a": {{"a/a.go"}}, "c": {{"c/a.go"}}}, nil)
	f.suggestNew("", areas.Suggested{Name: "A", Paths: []string{"a", "c"}})
	f.suggestNew(f.areaID("A"), areas.Suggested{Name: "C", Parent: "A", Paths: []string{"c"}})
	a.Area, c.Area = f.areaID("A"), f.areaID("C")
	return f, a, c, f.areaRecord(ChangeCreate, a.Area), f.areaRecord(ChangeCreate, c.Area), f.areaRecord(ChangeSplit, a.Area)
}

// An area whose paths only Undo gave back is still as the model made it, so
// its creation can be undone; a person's edit or Keep of its paths refuses
// that, before or after, also when the paths are the same again. What was
// undone stays pinned.
func TestRespondUndoCreatedAfterPathsCameBack(t *testing.T) {
	undo, ctx := Response{Action: ResponseUndo}, context.Background()
	for _, first := range []string{ChangeCreate, ChangeSplit} {
		undone := func(t *testing.T) (*featureFixture, string, AreaChange) {
			f, a, _, madeA, madeC, split := splitTwice(t)
			f.mustRespond(map[string]AreaChange{ChangeCreate: madeC, ChangeSplit: split}[first], undo)
			if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c"}) {
				t.Fatalf("undone %q", got)
			}
			return f, a.Area, madeA
		}
		touch := func(t *testing.T, f *featureFixture, a string) {
			if err := errors.Join(f.store.UpdateArea(ctx, a, "paul", AreaUpdate{AddPaths: []string{"b"}}), f.store.UpdateArea(ctx, a, "paul", AreaUpdate{RemovePaths: []string{"b"}})); err != nil {
				t.Fatal(err)
			}
		}
		t.Run(first, func(t *testing.T) {
			f, a, madeA := undone(t)
			f.suggestNew(a, areas.Suggested{Name: "Again", Paths: []string{"c"}})
			if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c"}) {
				t.Fatalf("suggested again %q", got)
			}
			f.mustRespond(madeA, undo)
			if got := f.activeAreas(); len(got) != 0 {
				t.Fatalf("both undone %q", got)
			}
		})
		for name, change := range map[string]func(t *testing.T, f *featureFixture, a string, madeA AreaChange){
			"a person's edit": func(t *testing.T, f *featureFixture, a string, _ AreaChange) { touch(t, f, a) },
			"a rename": func(t *testing.T, f *featureFixture, a string, _ AreaChange) {
				if err := f.store.UpdateArea(ctx, a, "paul", AreaUpdate{Name: ptr("Mine")}); err != nil {
					t.Fatal(err)
				}
			},
			"keep": func(_ *testing.T, f *featureFixture, _ string, madeA AreaChange) {
				f.mustRespond(madeA, Response{Action: ResponseKeep})
			},
		} {
			t.Run(first+", then "+name, func(t *testing.T) {
				f, a, madeA := undone(t)
				change(t, f, a, madeA)
				if _, err := f.respond(madeA, undo); !errors.Is(err, ErrResponseStale) || f.area(a).State != AreaActive {
					t.Fatalf("undo: %v", err)
				}
			})
		}
		t.Run("a person's edit, then "+first, func(t *testing.T) {
			f, a, _, madeA, madeC, split := splitTwice(t)
			touch(t, f, a.Area)
			f.mustRespond(map[string]AreaChange{ChangeCreate: madeC, ChangeSplit: split}[first], undo)
			if _, err := f.respond(madeA, undo); !errors.Is(err, ErrResponseStale) {
				t.Fatalf("undo: %v", err)
			}
		})
	}
}

// Undo of a split retires an area the model made for it that it leaves
// empty, as undoing that area's creation does: a record answering it, the
// areas inside it up to its parent, and its paths back on a restore.
func TestRespondUndoSplitRetiresEmptied(t *testing.T) {
	undo, ctx := Response{Action: ResponseUndo}, context.Background()
	f, a, c, _, madeC, split := splitTwice(t)
	inner, _ := f.modelMade(ActorModel, "Inner", c.Area, "c/inner")
	f.mustRespond(split, undo)
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c", "Inner<A: c/inner"}) {
		t.Fatalf("undone %q", got)
	}
	if got := f.response(split, ChangeUndone).Reason; got != "Undid: gave c back to A and retired C" {
		t.Fatalf("reason %q", got)
	}
	retired := f.response(madeC, ChangeUndone)
	if d := detailOf(t, retired); retired.Area != c.Area || retired.Reason != "Undid: retired C" || d["parent"] != a.Area || fmt.Sprint(d["children"]) != fmt.Sprint([]any{inner.ID}) {
		t.Fatalf("record %+v, detail %v", retired, d)
	}
	// Undone already: accepted, with nothing left to do.
	f.mustRespond(madeC, undo)
	if made, err := f.store.AreaChange(ctx, madeC.ID); err != nil || len(made.Responses) != 1 {
		t.Fatalf("responses %+v, %v", made.Responses, err)
	}
	if err := f.store.RestoreArea(ctx, c.Area, "paul", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a", "C<A: c", "Inner<C: c/inner"}) {
		t.Fatalf("restored %q", got)
	}
	if err := f.store.RetireArea(ctx, c.Area, "paul", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.respond(madeC, undo); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo after a person retired it: %v", err)
	}

	// An area a person changed stays, and so does one made without paths or
	// for other code.
	for name, change := range map[string]string{
		"a person's": `UPDATE feature_area SET pinned_json='["name"]' WHERE id=?`,
		"no paths":   `UPDATE feature_area_change SET detail_json='{"paths":[]}' WHERE kind='create' AND area_id=?`,
		"other code": `UPDATE feature_area_change SET detail_json='{"paths":["other"]}' WHERE kind='create' AND area_id=?`,
	} {
		f, _, c, _, _, split := splitTwice(t)
		f.exec(change, c.Area)
		f.mustRespond(split, undo)
		if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c", "C<A: "}) {
			t.Fatalf("%s: %q", name, got)
		}
	}
}

// undoModel undoes the model's area changes of the log, newest first, as
// the log listed them, also those undone meanwhile.
func (f *featureFixture) undoModel(log []AreaChange) error {
	f.t.Helper()
	for _, c := range log {
		if !c.answerable() || !slices.Contains([]string{ChangeCreate, ChangePaths, ChangeSplit}, c.Kind) {
			continue
		}
		f.clock.now = f.clock.now.Add(time.Minute)
		if _, err := f.respond(c, Response{Action: ResponseUndo}); err != nil {
			return fmt.Errorf("undo of %s %q: %w", c.Kind, c.Reason, err)
		}
	}
	return nil
}

// A path that went to another area and back: Undo of the later split leaves
// the area it was first taken from, which was there before, and Undo of an
// area's creation gives a path only to the area its own suggestion took it
// from.
func TestUndoPathsThatWentAndCameBack(t *testing.T) {
	for _, other := range []bool{false, true} {
		f, _ := nestedFixture(t, map[string][][]string{"c": {{"c/a.go"}}, "d": {{"d/a.go"}}}, nil)
		b, before := areas.Suggested{Name: "B", Paths: []string{"c"}}, 0
		var want []string
		if other {
			// B was there before A.
			f.suggestNew("", areas.Suggested{Name: "B", Paths: []string{"d"}})
			b.ID, before, want = f.areaID("B"), len(f.changes()), []string{"B<: d"}
		}
		f.suggestNew("", areas.Suggested{Name: "A", Paths: []string{"c"}})
		f.suggestNew(f.areaID("A"), b)
		empty := f.activeAreas()
		f.suggestNew(f.areaID("B"), areas.Suggested{ID: f.areaID("A"), Name: "A", Paths: []string{"c"}})
		log := f.changes()
		last := slices.IndexFunc(log, func(c AreaChange) bool { return !c.At.Equal(log[0].At) })
		if err := f.undoModel(log[:last]); err != nil {
			t.Fatal(err)
		}
		if got := f.activeAreas(); !slices.Equal(got, empty) {
			t.Fatalf("newest undone %q, want %q", got, empty)
		}
		if err := f.undoModel(log[last : len(log)-before]); err != nil {
			t.Fatal(err)
		}
		if got := f.activeAreas(); !slices.Equal(got, want) {
			t.Fatalf("undone %q, want %q", got, want)
		}
	}
}

// A path the reply gave an area that holds a folder above it goes to another
// area of the reply with a closer folder: the split's record names that one.
// The area split keeps the path when the closer folder is its own.
func TestUndoSplitToACloserFolder(t *testing.T) {
	for _, closer := range []string{"Lib", "Big"} {
		f, _ := nestedFixture(t, map[string][][]string{"core": {{"core/a.go"}}, "b": {{"b/a.go"}}, "x": {{"b/x/a.go"}}, "z": {{"b/x/z/a.go"}}}, nil)
		f.suggestNew("", areas.Suggested{Name: "Big", Paths: []string{"core", "b/x/z"}})
		before := len(f.changes())
		f.suggestNew(f.areaID("Big"), areas.Suggested{Name: "Site", Paths: []string{"b", "b/x/z"}}, areas.Suggested{Name: closer, Paths: []string{"b/x"}})
		want := []string{"Big<: core", "Lib<: b/x", "Site<: b"}
		if closer == "Big" {
			want = []string{"Big<: b/x b/x/z core", "Site<: b"}
		}
		if got := f.activeAreas(); !slices.Equal(got, want) || f.homes()["z"] != f.areaID(closer) {
			t.Fatalf("%s: %q", closer, got)
		}
		log := f.changes()
		if err := f.undoModel(log[:len(log)-before]); err != nil {
			t.Fatal(closer, err)
		}
		if got := f.activeAreas(); !slices.Equal(got, []string{"Big<: b/x/z core"}) {
			t.Fatalf("%s: undone %q", closer, got)
		}
	}
}

// Undo of a split or of paths a Keep of the same record pinned takes the
// Keep back: the area made for the split goes, and the rest can be undone.
// What else a person did still counts.
func TestRespondUndoOfKept(t *testing.T) {
	keep, undo := Response{Action: ResponseKeep}, Response{Action: ResponseUndo}
	f, _, _, madeA, _, split := splitTwice(t)
	f.mustRespond(split, keep)
	if _, err := f.respond(madeA, undo); !errors.Is(err, ErrResponseStale) {
		t.Fatalf("undo while kept: %v", err)
	}
	f.mustRespond(split, undo)
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c"}) {
		t.Fatalf("undone %q", got)
	}
	f.mustRespond(madeA, undo)

	// A later change undone first leaves the Keep as it is.
	f, _, c, madeA, madeC, split := splitTwice(t)
	f.mustRespond(split, keep)
	f.suggestNew("", areas.Suggested{ID: c.Area, Name: "C", Paths: []string{"e"}})
	f.mustRespond(f.areaRecord(ChangePaths, c.Area), undo)
	if got := f.area(c.Area); !slices.Equal(got.Paths, []string{"c"}) || got.PathsPinnedBy != split.ID {
		t.Fatalf("added paths undone %+v", got)
	}
	f.mustRespond(split, undo)
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c"}) {
		t.Fatalf("both undone %q", got)
	}
	f.mustRespond(madeC, undo)
	f.mustRespond(madeA, undo)

	f, _, c, _, _, split = splitTwice(t)
	f.mustRespond(split, keep)
	if err := errors.Join(f.store.UpdateArea(context.Background(), c.Area, "paul", AreaUpdate{AddPaths: []string{"b"}}),
		f.store.UpdateArea(context.Background(), c.Area, "paul", AreaUpdate{RemovePaths: []string{"b"}})); err != nil {
		t.Fatal(err)
	}
	f.mustRespond(split, undo)
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c", "C<A: "}) {
		t.Fatalf("edited, then undone %q", got)
	}
}

// What a person said of the area a split made holds: Undo of the split is
// refused when they kept or restored it, and leaves it when they set it as a
// feature's area.
func TestRespondUndoSplitYieldsToAPerson(t *testing.T) {
	undo := Response{Action: ResponseUndo}
	for name, change := range map[string]func(f *featureFixture, madeC AreaChange) error{
		"kept": func(f *featureFixture, madeC AreaChange) error {
			_, err := f.respond(madeC, Response{Action: ResponseKeep})
			return err
		},
		"restored": func(f *featureFixture, madeC AreaChange) error {
			_, err := f.respond(madeC, undo)
			return errors.Join(err, f.store.RestoreArea(context.Background(), madeC.Area, "paul", ""))
		},
	} {
		f, _, _, _, madeC, split := splitTwice(t)
		if err := change(f, madeC); err != nil {
			t.Fatal(err)
		}
		if _, err := f.respond(split, undo); !errors.Is(err, ErrResponseStale) {
			t.Fatalf("%s: %v", name, err)
		}
		if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a", "C<A: c"}) {
			t.Fatalf("%s: %q", name, got)
		}
	}
	f, _, c, _, _, split := splitTwice(t)
	f.setArea("a", c.Area)
	f.mustRespond(split, undo)
	if got := f.activeAreas(); !slices.Equal(got, []string{"A<: a c", "C<A: "}) || f.homes()["a"] != c.Area {
		t.Fatalf("set: %q, homes %v", got, f.homes())
	}
}

// Random suggestions, half of them over few paths, which then go back and
// forth: undone from newest to oldest, nothing is refused and the map is as
// it was before each. BAUM_UNDO_SEEDS runs more than the default.
func TestUndoRandomSuggestions(t *testing.T) {
	paths := []string{"a", "b", "c", "d", "e", "a/x", "a/y", "b/x", "b/x/z", "c/x"}
	features := map[string][][]string{}
	for i, p := range paths {
		features[fmt.Sprint("f", i)] = [][]string{{p + "/f.go"}}
	}
	f, _ := nestedFixture(t, features, nil)
	seeds := 30
	if n, err := strconv.Atoi(os.Getenv("BAUM_UNDO_SEEDS")); err == nil {
		seeds = n
	}
	// From before 141, which once failed.
	for seed := 130; seed < 130+seeds; seed++ {
		for _, table := range []string{"feature_area", "feature_area_change", "feature_area_member", "feature_area_state"} {
			f.exec(`DELETE FROM ` + table)
		}
		r := rand.New(rand.NewPCG(uint64(seed), 0))
		from := paths
		if seed%2 == 1 {
			from = paths[:3]
		}
		var trace []string
		var before [][]string
		var cut []int
		for range 2 + r.IntN(4) {
			list, err := f.store.FeatureAreas(context.Background(), repo)
			if err != nil {
				t.Fatal(err)
			}
			list = slices.DeleteFunc(list, func(a FeatureArea) bool { return a.State != AreaActive })
			before, cut = append(before, f.activeAreas()), append(cut, len(f.changes()))
			large := ""
			if len(list) > 0 && r.IntN(5) > 0 {
				large = list[r.IntN(len(list))].ID
			}
			var suggested []areas.Suggested
			for range 1 + r.IntN(3) {
				s := areas.Suggested{Name: fmt.Sprint("N", r.IntN(30))}
				switch {
				case len(list) > 0 && r.IntN(3) == 0:
					a := list[r.IntN(len(list))]
					s.Name, s.ID = a.Name, a.ID
				case len(list) > 0 && r.IntN(2) == 0:
					s.Parent = list[r.IntN(len(list))].ID
				case len(suggested) > 0 && r.IntN(2) == 0:
					s.Parent = suggested[0].Name
				}
				for range 1 + r.IntN(3) {
					s.Paths = append(s.Paths, from[r.IntN(len(from))])
				}
				s.Paths = slices.Compact(slices.Sorted(slices.Values(s.Paths)))
				suggested = append(suggested, s)
			}
			f.suggestNew(large, suggested...)
			trace = append(trace, fmt.Sprintf("large %s %+v\n-> %q", large, suggested, f.activeAreas()))
		}
		log := f.changes()
		for i := len(before) - 1; i >= 0; i-- {
			if err := f.undoModel(log[:len(log)-cut[i]]); err != nil {
				t.Fatalf("seed %d, suggestion %d: %v\n%s", seed, i, err, strings.Join(trace, "\n"))
			}
			log = log[len(log)-cut[i]:]
			if got := f.activeAreas(); !slices.Equal(got, before[i]) {
				t.Fatalf("seed %d, suggestion %d undone: %q, want %q\n%s", seed, i, got, before[i], strings.Join(trace, "\n"))
			}
		}
	}
}

// The record of a Move of an area without paths names the area.
func TestRespondMoveAreaWithoutPaths(t *testing.T) {
	for action, want := range map[string]string{ResponseMove: "Put C in A", ResponseWrong: "Marked wrong: Put C in A"} {
		f, a, c, _, madeC, _ := splitTwice(t)
		if err := f.store.UpdateArea(context.Background(), c.Area, "paul", AreaUpdate{RemovePaths: []string{"c"}}); err != nil {
			t.Fatal(err)
		}
		f.mustRespond(madeC, Response{Action: action, Target: a.Area})
		kind := map[string]string{ResponseMove: ChangeMoved, ResponseWrong: ChangeWrong}[action]
		if got := f.response(madeC, kind).Reason; got != want {
			t.Fatalf("%s: %q", action, got)
		}
	}
}

// answered answers the record through the API. When its Changed is called,
// the decisions are already placed: placed is d-s1's placement then.
func (f *timelineFixture) answered(c AreaChange, r Response) (placed placement) {
	f.t.Helper()
	calls := 0
	f.timeline.Changed = func() { calls++; placed = f.placement("d-s1") }
	body, err := json.Marshal(r)
	if err != nil {
		f.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/timeline/areas/changes/"+c.ID+"/respond", strings.NewReader(string(body))))
	if w.Code != 200 || calls != 1 {
		f.t.Fatalf("%s %s: %d %s, %d change events", r.Action, c.Kind, w.Code, w.Body, calls)
	}
	return placed
}

// listed is how many decisions the features list counts in the feature, -1
// for one not listed.
func (f *timelineFixture) listed(feature string) int {
	f.t.Helper()
	var page struct {
		Features []struct {
			ID            string `json:"id"`
			DecisionCount int    `json:"decision_count"`
		} `json:"features"`
	}
	if code := f.get("/api/timeline/features", nil, &page); code != 200 {
		f.t.Fatalf("features = %d", code)
	}
	for _, row := range page.Features {
		if row.ID == feature {
			return row.DecisionCount
		}
	}
	return -1
}

// A person's response that moves a pull request moves its sessions'
// decisions with it, before the feature log's next pass: in the features
// list, kept for the revision, and in each feature, also when the feature
// it left is deleted. The text of both features is put behind.
func TestResponsesPlaceDecisions(t *testing.T) {
	for _, c := range []struct {
		name string
		// from is where the record says the pull request came from.
		from     string
		response Response
		// to is the feature it goes to, "" for none and "new" for a new one.
		to string
	}{
		{"move", "", Response{Action: ResponseMove, Target: "F2"}, "F2"},
		{"move to a new feature", "", Response{Action: ResponseMove, Target: TargetNew}, "new"},
		{"move to none", "", Response{Action: ResponseMove, Target: TargetNone}, ""},
		{"undo", "F2", Response{Action: ResponseUndo}, "F2"},
		{"undo of a first placement", "", Response{Action: ResponseUndo}, ""},
		{"wrong, put in another", "", Response{Action: ResponseWrong, Target: "F2"}, "F2"},
		{"wrong, placed again", "", Response{Action: ResponseWrong, Retry: true}, ""},
	} {
		for _, emptied := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, emptied %v", c.name, emptied), func(t *testing.T) {
				f := newTimelineFixture(t)
				if emptied {
					// Nothing but the pull request holds F1.
					f.exec(`DELETE FROM feature_pull WHERE number=2`)
					f.exec(`DELETE FROM feature WHERE id='F3'`)
				}
				if f.listed("F1") != 1 || f.listed("F2") != 2 || f.shown("F1") != "d-s1*" {
					t.Fatalf("before: F1 lists %d, F2 %d, F1 shows %q", f.listed("F1"), f.listed("F2"), f.shown("F1"))
				}
				if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
					return addChange(context.Background(), tx, repo, AreaChange{Kind: ChangePullMoved, Actor: ActorModel},
						map[string]any{"feature": "F1", "pull_request": 1, "from": c.from, "to": "F1"}, f.clock.now)
				}); err != nil {
					t.Fatal(err)
				}
				f.exec(`UPDATE feature SET summarized_version=membership_version`)
				placed := f.answered(f.entry(ChangePullMoved, 1), c.response)
				to := c.to
				if to == "new" {
					to = f.featureOf(1)
				}
				if f.featureOf(1) != to || placed.FeatureID != to || f.featureExists("F1") == emptied {
					t.Fatalf("pull request 1 in %q, its decision in %q, want %q; F1 kept %v", f.featureOf(1), placed.FeatureID, to, f.featureExists("F1"))
				}
				if !emptied && (f.shown("F1") != "" || f.listed("F1") != 0) {
					t.Fatalf("F1 still shows %q, lists %d", f.shown("F1"), f.listed("F1"))
				}
				if want := map[string]int{"F2": 3}[to]; to != "" && (!strings.Contains(f.shown(to), "d-s1") || f.listed(to) != max(want, 1)) {
					t.Fatalf("%s shows %q, lists %d", to, f.shown(to), f.listed(to))
				}
				for _, id := range []string{"F1", to} {
					if id != "" && f.featureExists(id) {
						if _, _, clean := f.text(id); clean {
							t.Fatalf("%s' text still counts as current", id)
						}
					}
				}
				if n := f.place(); n != 0 {
					t.Fatalf("the next pass placed %d more", n)
				}
				if c.response.Retry {
					f.clock.now = f.clock.now.Add(time.Minute)
					f.backend.assign = func(string) (string, error) { return choose("new", "", "Other"), nil }
					f.assign(FeatureOptions{})
					f.place()
					if in := f.featureOf(1); in == "" || f.placement("d-s1").FeatureID != in {
						t.Fatalf("retried into %q, its decision in %q", in, f.placement("d-s1").FeatureID)
					}
				}
			})
		}
	}
}

// Undo of a merge and of a split returns the decisions with their pull
// requests, whether or not a pass placed them in between.
func TestUndoPlacesDecisions(t *testing.T) {
	ctx := context.Background()
	for _, between := range []bool{false, true} {
		t.Run(fmt.Sprintf("merge, placed between %v", between), func(t *testing.T) {
			f := newTimelineFixture(t)
			expected := map[string]int64{"F1": int64(f.membership("F1")), "F2": int64(f.membership("F2"))}
			if done, err := f.store.mergeFeature(ctx, f.live(), repo, "F2", "F1", expected, AreaChange{Actor: ActorModel}, f.clock.now); err != nil || !done {
				t.Fatalf("merge %v %v", done, err)
			}
			want := "d-s1*"
			if between {
				f.place()
				if p := f.placement("d-s1"); p.FeatureID != "F2" {
					t.Fatalf("merged: %+v", p)
				}
				want = "d-s1"
			}
			placed := f.answered(f.entry(ChangeFeatureMerged, 0), Response{Action: ResponseUndo})
			if placed.FeatureID != "F1" || f.shown("F1") != want || strings.Contains(f.shown("F2"), "d-s1") {
				t.Fatalf("placed %+v, F1 shows %q, F2 %q", placed, f.shown("F1"), f.shown("F2"))
			}
			if n := f.place(); n != 0 {
				t.Fatalf("the next pass placed %d more", n)
			}
		})
		t.Run(fmt.Sprintf("split, placed between %v", between), func(t *testing.T) {
			f := newTimelineFixture(t)
			expected := map[string]int64{"F1": int64(f.membership("F1"))}
			partition := consolidate.Partition{Parts: []consolidate.Part{{Title: "Button", Description: "Button.", PullRequests: []int{1}},
				{Title: "Export", Description: "Export.", PullRequests: []int{0}}}}
			if created, err := f.store.splitFeature(ctx, f.live(), repo, "F1", []consolidationPull{{Number: 1}, {Number: 2}}, partition, expected, AreaChange{Actor: ActorModel}, f.clock.now); err != nil || created != 1 {
				t.Fatalf("split = %d, %v", created, err)
			}
			part, want := f.featureOf(1), "d-s1*"
			if between {
				f.place()
				if p := f.placement("d-s1"); p.FeatureID != part {
					t.Fatalf("split: %+v", p)
				}
				want = "d-s1"
			}
			placed := f.answered(f.entry(ChangeFeatureSplit, 0), Response{Action: ResponseUndo})
			if placed.FeatureID != "F1" || f.shown("F1") != want || f.featureExists(part) {
				t.Fatalf("placed %+v, F1 shows %q, part kept %v", placed, f.shown("F1"), f.featureExists(part))
			}
			if n := f.place(); n != 0 {
				t.Fatalf("the next pass placed %d more", n)
			}
		})
	}
}

// A session in the merged feature on its own leaves the survivor with its
// decisions too, when they were answered there since.
func TestUndoMergePlacesOwnSessions(t *testing.T) {
	f := newTimelineFixture(t)
	expected := map[string]int64{"F1": int64(f.membership("F1")), "F2": int64(f.membership("F2"))}
	if done, err := f.store.mergeFeature(context.Background(), f.live(), repo, "F1", "F2", expected, AreaChange{Actor: ActorModel}, f.clock.now); err != nil || !done {
		t.Fatalf("merge %v %v", done, err)
	}
	f.resolveFixtureDecisions(repo, []SessionKey{{Agent: "claude-code", ID: "s2"}})
	if !strings.Contains(f.shown("F1"), "d-s2") {
		t.Fatalf("merged, F1 shows %q", f.shown("F1"))
	}
	f.answered(f.entry(ChangeFeatureMerged, 0), Response{Action: ResponseUndo})
	if f.shown("F1") != "d-s1*" {
		t.Fatalf("F1 shows %q", f.shown("F1"))
	}
}

// A rename and a placement held off leave the decisions where they are, with
// their semantic answers.
func TestRenameAndHeldPlacementKeepDecisions(t *testing.T) {
	f := newTimelineFixture(t)
	before := f.placement("d-s1")
	title := "CSV export"
	if _, err := f.store.EditFeature(context.Background(), "F1", "paul", FeatureEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO feature_pull_pin(version_id, repository, number, login, at) VALUES (?,?,1,'paul',0)`, f.live(), repo)
	if _, err := f.store.placePull(context.Background(), f.live(), repo, placedPull{Number: 1, HeadSHA: "h1"}, placeTarget{FeatureID: "F2"}, f.clock.now); !errors.Is(err, errPlacementHeld) {
		t.Fatalf("placed: %v", err)
	}
	if n := f.place(); n != 0 || f.placement("d-s1") != before || f.shown("F1") != "d-s1*" {
		t.Fatalf("%d rows written, %+v was %+v, F1 shows %q", n, f.placement("d-s1"), before, f.shown("F1"))
	}
}

// The sessions a response moved are found from the record's pull requests by
// index: no table of commits or sessions is read through, also once SQLite
// has statistics to pick another order by.
func TestAnsweredSessionsUseIndexes(t *testing.T) {
	f := newTimelineFixture(t)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i<1999)
INSERT INTO pull_commit(repository, number, sha, committed_at) SELECT ?, 10+i/20, 'x'||i, 0 FROM n`, repo)
	f.exec(`INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence)
SELECT 'claude-code', 's'||(number%50), repository, sha, 'checkpoint', 1 FROM pull_commit WHERE number>=10`)
	check := func(when string) {
		t.Helper()
		plan, err := collect(func(rows *sql.Rows) (string, error) {
			var id, parent, unused int
			var detail string
			return detail, rows.Scan(&id, &parent, &unused, &detail)
		})(f.store.db.Query(`EXPLAIN QUERY PLAN `+answeredSessions, "change", repo))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(plan, "\n")
		last := -1
		for _, step := range []string{"SCAN pulls", "SEARCH pc USING COVERING INDEX sqlite_autoindex_pull_commit_1 (repository=? AND number=?)",
			"SEARCH sc USING COVERING INDEX sqlite_autoindex_session_commit_1 (repository=? AND sha=?)", "SEARCH cs USING INDEX sqlite_autoindex_capture_session_1 (agent=? AND session_id=?)"} {
			at := strings.Index(text, step)
			if at <= last {
				t.Fatalf("%s: %q missing or out of order in\n%s", when, step, text)
			}
			last = at
		}
		if strings.Count(text, "SEARCH cs USING INDEX sqlite_autoindex_capture_session_1 (agent=? AND session_id=?)") != 2 {
			t.Fatalf("%s: a merged feature's own sessions are not looked up by key:\n%s", when, text)
		}
	}
	check("no statistics")
	f.exec(`ANALYZE`)
	check("with statistics")
}

// A session captured under another repository, linked to a commit of the pull
// request moved or in the merged feature on its own, gets no placement in
// this one, though its decision was stored here before it moved there and
// cites a file of a pull request it is linked to; the others are placed.
func TestResponsesPlaceOnlyTheRepositorysSessions(t *testing.T) {
	stray := func(f *timelineFixture) (n int) {
		f.t.Helper()
		if err := f.store.db.QueryRow(`SELECT count(*) FROM feature_decision WHERE repository=? AND decision_id='d-g1'`, repo).Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		return n
	}
	t.Run("linked", func(t *testing.T) {
		f := newTimelineFixture(t)
		f.exec(`UPDATE decision SET repository=? WHERE decision_id='d-g1'`, repo)
		f.pull(1, "Export widgets as CSV", t0, "h1", []string{"export.go", "count.go"})
		f.exec(`INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence) VALUES ('codex','g1',?,'c1','checkpoint',1)`, repo)
		if err := f.store.inTx(context.Background(), func(tx *sql.Tx) error {
			return addChange(context.Background(), tx, repo, AreaChange{Kind: ChangePullMoved, Actor: ActorModel},
				map[string]any{"feature": "F1", "pull_request": 1, "from": "", "to": "F1"}, f.clock.now)
		}); err != nil {
			t.Fatal(err)
		}
		if placed := f.answered(f.entry(ChangePullMoved, 1), Response{Action: ResponseMove, Target: "F2"}); placed.FeatureID != "F2" || stray(f) != 0 {
			t.Fatalf("placed %+v, %d stray rows", placed, stray(f))
		}
	})
	t.Run("on its own", func(t *testing.T) {
		f := newTimelineFixture(t)
		f.exec(`UPDATE decision SET repository=? WHERE decision_id='d-g1'`, repo)
		f.exec(`INSERT INTO feature_session(version_id, repository, agent, session_id, feature_id, assigned_at) VALUES (?,?,'codex','g1','F1',0)`, f.live(), repo)
		// Its pull request is in the survivor, so not in the merge's record.
		f.pull(3, "Count gadgets", t0, "h3", []string{"count.go"})
		f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at) VALUES (?,?,3,'F2','assigner',0)`, f.live(), repo)
		f.exec(`INSERT INTO pull_commit(repository, number, sha, committed_at) VALUES (?,3,'c3',0)`, repo)
		f.exec(`INSERT INTO session_commit(agent, session_id, repository, sha, method, confidence) VALUES ('codex','g1',?,'c3','checkpoint',1)`, repo)
		expected := map[string]int64{"F1": int64(f.membership("F1")), "F2": int64(f.membership("F2"))}
		if done, err := f.store.mergeFeature(context.Background(), f.live(), repo, "F2", "F1", expected, AreaChange{Actor: ActorModel}, f.clock.now); err != nil || !done {
			t.Fatalf("merge %v %v", done, err)
		}
		f.place()
		if placed := f.answered(f.entry(ChangeFeatureMerged, 0), Response{Action: ResponseUndo}); placed.FeatureID != "F1" || stray(f) != 0 {
			t.Fatalf("placed %+v, %d stray rows", placed, stray(f))
		}
	})
}

// A response to a change of an area, also one inside another, moves no pull
// request: it places no decisions, and leaves the revision the next pass
// places them by.
func TestAreaResponsesPlaceNothing(t *testing.T) {
	for _, c := range []struct{ kind, action string }{
		{ChangeCreate, ResponseUndo}, {ChangeCreate, ResponseMove}, {ChangeCreate, ResponseWrong},
		{ChangePaths, ResponseUndo}, {ChangePaths, ResponseMove}, {ChangePaths, ResponseWrong},
		{ChangeSplit, ResponseUndo}, {ChangeSplit, ResponseMove},
	} {
		t.Run(c.kind+" "+c.action, func(t *testing.T) {
			f := newTimelineFixture(t)
			big, site, guides, entry := f.splitAreas()
			f.exec(`UPDATE feature_area SET parent_id=? WHERE id=?`, big, site)
			switch c.kind {
			case ChangeCreate:
				_, entry = f.modelMade(ActorModel, "Export", site, "export.go")
				f.modelMade(ActorModel, "Inner", entry.Area, "inner")
			case ChangePaths:
				entry = f.areaRecord(ChangePaths, site)
			}
			r := Response{Action: c.action}
			if c.action != ResponseUndo {
				r.Target = guides
			}
			state := func() (rows, revision int) {
				t.Helper()
				if err := f.store.db.QueryRow(`SELECT (SELECT count(*) FROM feature_decision WHERE repository=?1),
(SELECT revision FROM timeline_revision WHERE repository=?1)`, repo).Scan(&rows, &revision); err != nil {
					t.Fatal(err)
				}
				return rows, revision
			}
			// Any placing would write the missing rows again.
			f.exec(`DELETE FROM feature_decision WHERE repository=?`, repo)
			_, before := state()
			f.answered(entry, r)
			if rows, revision := state(); rows != 0 || revision != before {
				t.Fatalf("%d rows placed, revision %d was %d", rows, revision, before)
			}
			if f.place() == 0 {
				t.Fatal("a pass places nothing either")
			}
		})
	}
}
