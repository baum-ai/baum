package decisionlog

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/features/assign"
)

// Each check but the close call makes a placement unsure when it fails and
// none supports it; one nothing backs or counts against is not unsure.
func TestAssessPlacement(t *testing.T) {
	units := func(share float64, files, links, linear int) featureEvidence {
		return featureEvidence{ID: "units", Title: "Review units", Share: share, Files: files, Distinctive: files, Links: links, Direct: links, Linear: linear, Issues: linear}
	}
	capture := func(share float64, files, links, linear int) featureEvidence {
		return featureEvidence{ID: "capture", Title: "Session capture", Share: share, Files: files, Distinctive: files, Links: links, Direct: links, Linear: linear, Issues: linear}
	}
	// Widely shared files, plain mentions and shared projects are weaker.
	with := func(f featureEvidence, change func(*featureEvidence)) featureEvidence { change(&f); return f }
	hubs := func(distinctive int) func(*featureEvidence) {
		return func(f *featureEvidence) { f.Distinctive = distinctive }
	}
	mentioned := func(f *featureEvidence) { f.Direct = 0 }
	mention := func(f *featureEvidence) { f.Links++ }
	unread := func(f *featureEvidence) { f.Unread = 1 }
	byProject := func(f *featureEvidence) { f.Issues = 0 }
	for _, c := range []struct {
		name     string
		in       placementEvidence
		fails    []string
		supports []string
		reason   string
		favoured string
	}{
		{name: "supported", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{capture(.1, 1, 0, 0), units(.8, 8, 2, 3)}},
			supports: []string{checkCode, checkLinks, checkLinear}},
		{name: "code", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.3, 3, 0, 0), capture(.6, 6, 0, 0)}},
			fails: []string{checkCode}, reason: "Placed in Review units, but most of its code is in Session capture", favoured: "capture"},
		{name: "code, not most", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), capture(.3, 3, 0, 0)}},
			fails: []string{checkCode}, reason: "Placed in Review units, but more of its code is in Session capture", favoured: "capture"},
		{name: "code, too few files", in: placementEvidence{Chosen: "units", Paths: 2, Features: []featureEvidence{units(0, 0, 1, 0), capture(1, 2, 0, 0)}},
			supports: []string{checkLinks}},
		{name: "code, under twice", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.4, 4, 1, 0), capture(.6, 6, 0, 0)}},
			supports: []string{checkLinks}},
		{name: "links", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), capture(0, 0, 1, 0)}},
			fails: []string{checkLinks}, reason: "Placed in Review units, but more pull requests stacked with it or sharing a session are in Session capture", favoured: "capture"},
		{name: "linear", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 1), capture(0, 0, 0, 2)}},
			fails: []string{checkLinear}, reason: "Placed in Review units, but more pull requests for the same Linear issue are in Session capture", favoured: "capture"},
		{name: "linear, one for the issue supports", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 1), with(capture(0, 0, 0, 9), byProject)}},
			supports: []string{checkLinear}},
		{name: "linear, one by project does not", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(0, 0, 0, 1), byProject), capture(0, 0, 0, 0)}}},
		{name: "equal code, ahead by one mention", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(.5, 5, 1, 0), mentioned), capture(.5, 5, 0, 0)}},
			supports: []string{checkLinks}},
		{name: "equal code, ahead by project", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(.5, 5, 0, 2), byProject), capture(.5, 5, 0, 0)}},
			supports: []string{checkLinear}},
		{name: "unread files", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(0, 0, 0, 0), unread), capture(.6, 6, 0, 0)}}},
		{name: "unread files elsewhere", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), with(capture(.1, 1, 0, 0), unread)}}},
		{name: "unread files, linked elsewhere", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(0, 0, 0, 0), unread), capture(0, 0, 1, 0)}},
			fails: []string{checkLinks}, reason: "Placed in Review units, but more pull requests stacked with it or sharing a session are in Session capture", favoured: "capture"},
		{name: "linear, only one", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 0, 0), capture(0, 0, 0, 1)}},
			supports: []string{checkCode}},
		{name: "code, widely shared files", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 1, 0), with(capture(.4, 5, 0, 0), hubs(2))}},
			supports: []string{checkLinks}},
		{name: "code, enough distinctive files", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), with(capture(.4, 5, 0, 0), hubs(3))}},
			fails: []string{checkCode}, reason: "Placed in Review units, but more of its code is in Session capture", favoured: "capture"},
		{name: "links, one mention", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 0, 0), with(capture(0, 0, 1, 0), mentioned)}},
			supports: []string{checkCode}},
		{name: "links, two mentions", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), with(capture(0, 0, 2, 0), mentioned)}},
			fails: []string{checkLinks}, reason: "Placed in Review units, but it mentions more pull requests in Session capture", favoured: "capture"},
		{name: "links, under twice", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 2, 0), capture(0, 0, 3, 0)}},
			supports: []string{checkCode}},
		{name: "links, one mention supports", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(0, 0, 1, 0), mentioned), capture(0, 0, 0, 0)}},
			supports: []string{checkLinks}},
		{name: "linear, project elsewhere", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 0, 0), with(capture(0, 0, 0, 9), byProject)}},
			supports: []string{checkCode}},
		{name: "linear, project supports", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{with(units(0, 0, 0, 5), byProject), with(capture(0, 0, 0, 4), byProject)}},
			supports: []string{checkLinear}},
		{name: "linear, issues over a project", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 2), with(capture(0, 0, 0, 9), byProject)}},
			supports: []string{checkLinear}},
		{name: "close call, code ahead", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{capture(.4, 4, 1, 0), units(.5, 5, 1, 0)}},
			fails: []string{checkCloseCall}, supports: []string{checkCode}},
		{name: "close on one signal only", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{capture(.4, 4, 0, 0), units(.5, 5, 1, 0)}},
			supports: []string{checkCode, checkLinks}},
		{name: "links, a direct one over two mentions", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 1, 0), with(capture(0, 0, 2, 0), mentioned)}},
			supports: []string{checkLinks}},
		{name: "links, mentions behind more direct ones", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 2, 0), capture(0, 0, 3, 0),
			{ID: "sync", Title: "Sync", Links: 4}}}, supports: []string{checkCode}},
		{name: "links, one direct each and a mention", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 1, 0), with(capture(0, 0, 1, 0), mention)}},
			supports: []string{checkCode}},
		{name: "close call alone: equal code, one direct each and a mention", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.5, 5, 1, 0), with(capture(.5, 5, 1, 0), mention)}},
			fails: []string{checkCloseCall}},
		{name: "equal code, a direct link over a mention", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.5, 5, 1, 0), with(capture(.5, 5, 1, 0), mentioned)}},
			supports: []string{checkLinks}},
		{name: "equal code, issues over a project", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.5, 5, 0, 3), with(capture(.5, 5, 0, 3), byProject)}},
			supports: []string{checkLinear}},
		{name: "close, but not one of the best two", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.30, 3, 1, 0), capture(.34, 3, 1, 0), {ID: "sync", Title: "Sync", Share: .33, Files: 3, Distinctive: 3, Links: 1, Direct: 1}}}},
		{name: "new feature", in: placementEvidence{Title: "Export", Starts: true, Paths: 10, Distinctive: 10, Features: []featureEvidence{units(.4, 4, 0, 0)}},
			supports: []string{checkNewUnit}},
		{name: "new unit, two files", in: placementEvidence{Title: "Export", Starts: true, Paths: 2, Distinctive: 2, Features: []featureEvidence{units(1, 2, 0, 0)}},
			supports: []string{checkNewUnit}},
		{name: "new unit, three files", in: placementEvidence{Title: "Export", Starts: true, Paths: 4, Distinctive: 3, Features: []featureEvidence{with(units(.9, 4, 0, 0), hubs(3))}},
			fails: []string{checkNewUnit}, reason: "Started Export, but most of its code that few changes share is in Review units", favoured: "units"},
		{name: "new unit, held mostly by hub files", in: placementEvidence{Title: "Export", Starts: true, Paths: 12, Distinctive: 8, Features: []featureEvidence{with(units(.4, 7, 0, 0), hubs(3))}},
			supports: []string{checkNewUnit}},
		{name: "new unit, hub files only held", in: placementEvidence{Title: "Export", Starts: true, Paths: 4, Distinctive: 1, Features: []featureEvidence{with(units(.6, 3, 0, 0), hubs(0))}},
			supports: []string{checkNewUnit}},
		{name: "new feature in hub files", in: placementEvidence{Title: "Export", Starts: true, Paths: 3, Features: []featureEvidence{with(units(.6, 3, 0, 0), hubs(0))}}},
		{name: "new feature without files", in: placementEvidence{Title: "Export", Starts: true}},
		{name: "new feature in hub files, linked elsewhere", in: placementEvidence{Title: "Export", Starts: true, Paths: 3, Features: []featureEvidence{with(units(.6, 3, 1, 0), hubs(0))}},
			fails: []string{checkLinks}, reason: "Started Export, but more pull requests stacked with it or sharing a session are in Review units", favoured: "units"},
		{name: "new feature without files, issue elsewhere", in: placementEvidence{Title: "Export", Starts: true, Features: []featureEvidence{units(0, 0, 0, 2)}},
			fails: []string{checkLinear}, reason: "Started Export, but more pull requests for the same Linear issue are in Review units", favoured: "units"},
		{name: "new feature in hub files, source missing", in: placementEvidence{Title: "Export", Starts: true, Paths: 3, Missing: []string{missingSource}, Features: []featureEvidence{with(units(.6, 3, 0, 0), hubs(0))}},
			fails: []string{checkMissingInput}, reason: "Started Export, but its own source was not available"},
		{name: "new feature, linked elsewhere", in: placementEvidence{Title: "Export", Starts: true, Paths: 10, Distinctive: 1, Features: []featureEvidence{units(0, 0, 1, 0)}},
			fails: []string{checkLinks}, supports: []string{checkNewUnit}},
		{name: "new unit", in: placementEvidence{Title: "Export", Starts: true, Paths: 10, Distinctive: 10, Features: []featureEvidence{units(.1, 1, 0, 0), capture(.5, 5, 0, 0)}},
			fails: []string{checkNewUnit}, reason: "Started Export, but half of its code is in Session capture", favoured: "capture"},
		{name: "no support", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(0, 0, 0, 0), capture(.1, 1, 0, 0)}}},
		// Each with another check supporting the placement.
		{name: "code, linked", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.3, 3, 1, 0), capture(.6, 6, 0, 0)}},
			fails: []string{checkCode}, supports: []string{checkLinks}},
		{name: "links, code here", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 0, 0), capture(0, 0, 1, 0)}},
			fails: []string{checkLinks}, supports: []string{checkCode}},
		{name: "linear, code here", in: placementEvidence{Chosen: "units", Paths: 10, Features: []featureEvidence{units(.8, 8, 0, 1), capture(0, 0, 0, 2)}},
			fails: []string{checkLinear}, supports: []string{checkCode}},
		{name: "new unit, linked", in: placementEvidence{Chosen: "units", Starts: true, Paths: 10, Distinctive: 10, Features: []featureEvidence{units(0, 0, 1, 0), capture(.6, 6, 0, 0)}},
			fails: []string{checkNewUnit}, supports: []string{checkLinks}},
		{name: "missing input, code here", in: placementEvidence{Chosen: "units", Paths: 10, Missing: []string{missingCut}, Features: []featureEvidence{units(.8, 8, 0, 0)}},
			fails: []string{checkMissingInput}, supports: []string{checkCode}},
		{name: "missing input", in: placementEvidence{Chosen: "units", Paths: 10, Missing: []string{missingCut}, Features: []featureEvidence{units(0, 0, 0, 0)}},
			fails: []string{checkMissingInput}, reason: "Placed in Review units, but the model was not shown all of its files or decisions"},
		{name: "two fail, the first gives the reason", in: placementEvidence{Chosen: "units", Paths: 10, Missing: []string{missingCut}, Features: []featureEvidence{units(0, 0, 0, 0), capture(0, 0, 1, 0)}},
			fails: []string{checkLinks, checkMissingInput}, reason: "Placed in Review units, but more pull requests stacked with it or sharing a session are in Session capture", favoured: "capture"},
		{name: "close call and missing input", in: placementEvidence{Chosen: "units", Paths: 10, Missing: []string{missingCut}, Features: []featureEvidence{units(.5, 5, 0, 0), capture(.5, 5, 0, 0)}},
			fails: []string{checkCloseCall, checkMissingInput}, reason: "Placed in Review units, but the model was not shown all of its files or decisions"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := assessPlacement(c.in)
			want := map[string]string{checkNewUnit: checkSilent, checkCode: checkSilent, checkLinks: checkSilent,
				checkLinear: checkSilent, checkCloseCall: checkSilent, checkMissingInput: checkSilent}
			for _, name := range c.supports {
				want[name] = checkSupports
			}
			for _, name := range c.fails {
				want[name] = checkFails
			}
			favoured := ""
			if got.Favoured != nil {
				favoured = got.Favoured.ID
			}
			if !reflect.DeepEqual(got.results(), want) || got.Unsure != (c.reason != "") || got.Reason != c.reason || favoured != c.favoured {
				t.Fatalf("results %v, want %v\nunsure %v: %q, favoured %q", got.results(), want, got.Unsure, got.Reason, favoured)
			}
			slices.Reverse(c.in.Features)
			if again := assessPlacement(c.in); !reflect.DeepEqual(again, got) {
				t.Fatalf("another order: %+v, want %+v", again, got)
			}
		})
	}
}

