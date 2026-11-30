package transcriptcheck

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Write prints results for a person: per source, the sessions read, the
// harness versions that wrote them, every problem with the sessions and
// versions it was found in, and the fields the reader skips. It prints no
// transcript content and no paths.
func Write(w io.Writer, results []Result) error {
	var b strings.Builder
	for i, r := range results {
		if i > 0 {
			fmt.Fprintln(&b)
		}
		status := "ok"
		if r.Failed() {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "%s: %s: %d sessions, versions %s\n", r.Source, status, r.Sessions, versions(r.Versions))
		if r.Sessions == 0 {
			fmt.Fprintln(&b, "  no sessions found")
		}
		for _, p := range r.Problems {
			fmt.Fprintf(&b, "  problem in %d %s (%s): %s\n", p.Sessions, plural(p.Sessions, "session"), strings.Join(p.Versions, ", "), p.Text)
		}
		if len(r.UnreadFields) > 0 {
			fields := slices.SortedFunc(maps.Keys(r.UnreadFields), func(a, b string) int {
				return cmp.Or(cmp.Compare(r.UnreadFields[b], r.UnreadFields[a]), strings.Compare(a, b))
			})
			var parts []string
			for _, f := range fields[:min(len(fields), maxFields)] {
				parts = append(parts, fmt.Sprintf("%s (%d)", f, r.UnreadFields[f]))
			}
			if len(fields) > maxFields {
				parts = append(parts, fmt.Sprintf("and %d more (-json lists them)", len(fields)-maxFields))
			}
			fmt.Fprintf(&b, "  top-level fields the reader skips (records): %s\n", strings.Join(parts, ", "))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// maxFields is how many skipped fields Write names, the most common first.
const maxFields = 25

// Failed reports whether any result failed.
func Failed(results []Result) bool {
	return slices.ContainsFunc(results, Result.Failed)
}

func versions(seen map[string]int) string {
	if len(seen) == 0 {
		return "none"
	}
	keys := slices.Sorted(maps.Keys(seen))
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s (%d)", k, seen[k])
	}
	return strings.Join(parts, ", ")
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
