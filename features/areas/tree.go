package areas

import "slices"

// Nesting is the area map's nesting: each active area's parent, "" for a
// top-level one. An area and a capability are the same kind of node at
// different depths. Files still belong to the node holding the longest
// path (Owner), and a feature's home is its primary area (Member); the
// tree only rolls shares and counts up to the ancestors.
type Nesting map[string]string

// Ancestors are the node's ancestors, nearest first. A loop in the
// parents ends the walk.
func (n Nesting) Ancestors(id string) []string {
	var out []string
	seen := map[string]bool{id: true}
	for p := n[id]; p != "" && !seen[p]; p = n[p] {
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// Within is whether the node is anc or below it.
func (n Nesting) Within(id, anc string) bool {
	return id == anc || slices.Contains(n.Ancestors(id), anc)
}

// Roll is each node's value with those of the nodes below it added; ""
// (no node) stays as it is.
func (n Nesting) Roll(direct map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(direct))
	for id, v := range direct {
		out[id] += v
		if id == "" {
			continue
		}
		for _, anc := range n.Ancestors(id) {
			out[anc] += v
		}
	}
	return out
}

// Nest is the membership with each node's share rolled up: a node's share
// is that of the weight at or below it. The primary area, the feature's
// home, stays.
func (n Nesting) Nest(m Membership) Membership {
	return Membership{Primary: m.Primary, Shares: n.Roll(m.Shares)}
}

// Secondary are a nested membership's (Nest) secondary areas, sorted: the
// nodes other than the home and its ancestors holding more than
// SecondaryShare, the deepest only, so a node one below it also holds is
// left out. With no nesting it is m.Secondary().
func (n Nesting) Secondary(m Membership) []string {
	var held []string
	for id, share := range m.Shares {
		if id != "" && share > SecondaryShare && !n.Within(m.Primary, id) {
			held = append(held, id)
		}
	}
	var out []string
	for _, id := range held {
		if !slices.ContainsFunc(held, func(other string) bool { return other != id && n.Within(other, id) }) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}
