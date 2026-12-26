package reviewv2

import (
	"bytes"
	"encoding/json"
	"slices"
)

// Shifts are where the hunks of one diff (before) stand in another (after).
// A hunk ID hashes its path and changed lines, not where they are, so the
// same hunk moves when code above it changes (a rebase) or when a review of
// several pull requests places one member's hunk at another member's lines.
// Lines are, by hunk ID, how many lines each moved hunk moved on the new
// side. Misplaced are the moved hunks whose changed lines may not have
// moved by as many lines as the hunk did: a citation of one cites the
// whole hunk instead (as baum.review/1's FitPreviousHunkAnchors does).
//
// Neither placement records where the changed lines start within the hunk
// (a stored index may drop the diff), only its first line and line count.
// A hunk's leading context is cut short only at its file's first line: the
// change is that close to it. So when the hunk keeps its line count and
// neither placement starts at line 1, both have their full leading context
// and the changed lines moved with it; otherwise it is misplaced.
type Shifts struct {
	Lines     map[string]int
	Misplaced map[string]bool
}

// ShiftsOf compares the hunks before places with those after places. A hunk
// either does not place, or places without a first line, is neither moved
// nor misplaced.
func ShiftsOf(before, after *Refs) Shifts {
	s := Shifts{Lines: map[string]int{}, Misplaced: map[string]bool{}}
	if before == nil || after == nil {
		return s
	}
	for id, was := range before.Hunks {
		now, ok := after.Hunks[id]
		if !ok || was.Start < 1 || now.Start < 1 || was == now {
			continue
		}
		if was.Count != now.Count || was.Start == 1 || now.Start == 1 {
			s.Misplaced[id] = true
			continue
		}
		s.Lines[id] = now.Start - was.Start
	}
	return s
}

// Section moves the lines a section's text and its tiles name to where
// their hunks stand now: the lines of each hunk citation in its body's
// points and its risks, and in each tile's cites and data (a citation
// object anywhere in it, the citation shape library and native tiles share,
// and a code tile's lines and focus). A misplaced hunk's citations lose
// their lines, and a code tile of it its lines and focus, so it shows the
// whole hunk. The section's text is copied before it changes; the tiles are
// changed in place.
func (s Shifts) Section(sec *Section, tiles []Tile) {
	if len(s.Lines) == 0 && len(s.Misplaced) == 0 {
		return
	}
	sec.Body, sec.Risks = slices.Clone(sec.Body), slices.Clone(sec.Risks)
	for i := range sec.Body {
		sec.Body[i].Items = slices.Clone(sec.Body[i].Items)
		for j := range sec.Body[i].Items {
			sec.Body[i].Items[j].Cites = s.anchors(sec.Body[i].Items[j].Cites)
		}
	}
	for i := range sec.Risks {
		sec.Risks[i].Cites = s.anchors(sec.Risks[i].Cites)
	}
	for i := range tiles {
		t := &tiles[i]
		t.Cites = s.anchors(t.Cites)
		if t.Type == TypeCode {
			t.Data = s.code(t.Data)
		} else {
			t.Data = s.raw(t.Data)
		}
	}
}

func (s Shifts) anchors(in []Anchor) []Anchor {
	if len(in) == 0 {
		return in
	}
	out := make([]Anchor, len(in))
	for i, a := range in {
		out[i] = s.raw(a)
	}
	return out
}

// code moves a code tile's lines and focus by its hunk's shift.
func (s Shifts) code(data json.RawMessage) json.RawMessage {
	var code CodeData
	if json.Unmarshal(data, &code) != nil {
		return data
	}
	by, ok := s.Lines[code.Hunk]
	switch {
	case s.Misplaced[code.Hunk]:
		code.Lines, code.Focus = nil, nil
	case ok:
		code.Lines, code.Focus = moved(code.Lines, by), moved(code.Focus, by)
	default:
		return data
	}
	encoded, err := json.Marshal(code)
	if err != nil {
		return data
	}
	return encoded
}

func moved(lines []int, by int) []int {
	if lines == nil {
		return nil
	}
	out := make([]int, len(lines))
	for i, l := range lines {
		out[i] = l + by
	}
	return out
}

// raw moves the lines of every hunk citation in v, a citation or data
// holding them, and drops a misplaced hunk's; v as it was when none
// changed.
func (s Shifts) raw(v json.RawMessage) json.RawMessage {
	if len(v) == 0 || !bytes.Contains(v, []byte(`"lines"`)) {
		return v
	}
	d := json.NewDecoder(bytes.NewReader(v))
	d.UseNumber()
	var value any
	if d.Decode(&value) != nil {
		return v
	}
	if !s.walk(value) {
		return v
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return v
	}
	return encoded
}

// walk moves (or, for a misplaced hunk, drops) the lines of the hunk
// citations in value and reports whether it changed any.
func (s Shifts) walk(value any) bool {
	changed := false
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			changed = s.walk(item) || changed
		}
	case map[string]any:
		if kind, _ := value["type"].(string); kind == "hunk" {
			id, _ := value["id"].(string)
			if _, has := value["lines"]; has && s.Misplaced[id] {
				delete(value, "lines")
				return true
			}
			lines, _ := value["lines"].([]any)
			by, ok := s.Lines[id]
			if !ok || len(lines) != 2 {
				return false
			}
			var first, last int64
			for i, at := range []*int64{&first, &last} {
				n, isNumber := lines[i].(json.Number)
				parsed, err := n.Int64()
				if !isNumber || err != nil {
					return false
				}
				*at = parsed
			}
			value["lines"] = []any{first + int64(by), last + int64(by)}
			return true
		}
		for _, item := range value {
			changed = s.walk(item) || changed
		}
	}
	return changed
}
