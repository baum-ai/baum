package repos

import "testing"

func TestLabsSyncIsOffByDefault(t *testing.T) {
	var l LabsPreferences
	if l.SyncOn() {
		t.Fatal("sync is on by default")
	}
	on := true
	l.Sync = &on
	if !l.SyncOn() || l.TileReviewsOn() {
		t.Fatalf("labs %+v", l)
	}
}