// judged is the stored judgment's checks of an item.
func (f *featureFixture) judged(kind, item string) *placementAssessment {
	f.t.Helper()
	var data string
	if err := f.store.db.QueryRow(`SELECT context_json FROM feature_judgment WHERE kind=? AND item=?`, kind, item).Scan(&data); err != nil {
		f.t.Fatal(err)
	}
	var judgment placementContext
	if err := json.Unmarshal([]byte(data), &judgment); err != nil {
		f.t.Fatal(err)
	}
	return judgment.Evidence
}

// A placement's checks are stored with its judgment and, short, with its
// change record; a session's only with its judgment. The item's own earlier
// placement is no evidence.
func TestPlacementEvidenceStored(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(time.Hour)
	var inputs []string
	place := func(number int, title, feature string, paths ...string) AreaChange {
		t.Helper()
		f.pull(number, title, t0.Add(time.Duration(number)*time.Minute), fmt.Sprintf("h%d", number), paths)
		f.backend.assign = pickTitle(&inputs, feature)
		f.assign(FeatureOptions{})
		return f.changes()[0]
	}
	type detail struct {
		Version       string            `json:"checks_version"`
		Checks        map[string]string `json:"checks"`
		Reason        string            `json:"unsure_reason"`
		Favoured      string            `json:"favoured"`
		FavouredTitle string            `json:"favoured_title"`
	}
	read := func(c AreaChange) detail {
		t.Helper()
		var d detail
		if err := json.Unmarshal(c.Detail, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if c := place(1, "Export widgets", "Widgets", "a", "b", "c", "d"); c.Kind != ChangeFeatureStarted || c.Unsure {
		t.Fatalf("a first feature is unsure: %+v", c)
	}
	place(2, "Widget sync", "Widget sync", "q")
	widgets := f.featureOf(1)

	if c := place(3, "Export more", "Widgets", "a", "b", "c"); c.Unsure || read(c).Checks[checkCode] != checkSupports || read(c).Reason != "" || read(c).Favoured != "" {
		t.Fatalf("a supported placement: %+v", c)
	}
	unsure := place(4, "Export again", "Widget sync", "a", "b", "c")
	d := read(unsure)
	reason := "Placed in Widget sync, but most of its code is in Widgets"
	if !unsure.Unsure || d.Version != placementChecksVersion || d.Checks[checkCode] != checkFails || len(d.Checks) != 6 || d.Reason != reason ||
		d.Favoured != widgets || d.FavouredTitle != "Widgets" {
		t.Fatalf("an unsure placement: %+v %s", unsure, unsure.Detail)
	}
	stored := f.judged(kindPull, "4")
	if stored == nil || !stored.Unsure || stored.Reason != reason || stored.Paths != 3 || !reflect.DeepEqual(stored.results(), d.Checks) ||
		stored.Favoured == nil || *stored.Favoured != (featureEvidence{ID: widgets, Title: "Widgets", Share: 1, Files: 3, Distinctive: 3}) {
		t.Fatalf("judgment = %+v", stored)
	}
	if n := f.count(`SELECT count(*) FROM feature_area_change WHERE unsure != 0`); n != 1 {
		t.Fatalf("%d unsure records", n)
	}

	// Moved once merged: its own files in Widget sync count for nothing.
	f.exec(`UPDATE pull_request SET merged_at=?, state='closed' WHERE number=4`, f.clock.now.UnixMilli())
	f.backend.assign = pickTitle(&inputs, "Widgets")
	f.assign(FeatureOptions{})
	if c := f.changes()[0]; c.Kind != ChangePullMoved || c.Unsure || read(c).Checks[checkCode] != checkSupports {
		t.Fatalf("the move: %+v %s", c, c.Detail)
	}
	// The record stays as it was judged, and its answer is not unsure.
	f.mustRespond(f.changes()[0], Response{Action: ResponseKeep})
	again, err := f.store.AreaChange(context.Background(), unsure.ID)
	if err != nil || !again.Unsure || string(again.Detail) != string(unsure.Detail) || f.changes()[0].Responses[0].Unsure {
		t.Fatalf("after the move: %+v, %v", again, err)
	}

	// A session with no source of its own.
	records := len(f.changes())
	f.saveSession("s1", "a")
	f.clock.now = f.clock.now.Add(20 * time.Minute)
	f.assign(FeatureOptions{})
	session := f.judged(kindSession, "claude-code/s1")
	if session == nil || session.Unsure || session.Reason != "" || session.results()[checkMissingInput] != checkFails || session.results()[checkCode] != checkSupports || len(f.changes()) != records {
		t.Fatalf("session = %+v, %d records, had %d", session, len(f.changes()), records)
	}
}

// Links and Linear issues count for every feature, also one the call did
// not offer.
func TestPlacementEvidenceLinksAndLinear(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(time.Hour)
	titled := func(user string) (string, error) {
		var input struct{ Item struct{ Title string } }
		if err := json.Unmarshal([]byte(user), &input); err != nil {
			return "", err
		}
		return choose("new", "", input.Item.Title), nil
	}
	f.backend.assign = titled
	f.pull(1, "Exports", t0.Add(time.Minute), "h1", []string{"a"})
	f.assign(FeatureOptions{})
	var inputs []string
	f.pull(2, "More exports", t0.Add(2*time.Minute), "h2", []string{"a"})
	f.backend.assign = pickTitle(&inputs, "Exports")
	f.assign(FeatureOptions{})
	f.linkIssue(1, "TEAM-2", "Two", "Exporting")
	f.linkIssue(2, "TEAM-2", "Two", "")
	f.clock.now = f.clock.now.Add(time.Hour)
	for n := range FeatureCandidates {
		f.pull(10+n, fmt.Sprintf("Other %02d", n), t0.Add(time.Duration(10+n)*time.Minute), fmt.Sprintf("o%d", n), []string{fmt.Sprintf("o%d", n)})
	}
	f.backend.assign = titled
	f.assign(FeatureOptions{})

	f.pull(40, "Sync, after #10", t0.Add(40*time.Minute), "h40", []string{"o0"})
	f.linkIssue(40, "TEAM-2", "Two", "Exporting")
	f.backend.assign = pickTitle(&inputs, "Other 00")
	f.assign(FeatureOptions{})
	if offered(t, inputs[len(inputs)-1], "Exports") {
		t.Fatal("Exports is offered")
	}
	got := f.judged(kindPull, "40")
	if got.Chosen.Links != 1 || got.results()[checkLinks] != checkSupports || got.results()[checkCode] != checkSupports ||
		got.results()[checkLinear] != checkFails || got.Unsure || got.Favoured != nil {
		t.Fatalf("evidence = %+v", got)
	}
	if i := slices.IndexFunc(got.Checks, func(c placementCheck) bool { return c.Name == checkLinear }); got.Checks[i].Other.ID != f.featureOf(1) || got.Checks[i].Other.Issues != 2 {
		t.Fatalf("linear = %+v", got.Checks[i])
	}

	// Only their project shared, and #1 only mentioned: neither fails.
	f.pull(41, "Sync again, after #1 and #10", t0.Add(41*time.Minute), "h41", []string{"o0"}, strings.Repeat("Long. ", 1000))
	f.linkIssue(41, "TEAM-9", "Nine", "Exporting")
	f.linkIssue(2, "TEAM-3", "Three", "Exporting")
	f.assign(FeatureOptions{})
	got = f.judged(kindPull, "41")
	if i := slices.IndexFunc(got.Checks, func(c placementCheck) bool { return c.Name == checkLinear }); got.Unsure ||
		got.Chosen.Links != 1 || got.Chosen.Direct != 0 || got.Checks[i].Other.Linear != 2 || got.Checks[i].Other.Issues != 0 {
		t.Fatalf("near misses = %+v", got)
	}
}

// evidenceOf assesses pull request 9, touching paths, placed in chosen.
func evidenceOf(found []*candidateFeature, chosen string, paths ...string) placementAssessment {
	item := assign.Item{PullRequest: &assign.PullRequest{Paths: paths}}
	return assessPlacement(rankedCandidates{found: found}.evidence(item, placedPull{Number: 9, PathsKnown: true}, nil, chosen, "Export", &SourceContext{}))
}

// heldFiles is a feature whose pull request number touched paths.
func heldFiles(id string, number int, paths ...string) *candidateFeature {
	return &candidateFeature{ID: id, Title: id, materialized: true, Paths: paths, PullRequests: []candidatePull{{Number: number, Paths: paths}}}
}

// Files many features hold are not distinctive, and alone fail nothing.
func TestPlacementEvidenceHubFiles(t *testing.T) {
	found := []*candidateFeature{heldFiles("chosen", 1), heldFiles("a", 2, "x", "y", "z", "own")}
	for i, id := range []string{"b", "c", "d"} {
		found = append(found, heldFiles(id, 3+i, "x", "y", "z"))
	}
	got := evidenceOf(found, "chosen", "x", "y", "z", "own", "new")
	if a := got.Checks[1].Other; a.ID != "a" || a.Files != 4 || a.Distinctive != 1 || got.Distinctive != 2 || got.results()[checkCode] != checkSilent {
		t.Fatalf("evidence %+v", got)
	}
	if got := evidenceOf(found, "", "x", "y", "z", "new"); got.Unsure {
		t.Fatalf("hub files fail a new feature: %+v", got)
	}
}

// A new feature all of whose files three features hold is suspect, though
// each one's share is a third.
func TestPlacementEvidenceNewUnitCoverage(t *testing.T) {
	var paths []string
	for n := range 9 {
		paths = append(paths, fmt.Sprintf("f%d", n))
	}
	found := []*candidateFeature{heldFiles("a", 1, paths...), heldFiles("b", 2, paths...), heldFiles("c", 3, paths...)}
	if got := evidenceOf(found, "", paths...); got.results()[checkNewUnit] != checkFails || got.Favoured.ID != "a" ||
		got.Reason != "Started Export, but most of its code is in a" {
		t.Fatalf("evidence %+v", got)
	}
}

// Few shared files do not outweigh more that the chosen feature shares.
func TestPlacementEvidenceSharedFiles(t *testing.T) {
	paths := []string{"s1", "s2", "s3", "s4", "a1", "a2", "a3"}
	found := []*candidateFeature{heldFiles("chosen", 1, paths[:4]...), heldFiles("b", 2, paths[:4]...), heldFiles("c", 3, paths[:4]...), heldFiles("alone", 4, paths[4:]...)}
	if got := evidenceOf(found, "chosen", paths...); got.results()[checkCode] != checkSilent {
		t.Fatalf("evidence %+v", got)
	}
}

// Folders a map build gave a feature are no files it touched: they count
// for and against nothing, and a feature known only from them is never
// favoured. Choosing one starts it.
func TestPlacementEvidenceScopes(t *testing.T) {
	scoped := func(id string, materialized bool) *candidateFeature {
		f := &candidateFeature{ID: id, Title: id, materialized: materialized, Paths: []string{"app", "app/a", "app/b", "app/c"}}
		f.Scopes = []FeatureScope{{FeatureID: id}}
		f.Scopes[0].Paths = []string{"app"}
		// The ranking counts a mention of a scope's example as a link.
		f.Scopes[0].Examples, f.Links.Mentioned = []int{7, 8}, []int32{7, 8}
		return f
	}
	found := []*candidateFeature{heldFiles("chosen", 1, "app/a"), scoped("broad", true), scoped("source", false)}
	if got := evidenceOf(found, "chosen", "app/a", "app/b", "app/c"); got.Unsure || got.Favoured != nil {
		t.Fatalf("existing: %+v", got)
	}
	if got := evidenceOf(found, "", "app/a", "app/b", "app/c"); got.Unsure || got.Favoured != nil {
		t.Fatalf("new: %+v", got)
	}
	if got := evidenceOf(found, "source", "app/a", "app/b", "app/c"); got.Unsure || got.results()[checkNewUnit] != checkSupports {
		t.Fatalf("source only: %+v", got)
	}
	found[0] = heldFiles("chosen", 1, "app/a", "app/b", "app/c")
	if got := evidenceOf(found, "source", "app/a", "app/b", "app/c"); got.Reason != "Placed in source, but most of its code is in chosen" {
		t.Fatalf("source only, held: %+v", got)
	}
}

// What the item was placed without, from what the placement read: unsure
// when nothing supports the placement.
func TestPlacementEvidenceMissingInput(t *testing.T) {
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("p%03d", i)
	}
	pull := func(paths ...string) assign.Item {
		return assign.Item{PullRequest: &assign.PullRequest{Paths: paths}}
	}
	session := func(files ...string) assign.Item {
		return assign.Item{Session: &assign.Session{Decisions: []assign.Decision{{Files: files}}}}
	}
	at := func(resolution string) *SourceContext { return &SourceContext{Resolution: resolution} }
	for _, c := range []struct {
		name    string
		item    assign.Item
		known   bool
		source  *SourceContext
		missing string
		reason  string
	}{
		{"nothing", pull("p000"), true, at("recorded_commit"), "", ""},
		{"a linked commit", session("p000"), false, at("linked_session_commit"), "", ""},
		{"no source", pull("p000"), true, nil, missingSource, "its own source was not available"},
		{"the map's source", session("p000"), false, at("feature_map_context"), missingSource, "its own source was not available"},
		{"the repository's source", session("p000"), false, at("current_repository_context"), missingSource, "its own source was not available"},
		{"paths not read", pull(), false, at("recorded_commit"), missingPaths, "the files it touches are not known"},
		{"a session citing nothing", session(), false, at("linked_session_commit"), missingPaths, "the files it touches are not known"},
		{"paths left out", pull(many...), true, at("recorded_commit"), missingCut, "the model was not shown all of its files or decisions"},
	} {
		in := rankedCandidates{found: []*candidateFeature{heldFiles("f", 1)}}.evidence(c.item, placedPull{Number: 9, PathsKnown: c.known}, nil, "f", "", c.source)
		got := assessPlacement(in)
		if c.missing == "" {
			if len(in.Missing) != 0 || got.Unsure {
				t.Errorf("%s: %+v", c.name, got)
			}
			continue
		}
		if !slices.Equal(in.Missing, []string{c.missing}) || got.results()[checkMissingInput] != checkFails || got.Reason != "Placed in f, but "+c.reason || got.Favoured != nil {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	// Files not known are no support for a new feature.
	if got := assessPlacement(rankedCandidates{}.evidence(pull(), placedPull{Number: 9}, nil, "", "Export", at("recorded_commit"))); got.results()[checkNewUnit] != checkSilent ||
		got.Reason != "Started Export, but the files it touches are not known" {
		t.Errorf("a new feature, paths not read: %+v", got)
	}
	// Read, and none: nothing is missing.
	empty := rankedCandidates{}.evidence(pull(), placedPull{Number: 9, PathsKnown: true}, nil, "", "Export", at("recorded_commit"))
	if got := assessPlacement(empty); len(empty.Missing) != 0 || got.Unsure {
		t.Errorf("no files: %+v", got)
	}
}

// The pull request's own issues are no evidence for the feature it is in,
// nor its files.
func TestPlacementEvidenceLeavesItselfOut(t *testing.T) {
	issue := []features.Issue{{Key: "TEAM-1", Project: "Exports"}}
	own := heldFiles("own", 9, "a")
	own.PullRequests = append(own.PullRequests, candidatePull{Number: 1})
	c := rankedCandidates{found: []*candidateFeature{own}, linear: linearContext{issues: map[int][]features.Issue{1: issue, 9: issue}}}
	e := c.evidence(assign.Item{PullRequest: &assign.PullRequest{Paths: []string{"a"}}}, placedPull{Number: 9, PathsKnown: true}, issue, "own", "", &SourceContext{})
	if got := e.Features[0]; got.Issues != 1 || got.Linear != 1 || got.Files != 0 {
		t.Fatalf("evidence %+v", got)
	}
}

// A pull request a map build placed without reading its files counts with
// those read since, and whether a pull request's files were read is known.
func TestPlacementEvidenceRecordedPaths(t *testing.T) {
	f := newFeatureFixture(t)
	f.clock.now = t0.Add(time.Hour)
	version := f.live()
	f.pull(1, "Built", t0, "h1", []string{"a"})
	f.pull(2, "Not read", t0, "h2", nil)
	f.pull(3, "Empty", t0, "h3", []string{})
	f.feature(version, "built", 1)
	f.feature(version, "unread", 2)
	f.feature(version, "empty", 3)
	f.exec(`UPDATE feature_pull SET assigned_paths_json='[]'`)
	found, err := f.store.candidateFeatures(context.Background(), version, repo, t0, "")
	if err != nil || len(found) != 3 {
		t.Fatalf("found %+v, %v", found, err)
	}
	e := rankedCandidates{found: found}.evidence(assign.Item{PullRequest: &assign.PullRequest{Paths: []string{"a"}}}, placedPull{Number: 9, PathsKnown: true}, nil, "", "", nil)
	for _, got := range e.Features {
		if (got.Unread == 1) != (got.ID == "unread") || (got.Files == 1) != (got.ID == "built") {
			t.Fatalf("evidence %+v", got)
		}
	}
	for number, want := range map[int]bool{1: true, 2: false, 3: true} {
		if pull, err := f.store.placedPull(context.Background(), version, repo, number); err != nil || pull.PathsKnown != want {
			t.Fatalf("#%d: %+v, %v", number, pull, err)
		}
	}
}

// What code decides from paths alone is never unsure, though its feature's
// code now sits elsewhere.
func TestPathOnlyChangesNeverUnsure(t *testing.T) {
	f, _, clone, _ := areaSetup(t)
	f.areas(clone)
	f.pull(4, "More", t0, "h4", nil)
	f.exec(`INSERT INTO feature_pull(version_id, repository, number, feature_id, assigned_by, assigned_at, assigned_paths_json)
VALUES (?,?,4,'reviews','assigner',0,'["app/inbox/a.go"]'), (?,?,5,'reviews','assigner',0,'["app/inbox/b.go"]')`, f.live(), repo, f.live(), repo)
	f.pull(5, "Even more", t0, "h5", nil)
	f.footprints()
	f.areas(clone)
	if c := f.changes()[0]; c.Kind != ChangeFeatureMoved || c.Actor != ActorCode || c.Unsure || strings.Contains(string(c.Detail), "checks") {
		t.Fatalf("record %+v %s", c, c.Detail)
	}
}
