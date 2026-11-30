package store

import (
	"context"
	"slices"
	"testing"
)

const pointsJSON = `"title":"t","verdict":{"decision":"approve","text":"Merge.","points":[{"text":"Fix the header."},{"text":"Add the secret.","when":"after"},{"text":"Run it once.","when":"after"}]}`

func afterSteps(t *testing.T, s *Store) []string {
	t.Helper()
	got, err := s.Snapshot(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("snapshot: %v %+v", err, got)
	}
	return got[0].AfterSteps
}

// The projection carries the latest version's after-merge steps, and a row
// an older binary projected without them falls back to the document.
func TestSummariesProjectAfterSteps(t *testing.T) {
	s := opened(t)
	k := Key{"a/b", 1}
	putDoc(t, s, k, Version{}, docFor(k, 1, `,"pr_state":"open"`, pointsJSON))
	want := []string{"Add the secret.", "Run it once."}
	if got := afterSteps(t, s); !slices.Equal(got, want) {
		t.Fatalf("after steps: %q", got)
	}
	db, err := s.database(true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE summaries SET after_steps=NULL`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := afterSteps(t, s); !slices.Equal(got, want) {
		t.Fatalf("an older row did not fall back: %q", got)
	}
}

// A document without such points has none, and a summaries table from
// before the column gets it when the store is opened for writing.
func TestSummariesGainTheAfterStepsColumn(t *testing.T) {
	s := opened(t)
	k := Key{"a/b", 1}
	putDoc(t, s, k, Version{}, docFor(k, 1, `,"pr_state":"open"`, `"title":"t"`))
	if got := afterSteps(t, s); got != nil {
		t.Fatalf("after steps: %q", got)
	}
	db, err := s.database(true)
	if err != nil {
		t.Fatal(err)
	}
	err = dropTriggers(db)
	for _, stmt := range []string{
		`DROP TABLE summaries`,
		`CREATE TABLE summaries (repository TEXT NOT NULL, pr INTEGER NOT NULL, version INTEGER NOT NULL, document_length INTEGER NOT NULL, title, pr_state, risk_score, review_minutes INTEGER, PRIMARY KEY(repository,pr)) WITHOUT ROWID`,
		`UPDATE versions SET document='` + string(docFor(k, 1, `,"pr_state":"open"`, pointsJSON)) + `'`,
	} {
		if err == nil {
			_, err = db.Exec(stmt)
		}
	}
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Read before migrating: the old table is read as it is.
	if got := afterSteps(t, s); len(got) != 2 {
		t.Fatalf("old table: %q", got)
	}
	if _, err = Open("", s.Root(), true); err != nil {
		t.Fatal(err)
	}
	db, err = s.database(false)
	if err != nil {
		t.Fatal(err)
	}
	has, err := hasColumn(context.Background(), db, "summaries", afterColumn)
	_ = db.Close()
	if err != nil || !has {
		t.Fatalf("column: %v %v", has, err)
	}
	if got := afterSteps(t, s); len(got) != 2 {
		t.Fatalf("migrated: %q", got)
	}
}
