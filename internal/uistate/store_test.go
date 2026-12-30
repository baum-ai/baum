package uistate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/appdb/appdbtest"
)

const draft = `{"comments":[],"note":"Keep this draft"}`
const inbox = `{"day":"2026-10-30","seen":{},"snoozed":{"acme/demo#7":1793450000000},"held":{"acme/demo#9":"abc"}}`

func store(t *testing.T) *Store {
	t.Helper()
	return &Store{Path: filepath.Join(appdbtest.TempDir(t), "app.sqlite")}
}
func save(t *testing.T, s *Store, kind, key string, revision int, id, value string) Record {
	t.Helper()
	if !strings.Contains(id, ":") {
		id += ":1"
	}
	record, err := s.Replace(kind, key, revision, id, json.RawMessage(value))
	if err != nil {
		t.Fatal(err)
	}
	return record
}
func TestPersistenceAndRevisionAcrossInstances(t *testing.T) {
	s := store(t)
	key := "acme/demo#7"
	if record, err := s.Read("review", key); err != nil || record.Revision != 0 || string(record.Value) != "null" {
		t.Fatalf("missing: %+v %v", record, err)
	}
	save(t, s, "review", key, 0, "mutation-00000001", draft)
	save(t, s, "inbox", "", 0, "mutation-00000002", inbox)
	save(t, s, "tour", "", 0, "mutation-00000004", `{"seen":true}`)
	if _, err := s.Replace("tour", "", 1, "mutation-00000004:2", json.RawMessage(`{}`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tour without seen: %v", err)
	}
	reopened := &Store{Path: s.Path}
	for _, test := range []struct{ kind, key, value string }{{"review", key, draft}, {"inbox", "", inbox}, {"tour", "", `{"seen":true}`}} {
		got, err := reopened.Read(test.kind, test.key)
		if err != nil || got.Revision != 1 || string(got.Value) != test.value {
			t.Fatalf("reopen: %+v %v", got, err)
		}
	}
	_, err := reopened.Replace("review", key, 0, "mutation-00000003:1", json.RawMessage(draft))
	var stale *StaleError
	if !errors.As(err, &stale) || stale.Current.Revision != 1 {
		t.Fatalf("stale: %v", err)
	}
}
func TestFiltersArePerPageQueriesAndSavedTabs(t *testing.T) {
	s := store(t)
	tab := `{"id":"0123456789abcdef0123456789abcdef","name":"Failing","view":"open","query":"checks:failing"}`
	value := `{"pages":{"inbox":"repo:acme/app -is:draft","pulls":"(review:approved OR risk:4)","inbox:0123456789abcdef0123456789abcdef":"org:acme"},"tabs":[` + tab + `]}`
	save(t, s, "filters", "", 0, "mutation-00000001", value)
	if got, err := (&Store{Path: s.Path}).Read("filters", ""); err != nil || string(got.Value) != value {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	sorted := `{"pages":{},"sorts":{"pulls":"opened,-risk","inbox:0123456789abcdef0123456789abcdef":"-updated","tab:0123456789abcdef0123456789abcdef":"risk"},"tabs":[{"id":"0123456789abcdef0123456789abcdef","name":"Failing","view":"open","query":"checks:failing","sort":"-opened"}]}`
	save(t, s, "filters", "", 1, "mutation-00000004", sorted)
	if got, err := (&Store{Path: s.Path}).Read("filters", ""); err != nil || string(got.Value) != sorted {
		t.Fatalf("sorted reopen: %+v %v", got, err)
	}
	column := `{"pages":{},"tabs":[` + tab + `],"features":{"views":["in_progress","older"],"people":[],"hide_self":true}}`
	save(t, s, "filters", "", 2, "mutation-00000006", column)
	if got, err := (&Store{Path: s.Path}).Read("filters", ""); err != nil || string(got.Value) != column {
		t.Fatalf("column reopen: %+v %v", got, err)
	}
	for name, bad := range map[string]string{
		"column shape": `{"pages":{},"features":{"views":"older"}}`,
		"hidden shape": `{"pages":{},"features":{"hide_self":"me@example.com"}}`,
		"blank view":   `{"pages":{},"features":{"views":[""]}}`,
		"long person":  `{"pages":{},"features":{"people":["` + strings.Repeat("a", 501) + `"]}}`,
		"many people":  `{"pages":{},"features":{"people":["a"` + strings.Repeat(`,"a"`, 200) + `]}}`,
	} {
		if _, err := s.Replace("filters", "", 3, "mutation-00000007:1", json.RawMessage(bad)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]string{
		"long sort":     `{"pages":{},"sorts":{"pulls":"` + strings.Repeat("a", 201) + `"}}`,
		"sort page":     `{"pages":{},"sorts":{"timeline":"risk"}}`,
		"null sort":     `{"pages":{},"sorts":{"pulls":null}}`,
		"long tab sort": `{"pages":{},"tabs":[` + strings.Replace(tab, `"query"`, `"sort":"`+strings.Repeat("a", 201)+`","query"`, 1) + `]}`,
	} {
		if _, err := s.Replace("filters", "", 2, "mutation-00000005:1", json.RawMessage(bad)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]string{
		"no pages":   `{}`,
		"page key":   `{"pages":{"timeline":"org:acme"}}`,
		"null page":  `{"pages":{"inbox":null}}`,
		"long query": `{"pages":{"inbox":"` + strings.Repeat("a", 501) + `"}}`,
		"two lines":  `{"pages":{"inbox":"org:acme\nrisk:4"}}`,
		"tab id":     `{"pages":{},"tabs":[` + strings.Replace(tab, "0123", "XYZ0", 1) + `]}`,
		"tab twice":  `{"pages":{},"tabs":[` + tab + `,` + tab + `]}`,
		"tab name":   `{"pages":{},"tabs":[` + strings.Replace(tab, "Failing", " ", 1) + `]}`,
		"tab view":   `{"pages":{},"tabs":[` + strings.Replace(tab, `"open"`, `"timeline"`, 1) + `]}`,
	} {
		if _, err := s.Replace("filters", "", 1, "mutation-00000002:1", json.RawMessage(bad)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A stored document in another shape reads as none, and a save at its
	// revision replaces it.
	if err := appdb.Write(s.Path, "ui", "filters", []byte(`{"revision":1,"value":{"pages":{"inbox":{"owners":[]}}}}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Read("filters", ""); err != nil || string(got.Value) != "null" || got.Revision != 1 {
		t.Fatalf("older shape: %+v %v", got, err)
	}
	save(t, s, "filters", "", 1, "mutation-00000003", `{"pages":{}}`)
}
func TestCommittedMutationRetryDoesNotOverwriteLaterChanges(t *testing.T) {
	s := store(t)
	key := "acme/demo#7"
	save(t, s, "review", key, 0, "mutation-00000001", draft)
	later := `{"comments":[],"note":"Another window"}`
	save(t, s, "review", key, 1, "mutation-00000002", later)
	// First response was lost; retry its original revision and id after another edit.
	got := save(t, s, "review", key, 0, "mutation-00000001", draft)
	if got.Revision != 2 || string(got.Value) != later {
		t.Fatalf("retry changed data: %+v", got)
	}
}
func TestConcurrentCASAndIndependentReviews(t *testing.T) {
	s := store(t)
	key := "acme/demo#7"
	var wg sync.WaitGroup
	outcomes := make(chan error, 2)
	for i := range 2 {
		wg.Go(func() {
			_, err := (&Store{Path: s.Path}).Replace("review", key, 0, fmt.Sprintf("mutation-%08d:1", i), json.RawMessage(draft))
			outcomes <- err
		})
	}
	wg.Wait()
	close(outcomes)
	successes, stales := 0, 0
	for err := range outcomes {
		var stale *StaleError
		switch {
		case err == nil:
			successes++
		case errors.As(err, &stale):
			stales++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || stales != 1 {
		t.Fatalf("successes %d stale %d", successes, stales)
	}
	outcomes = make(chan error, 2)
	for i := range 2 {
		wg.Go(func() {
			_, err := (&Store{Path: s.Path}).Replace("review", fmt.Sprintf("acme/demo#%d", i+8), 0, fmt.Sprintf("mutation-other-%08d:1", i), json.RawMessage(draft))
			outcomes <- err
		})
	}
	wg.Wait()
	close(outcomes)
	for err := range outcomes {
		if err != nil {
			t.Fatal(err)
		}
	}
}
func TestRetentionKeepsTheMostRecentlySavedPullRequests(t *testing.T) {
	s := store(t)
	now := time.Unix(1000, 0)
	s.Now = func() time.Time { return now }
	for i := range KeepReviews + 2 {
		now = now.Add(time.Second)
		save(t, s, "review", fmt.Sprintf("acme/demo#%d", i+1), 0, fmt.Sprintf("mutation-%08d", i), draft)
		if i == KeepReviews-1 {
			now = now.Add(time.Second)
			save(t, s, "review", "acme/demo#1", 1, "mutation-refresh", draft)
		}
	}
	if got, err := s.Read("review", "acme/demo#1"); err != nil || got.Revision != 2 {
		t.Fatalf("recently edited: %+v %v", got, err)
	}
	for _, key := range []string{"acme/demo#2", "acme/demo#3"} {
		if got, err := s.Read("review", key); err != nil || got.Revision != 0 {
			t.Fatalf("old pull request: %+v %v", got, err)
		}
	}
}
func TestCorruptionAndInvalidWritesLeaveStoredBytesUntouched(t *testing.T) {
	for _, raw := range []string{"null", "[]", "7", "broken"} {
		t.Run(raw, func(t *testing.T) {
			s := store(t)
			if err := appdb.Write(s.Path, "ui", "review", []byte(raw)); err != nil {
				t.Fatal(err)
			}
			_, err := s.Read("review", "acme/demo#7")
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("read: %v", err)
			}
			_, err = s.Replace("review", "acme/demo#7", 0, "mutation-00000001:1", json.RawMessage(draft))
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("write: %v", err)
			}
			got, err := appdb.Read(s.Path, "ui", "review")
			if err != nil || !bytes.Equal(got, []byte(raw)) {
				t.Fatalf("corruption overwritten: %q %v", got, err)
			}
		})
	}
	s := store(t)
	save(t, s, "inbox", "", 0, "mutation-00000001", inbox)
	if _, err := s.Replace("inbox", "", 1, "mutation-00000002:1", json.RawMessage(`null`)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if got, err := s.Read("inbox", ""); err != nil || string(got.Value) != inbox {
		t.Fatalf("invalid write: %+v %v", got, err)
	}
}

func TestRetentionUsesSaveOrderWhenClockRepeatsOrMovesBackwards(t *testing.T) {
	s := store(t)
	now := time.Unix(2000, 0)
	s.Now = func() time.Time { return now }
	for i := range KeepReviews {
		save(t, s, "review", fmt.Sprintf("acme/demo#%d", i+1), 0, fmt.Sprintf("mutation-%08d", i), draft)
	}
	now = time.Unix(1000, 0)
	save(t, s, "review", "acme/demo#1", 1, "mutation-old-edit", draft)
	save(t, s, "review", fmt.Sprintf("acme/demo#%d", KeepReviews+1), 0, "mutation-new-key1", draft)
	for _, key := range []string{"acme/demo#1", fmt.Sprintf("acme/demo#%d", KeepReviews+1)} {
		if got, err := s.Read("review", key); err != nil || got.Revision == 0 {
			t.Fatalf("newly saved draft pruned: %s %+v %v", key, got, err)
		}
	}
	if got, err := s.Read("review", "acme/demo#2"); err != nil || got.Revision != 0 {
		t.Fatalf("oldest saved draft retained: %+v %v", got, err)
	}
}

func TestRetryAcknowledgementSurvivesMoreThan128InterveningWrites(t *testing.T) {
	s := store(t)
	key := "acme/demo#7"
	save(t, s, "review", key, 0, "first-client-uuid:1", draft)
	last := draft
	for sequence := 1; sequence <= 160; sequence++ {
		last = fmt.Sprintf(`{"comments":[],"note":"Keystroke %d"}`, sequence)
		save(t, s, "review", key, sequence, fmt.Sprintf("second-client-uuid:%d", sequence), last)
	}
	reopened := &Store{Path: s.Path}
	got := save(t, reopened, "review", key, 0, "first-client-uuid:1", draft)
	if got.Revision != 161 || string(got.Value) != last {
		t.Fatalf("old committed mutation replayed: %+v", got)
	}
	if len(got.Clients) != 2 || got.Clients["second-client-uuid"] != 160 {
		t.Fatalf("unexpected client high-water marks: %+v", got.Clients)
	}
}

func TestInboxArchivesAreOptionalAndKept(t *testing.T) {
	s := store(t)
	// A record from before archiving has none; one with archives keeps them.
	save(t, s, "inbox", "", 0, "first-client-uuid:1", inbox)
	archived := `{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"archived":{"acme/demo#7":1793450000000}}`
	save(t, s, "inbox", "", 1, "first-client-uuid:2", archived)
	got, err := s.Read("inbox", "")
	if err != nil || string(got.Value) != archived {
		t.Fatalf("archives not kept: %s %v", got.Value, err)
	}
}

func TestInboxStepsAndSetupItemsAreKept(t *testing.T) {
	s := store(t)
	save(t, s, "inbox", "", 0, "first-client-uuid:1", inbox)
	value := `{"day":"2026-10-30","seen":{"acme/demo#7":{"kind":"setup","title":"Add secrets","repository":"acme/demo","number":7}},"snoozed":{},"held":{},"steps":{"acme/demo#7":["Add the secrets"],"acme/demo#8":[]}}`
	save(t, s, "inbox", "", 1, "first-client-uuid:2", value)
	got, err := s.Read("inbox", "")
	if err != nil || string(got.Value) != value {
		t.Fatalf("steps not kept: %s %v", got.Value, err)
	}
}

func TestRequiredFieldsAndNullValuesAreRefusedWithoutOverwriting(t *testing.T) {
	invalid := map[string][]string{
		"review": {
			`{"comments":[],"note":null}`,
			`{"comments":[]}`,
			`{"comments":null,"note":""}`,
			`{"comments":[null],"note":""}`,
		},
		"inbox": {
			`{"day":null,"seen":{},"snoozed":{},"held":{}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{"pr":null},"held":{}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{"pr":null}}`,
			`{"day":"2026-10-30","seen":{"pr":null},"snoozed":{},"held":{}}`,
			`{"day":"2026-10-30","seen":{"pr":{"kind":"review","title":null,"repository":"acme/demo","number":7}},"snoozed":{},"held":{}}`,
			`{"day":"2026-10-30","seen":{"pr":{"kind":"review","repository":"acme/demo","number":7}},"snoozed":{},"held":{}}`,
			`{"seen":{},"snoozed":{},"held":{}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"archived":{"pr":null}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"archived":{"pr":-1}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"archived":[]}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"steps":{"pr":[null]}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"steps":{"pr":[""]}}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"steps":[]}`,
			`{"day":"2026-10-30","seen":{},"snoozed":{},"held":{},"steps":{"pr":["1","2","3","4","5","6","7","8","9","10","11","12","13","14","15","16","17","18","19","20","21"]}}`,
		},
	}
	for kind, values := range invalid {
		for _, value := range values {
			t.Run(kind+value, func(t *testing.T) {
				s := store(t)
				key := ""
				good := inbox
				if kind == "review" {
					key = "acme/demo#7"
					good = draft
				}
				save(t, s, kind, key, 0, "first-client-uuid:1", good)
				before, err := appdb.Read(s.Path, "ui", kind)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.Replace(kind, key, 1, "second-client-uuid:1", json.RawMessage(value)); !errors.Is(err, ErrInvalid) {
					t.Fatalf("invalid value accepted: %s %v", value, err)
				}
				after, err := appdb.Read(s.Path, "ui", kind)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("invalid write changed stored bytes: %v", err)
				}
				var corrupted []byte
				if kind == "review" {
					corrupted = []byte(fmt.Sprintf(`{"%s":{"revision":1,"clients":{"first-client-uuid":1},"at":1,"value":%s}}`, key, value))
				} else {
					corrupted = []byte(fmt.Sprintf(`{"revision":1,"clients":{"first-client-uuid":1},"value":%s}`, value))
				}
				if err = appdb.Write(s.Path, "ui", kind, corrupted); err != nil {
					t.Fatal(err)
				}
				if kind == "review" {
					// A keyed record that is not valid reads as never saved.
					if got, err := s.Read(kind, key); err != nil || got.Revision != 0 {
						t.Fatalf("corrupt draft read: %+v %v", got, err)
					}
					return
				}
				if _, err = s.Read(kind, key); !errors.Is(err, ErrUnreadable) {
					t.Fatalf("corrupt value read: %v", err)
				}
				if _, err = s.Replace(kind, key, 1, "second-client-uuid:1", json.RawMessage(good)); !errors.Is(err, ErrUnreadable) {
					t.Fatalf("corrupt value replaced: %v", err)
				}
				after, err = appdb.Read(s.Path, "ui", kind)
				if err != nil || !bytes.Equal(corrupted, after) {
					t.Fatalf("corrupt bytes changed: %v", err)
				}
			})
		}
	}
}

func TestCorruptDraftDropsOnlyItself(t *testing.T) {
	s := store(t)
	save(t, s, "review", "acme/demo#1", 0, "first-client-uuid:1", draft)
	save(t, s, "review", "acme/demo#2", 0, "first-client-uuid:2", draft)
	raw, err := appdb.Read(s.Path, "ui", "review")
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]json.RawMessage
	if err = json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	records["acme/demo#3"] = json.RawMessage(`{"revision":1,"clients":{"first-client-uuid":1},"at":0,"value":{"comments":[],"note":null}}`)
	records["acme/demo#4"] = json.RawMessage(`null`)
	records["acme/demo#5"] = json.RawMessage(`{"revision":"one"}`)
	if raw, err = json.Marshal(records); err != nil {
		t.Fatal(err)
	}
	if err = appdb.Write(s.Path, "ui", "review", raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"acme/demo#1", "acme/demo#2"} {
		if got, err := s.Read("review", key); err != nil || got.Revision != 1 {
			t.Fatalf("good draft %s: %+v %v", key, got, err)
		}
	}
	for _, key := range []string{"acme/demo#3", "acme/demo#4", "acme/demo#5", "acme/demo#9"} {
		if got, err := s.Read("review", key); err != nil || got.Revision != 0 || string(got.Value) != "null" {
			t.Fatalf("bad draft %s: %+v %v", key, got, err)
		}
	}
	// Saving beside a bad record works, and the bad record is dropped.
	save(t, s, "review", "acme/demo#9", 0, "second-client-uuid:1", draft)
	save(t, s, "review", "acme/demo#3", 0, "second-client-uuid:2", draft)
	for _, key := range []string{"acme/demo#1", "acme/demo#2", "acme/demo#3", "acme/demo#9"} {
		if got, err := s.Read("review", key); err != nil || got.Revision == 0 {
			t.Fatalf("draft %s after save: %+v %v", key, got, err)
		}
	}
	after, err := appdb.Read(s.Path, "ui", "review")
	if err != nil || bytes.Contains(after, []byte("acme/demo#4")) || bytes.Contains(after, []byte("acme/demo#5")) {
		t.Fatalf("bad records kept: %s %v", after, err)
	}
}

func TestReviewRecordsArePerPullRequestAndValidated(t *testing.T) {
	s := store(t)
	const review = `{"comments":[{"id":"c1","target":{"kind":"section","id":"sec_retry","title":"Retry"},"body":"Why?","place":{"path":"worker/retry.go","line":42,"side":"RIGHT","start_line":31},"head":"d6d7a116b9babb73a1e9be4db63b94f35952ba6b","created":1}],"note":""}`
	save(t, s, "review", "acme/demo#7", 0, "mutation-00000001", review)
	if got, err := s.Read("review", "acme/demo#8"); err != nil || got.Revision != 0 {
		t.Fatalf("another pull request: %+v %v", got, err)
	}
	// A comment on a tile names the tile's id, as one on a section does.
	const tiled = `{"comments":[{"id":"c2","target":{"kind":"tile","id":"risks","title":"Risks"},"body":"Check this list.","place":null,"head":"","created":2}],"note":""}`
	save(t, s, "review", "acme/demo#9", 0, "mutation-00000001", tiled)
	if got, err := s.Read("review", "acme/demo#9"); err != nil || string(got.Value) != tiled {
		t.Fatalf("tile comment: %+v %v", got, err)
	}
	const sent = `{"comments":[],"note":"","sent":[{"url":"https://github.com/acme/demo/pull/7#pullrequestreview-1","event":"APPROVE","at":5,"note":"LGTM","comments":[{"title":"Retry","where":"retry.go:42","body":"Why?"}]}]}`
	save(t, s, "review", "acme/demo#7", 1, "mutation-00000001:2", sent)
	if got, err := (&Store{Path: s.Path}).Read("review", "acme/demo#7"); err != nil || got.Revision != 2 || string(got.Value) != sent {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	// An approval given through a review unit and kept in baum only has no URL.
	const viaUnit = `{"comments":[],"note":"","sent":[{"url":"","event":"APPROVE","at":6,"head":"abc1234","note":"","comments":[],"unit":{"id":"u1","title":"Ship notes"}}]}`
	save(t, s, "review", "acme/demo#7", 2, "mutation-00000001:3", viaUnit)
	if _, err := s.Read("review", "acme/demo#7@v1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a version key: %v", err)
	}
	for _, value := range []string{
		`{"comments":[]}`,
		`{"comments":[{"id":"c1","target":{"kind":"tile","id":"","title":"Risks"},"body":"b","place":null,"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"tile","id":"` + strings.Repeat("t", 4097) + `","title":"Risks"},"body":"b","place":null,"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"section","id":"s","title":"t"},"body":"  ","place":null,"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"section","id":"","title":"t"},"body":"b","place":null,"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"general","id":"","title":"t"},"body":"b","place":{"path":"a","line":3,"side":"UP"},"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"general","id":"","title":"t"},"body":"b","place":{"path":"a","line":3,"side":"RIGHT","start_line":3},"head":"","created":1}],"note":""}`,
		`{"comments":[{"id":"c1","target":{"kind":"general","id":"","title":"t"},"body":"b","place":null,"head":"","created":1},{"id":"c1","target":{"kind":"general","id":"","title":"t"},"body":"b","place":null,"head":"","created":1}],"note":""}`,
		`{"comments":[],"note":"","sent":[{"url":"http://example.com","event":"APPROVE","at":1,"note":"","comments":[]}]}`,
		`{"comments":[],"note":"","sent":[{"url":"https://github.com/a","event":"MERGE","at":1,"note":"","comments":[]}]}`,
		`{"comments":[],"note":"","sent":[{"url":"","event":"APPROVE","at":1,"note":"","comments":[]}]}`,
		`{"comments":[],"note":"","sent":[{"url":"","event":"APPROVE","at":1,"note":"","comments":[],"unit":{"id":"","title":"t"}}]}`,
	} {
		if _, err := s.Replace("review", "acme/demo#7", 3, "mutation-00000002:1", json.RawMessage(value)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", value, err)
		}
	}
}
func TestActivityRecordsUnreadCountsPerPullRequest(t *testing.T) {
	s := store(t)
	value := `{"prs":{"acme/app#7":{"at":1,"last":{"head":"abc1234","versions":2,"unresolved":1,"review":"approved","updated":"2026-11-25T10:00:00Z","answers":{"c1":"2026-11-25T10:01:00Z"}},"unread":{"pushes":2,"answers":1}}}}`
	save(t, s, "activity", "", 0, "mutation-00000001", value)
	if got, err := s.Read("activity", ""); err != nil || string(got.Value) != value {
		t.Fatalf("read: %+v %v", got, err)
	}
	for name, bad := range map[string]string{
		"no prs":         `{}`,
		"no last":        `{"prs":{"acme/app#7":{"at":1,"unread":{}}}}`,
		"negative count": `{"prs":{"acme/app#7":{"at":1,"last":{"head":"","versions":0,"unresolved":0,"review":"","updated":""},"unread":{"pushes":-1}}}}`,
		"keyed":          value,
	} {
		key := ""
		if name == "keyed" {
			key = "acme/app#7"
		}
		if _, err := s.Replace("activity", key, 1, "mutation-00000002:1", json.RawMessage(bad)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Records leaves out an invalid record and still returns the valid ones.
func TestRecordsSkipInvalidRecords(t *testing.T) {
	s := store(t)
	save(t, s, "review", "acme/demo#1", 0, "first-client-uuid:1", draft)
	raw, err := appdb.Read(s.Path, "ui", "review")
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]json.RawMessage
	if err = json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	records["acme/demo#2"] = json.RawMessage(`{"revision":"one"}`)
	if raw, err = json.Marshal(records); err != nil {
		t.Fatal(err)
	}
	if err = appdb.Write(s.Path, "ui", "review", raw); err != nil {
		t.Fatal(err)
	}
	got, err := s.Records("review")
	if err != nil || len(got) != 1 || got["acme/demo#1"].Revision != 1 {
		t.Fatalf("records: %+v %v", got, err)
	}
}
