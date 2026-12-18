package areas

import (
	"maps"
	"reflect"
	"slices"
	"testing"
)

// Reviews holds Inbox and Panel; Inbox holds Triage. Settings is top-level.
var tree = Nesting{"reviews": "", "inbox": "reviews", "triage": "inbox", "panel": "reviews", "settings": ""}

// A node's value is its own and those of the nodes below it; no node
// stays as it is.
func TestTreeRoll(t *testing.T) {
	got := tree.Roll(map[string]float64{"triage": 0.25, "inbox": 0.25, "panel": 0.125, "settings": 0.125, "": 0.25})
	want := map[string]float64{"reviews": 0.625, "inbox": 0.5, "triage": 0.25, "panel": 0.125, "settings": 0.125, "": 0.25}
	if !maps.Equal(got, want) {
		t.Fatalf("Roll = %v, want %v", got, want)
	}
	if !tree.Within("triage", "reviews") || !tree.Within("inbox", "inbox") || tree.Within("reviews", "inbox") || tree.Within("panel", "inbox") {
		t.Fatal("Within")
	}
}

// Secondary areas are the deepest nodes holding more than 20%; the home
// and its ancestors never are, nor a node whose descendant also holds
// enough.
func TestTreeSecondary(t *testing.T) {
	m := tree.Nest(Membership{Primary: "triage", Shares: map[string]float64{"triage": 0.375, "inbox": 0.0625, "panel": 0.3125, "settings": 0.25}})
	if m.Primary != "triage" || m.Shares["reviews"] != 0.75 || m.Shares["inbox"] != 0.4375 {
		t.Fatalf("nested %+v", m)
	}
	// reviews and inbox hold more but are triage's ancestors.
	if got := tree.Secondary(m); !slices.Equal(got, []string{"panel", "settings"}) {
		t.Fatalf("Secondary = %v", got)
	}
	// Panel and inbox hold 12.5% each, together 25% under reviews, which is
	// then the deepest node holding enough.
	m = tree.Nest(Membership{Primary: "settings", Shares: map[string]float64{"settings": 0.375, "panel": 0.125, "inbox": 0.125, "": 0.375}})
	if got := tree.Secondary(m); !slices.Equal(got, []string{"reviews"}) {
		t.Fatalf("rolled Secondary = %v", got)
	}
	// Triage holds enough, so inbox and reviews above it are left out.
	m = tree.Nest(Membership{Primary: "settings", Shares: map[string]float64{"settings": 0.4375, "triage": 0.25, "inbox": 0.0625, "": 0.25}})
	if got := tree.Secondary(m); !slices.Equal(got, []string{"triage"}) {
		t.Fatalf("deepest Secondary = %v", got)
	}
}

// Without nesting, Nest leaves Members' memberships as they are, and
// Secondary is the flat one.
func TestNestFlatIsMembers(t *testing.T) {
	owners := map[string]string{"a": "A", "b": "B", "c": "C"}
	footprints := map[string][]Weighed{
		"one": {{"a/1.go", 2}, {"b/1.go", 2}, {"c/1.go", 0.5}, {"x/1.go", 5}},
		"two": {{"c/1.go", 1}, {"b/2.go", 0.3}},
	}
	members := Members(owners, footprints, nil, nil)
	for _, flat := range []Nesting{nil, {"A": "", "B": "", "C": ""}} {
		for feature, m := range members {
			if nested := flat.Nest(m); !reflect.DeepEqual(nested, m) || !slices.Equal(flat.Secondary(nested), m.Secondary()) {
				t.Fatalf("%s: Nest = %+v, want %+v", feature, nested, m)
			}
		}
	}
}

// A loop in the parents ends the walk up.
func TestTreeAncestorsLoop(t *testing.T) {
	loop := Nesting{"a": "b", "b": "c", "c": "a"}
	if got := loop.Ancestors("a"); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("Ancestors = %v", got)
	}
	if got := tree.Ancestors("triage"); !slices.Equal(got, []string{"inbox", "reviews"}) {
		t.Fatalf("Ancestors = %v", got)
	}
	if got := loop.Roll(map[string]float64{"a": 1}); !maps.Equal(got, map[string]float64{"a": 1, "b": 1, "c": 1}) {
		t.Fatalf("Roll over a loop = %v", got)
	}
}
