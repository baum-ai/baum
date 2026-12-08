package store

import (
	"context"
	"testing"
)

func snapshotAuthor(t *testing.T, s *Store) string {
	t.Helper()
	got, err := s.Snapshot(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("snapshot: %v %+v", err, got)
	}
	return got[0].Author
}

func putBy(t *testing.T, s *Store, k Key, previous Version, author string) Version {
	t.Helper()
	next := version(k, previous.Metadata.Version+1)
	next.Document = docFor(k, next.Metadata.Version, `,"pr_state":"open"`, `"title":"t"`)
	next.Author = author
	if err := s.Put(context.Background(), k, previous, next); err != nil {
		t.Fatal(err)
	}
	return next
}

// The author a version was put with comes back with the pull request's
// summary, from the newest version that recorded one.
func TestSnapshotReadsTheStoredAuthor(t *testing.T) {
	s := opened(t)
	k := Key{"a/b", 1}
	first := putBy(t, s, k, Version{}, "")
	if got := snapshotAuthor(t, s); got != "" {
		t.Fatalf("no author: %q", got)
	}
	second := putBy(t, s, k, first, "octocat")
	if got := snapshotAuthor(t, s); got != "octocat" {
		t.Fatalf("author: %q", got)
	}
	// A later version written without it keeps the one recorded.
	putBy(t, s, k, second, "")
	if got := snapshotAuthor(t, s); got != "octocat" {
		t.Fatalf("kept author: %q", got)
	}
}

// A store from before the column reads without authors and stores
// versions without them until the column can be added; Put adds it.
func TestStoresWithoutTheAuthorColumn(t *testing.T) {
	s := opened(t)
	k := Key{"a/b", 1}
	first := putBy(t, s, k, Version{}, "")
	db, err := s.database(true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`ALTER TABLE versions DROP COLUMN ` + authorColumn)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshotAuthor(t, s); got != "" {
		t.Fatalf("old store: %q", got)
	}
	putBy(t, s, k, first, "octocat")
	if got := snapshotAuthor(t, s); got != "octocat" {
		t.Fatalf("after Put added the column: %q", got)
	}
}
