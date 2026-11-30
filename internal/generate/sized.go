package generate

import "time"

// SizedLines is how many changed lines a single pull request's review fits
// in its time limit; each SizedLinesStep lines over it add half the limit
// again, up to SizedMaxFactor times the limit (SizedWallClock).
const (
	SizedLines     = 5_000
	SizedLinesStep = 5_000
	SizedMaxFactor = 3
)

// SizedWallClock is the time limit of a single pull request's review that
// changes lines lines, from the configured limit: the limit up to
// SizedLines, then half the limit more for each SizedLinesStep lines over
// it, at most SizedMaxFactor times the limit. The map of a large pull
// request alone took longer than a ten-minute review's share; a group
// review's limit grows the same way with its members.
func SizedWallClock(limit time.Duration, lines int) time.Duration {
	if limit <= 0 || lines <= SizedLines {
		return limit
	}
	extra := time.Duration(float64(limit) / 2 * float64(lines-SizedLines) / SizedLinesStep)
	return min(limit+extra, SizedMaxFactor*limit)
}
