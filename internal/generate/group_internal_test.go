package generate

import (
	"slices"
	"testing"

	"github.com/baum-ai/baum/bundle"
)

// The hunks to review of a unit with done members are those an open member
// makes, a hunk it shares with a done member included; none is named when no
// member is done.
func TestOpenHunks(t *testing.T) {
	diff := []bundle.Hunk{{ID: "h_done"}, {ID: "h_shared"}, {ID: "h_open"}}
	members := map[string][]int{"h_done": {7}, "h_shared": {7, 9}, "h_open": {9}}
	if got := openHunks([]GroupMember{{Number: 7, Done: "merged"}, {Number: 9}}, members, diff); !slices.Equal(got, []string{"h_shared", "h_open"}) {
		t.Fatalf("%v", got)
	}
	if got := openHunks([]GroupMember{{Number: 7}, {Number: 9}}, members, diff); got != nil {
		t.Fatalf("%v", got)
	}
}
