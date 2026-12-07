package generate

import (
	"testing"
	"time"
)

func TestSizedWallClock(t *testing.T) {
	for _, c := range []struct {
		name  string
		limit time.Duration
		lines int
		want  time.Duration
	}{
		{"small", 10 * time.Minute, 1_200, 10 * time.Minute},
		{"at the threshold", 10 * time.Minute, SizedLines, 10 * time.Minute},
		{"one step over", 10 * time.Minute, 10_000, 15 * time.Minute},
		{"two steps over", 10 * time.Minute, 15_000, 20 * time.Minute},
		// The review units pull requests that ran out of time changed
		// 17,000 to 25,000 lines.
		{"capped", 10 * time.Minute, 25_000, 30 * time.Minute},
		{"no limit", 0, 25_000, 0},
	} {
		if got := SizedWallClock(c.limit, c.lines); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
