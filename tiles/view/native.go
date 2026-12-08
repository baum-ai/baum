package view

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NativeTile is a tile the view call wrote, drawn by the app's own
// components. Data has its type's shape (PathData, GraphData, DecisionData,
// SequenceData, TableData, ColumnsData, FlowData).
type NativeTile struct {
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	Title string          `json:"title"`
	Data  json.RawMessage `json:"data"`
}

// The native tile types.
const (
	TypeFlow     = "flow"
	TypeColumns  = "columns"
	TypeSequence = "sequence"
	TypeTable    = "table"
	TypePath     = "path"
	TypeGraph    = "graph"
	TypeDecision = "decision"
	TypeMermaid  = "mermaid"
)

// NativeTypes are the native tile types, in the order the prompt lists
// them: each kind of thing a diagram shows first, and flow, which the
// others replace for most uses, last.
var NativeTypes = []string{TypePath, TypeGraph, TypeMermaid, TypeDecision, TypeSequence, TypeTable, TypeColumns, TypeFlow}

// NativeUseWhen is the line a model reads to choose each native type: what
// it shows, in words to match against what a tile is to show. The map's
// prompt says how to choose between them.
var NativeUseWhen = map[string]string{
	TypePath:     "what happens to one thing from start to end (a request, a job, a file, a person's action), with the ways it stops early or skips ahead; the usual choice for \"how X works\"",
	TypeGraph:    "boxes and labelled arrows for what is not one line: states and what moves between them, a retry or loop, several sources into one result, one job that starts several, which parts feed which",
	TypeMermaid:  "a diagram whose shape you choose, written in Mermaid: boxes and arrows placed on a grid row by row, parts in labelled groups, a state machine, entities and their relations, classes, or any other kind Mermaid draws that no type here does",
	TypeDecision: "which outcome each condition picks, in the order the code checks them: where something lands, what a click does, which fallback applies",
	TypeSequence: "messages between two to four parties in order: a protocol, a handshake, a request that crosses processes or goes through something in between",
	TypeTable:    "values a reader compares, or the same thing under several settings or modes with one row each: limits, codes, states, who may do what",
	TypeColumns:  "two or three lists side by side the reader compares: allowed and refused, kept and removed; or, with rows, before and after compared item by item",
	TypeFlow:     "only when no other type fits: two or three separate paths side by side in lanes, each with its own steps and notes",
}

// NativeTitles names each native type in a word.
var NativeTitles = map[string]string{
	TypePath: "Path", TypeGraph: "Graph", TypeMermaid: "Mermaid", TypeDecision: "Decision",
	TypeFlow: "Flow", TypeColumns: "Columns", TypeSequence: "Sequence", TypeTable: "Table",
}

// Tones say how a part of a native tile reads; empty is plain.
var Tones = []string{"plain", "new", "good", "bad", "muted", "missing"}

// Joins are the connectors a flow step may have before it; empty is arrow.
var Joins = []string{"arrow", "both", "none"}

// Anchor cites a hunk of the pull request.
type Anchor struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Lines []int  `json:"lines,omitempty"`
}

// FlowData is a flow: lanes of steps joined by arrows. One lane without a
// label is a plain flow.
type FlowData struct {
	Caption string   `json:"caption,omitempty"`
	Source  []Anchor `json:"source"`
	Lanes   []Lane   `json:"lanes"`
}

// Lane is a row of a flow. From, on a lane after the first, is the step of
// the first lane (from 1) it branches off: an outcome that happens instead
// of what follows that step. The page draws the lane under the steps after
// it. 0 is a lane of its own.
type Lane struct {
	Label string     `json:"label,omitempty"`
	From  int        `json:"from,omitempty"`
	Steps []FlowStep `json:"steps"`
}

// FlowStep is a box of a flow. Join is the connector drawn before it,
// ignored on a lane's first step.
type FlowStep struct {
	Title string `json:"title"`
	Note  string `json:"note,omitempty"`
	// More is the detail the page shows when the step is opened.
	More string `json:"more,omitempty"`
	Tone string `json:"tone,omitempty"`
	Join string `json:"join,omitempty"`
}

// PathData is the path one thing takes: steps on one line, the ways it
// leaves the line and the steps it may skip. Steps count from 1.
type PathData struct {
	Caption string     `json:"caption,omitempty"`
	Source  []Anchor   `json:"source"`
	Steps   []PathStep `json:"steps"`
	Exits   []PathExit `json:"exits,omitempty"`
	Skips   []PathSkip `json:"skips,omitempty"`
	Band    *PathBand  `json:"band,omitempty"`
}

// PathStep is a stop on a path. More is the detail the page shows when the
// step is opened.
type PathStep struct {
	Title string `json:"title"`
	More  string `json:"more,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

// PathExit is a way the path ends early, after the step After: the case
// (Label), optionally what makes it happen (Why), and what happens then
// (Outcome).
type PathExit struct {
	After   int    `json:"after"`
	Label   string `json:"label"`
	Why     string `json:"why,omitempty"`
	Outcome string `json:"outcome"`
	Tone    string `json:"tone,omitempty"`
}

// PathSkip is a case that leaves the path after the step From and joins it
// again at the step To, passing over the steps between.
type PathSkip struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label"`
	Note  string `json:"note,omitempty"`
}

// PathBand names what the steps From to To share (one lock, one
// transaction, one process).
type PathBand struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label"`
}

// MermaidData is a diagram in Mermaid's language, of any kind Mermaid
// draws, which the app draws in its own theme. Its shape is the model's:
// Mermaid's grid layout places each box at a row and column. Styling is
// the app's: a node may carry one of the Tones as a class (`:::new`), and
// the check takes out lines that set colours, fonts or a theme.
type MermaidData struct {
	Caption string   `json:"caption,omitempty"`
	Source  []Anchor `json:"source"`
	Mermaid string   `json:"mermaid"`
}

// GraphData is boxes joined by labelled arrows: states and what moves
// between them, parts and what feeds what. Arrows may fan in, fan out and
// point back. From and To index Nodes.
type GraphData struct {
	Caption string      `json:"caption,omitempty"`
	Source  []Anchor    `json:"source"`
	Nodes   []GraphNode `json:"nodes"`
	Edges   []GraphEdge `json:"edges"`
}

// GraphNode is a box of a graph.
type GraphNode struct {
	Title string `json:"title"`
	Note  string `json:"note,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

// GraphEdge is an arrow of a graph. Dashed marks one that is beside the
// main run (in parallel, optional, only on failure).
type GraphEdge struct {
	From   int    `json:"from"`
	To     int    `json:"to"`
	Label  string `json:"label,omitempty"`
	Tone   string `json:"tone,omitempty"`
	Dashed bool   `json:"dashed,omitempty"`
}

// DecisionData is the outcome each condition picks, in the order the
// conditions are checked: the first that holds wins. Subject is what the
// conditions are about ("When a chip is clicked and…").
type DecisionData struct {
	Caption string        `json:"caption,omitempty"`
	Source  []Anchor      `json:"source"`
	Subject string        `json:"subject,omitempty"`
	Rows    []DecisionRow `json:"rows"`
}

// DecisionRow is one condition and its outcome.
type DecisionRow struct {
	When     string `json:"when"`
	WhenNote string `json:"when_note,omitempty"`
	Then     string `json:"then"`
	ThenNote string `json:"then_note,omitempty"`
	Tone     string `json:"tone,omitempty"`
}

// ColumnsData is two or three labelled lists side by side (can and
// can't), or, with Rows, two or three states of one thing compared item by
// item (before and after): each row holds one item per column, nil where
// that column has none, and the columns then have no items of their own.
type ColumnsData struct {
	Caption string          `json:"caption,omitempty"`
	Source  []Anchor        `json:"source"`
	Columns []Column        `json:"columns"`
	Rows    [][]*ColumnItem `json:"rows,omitempty"`
}

// Column is one list of a columns tile, or one side of its rows.
type Column struct {
	Label string       `json:"label"`
	Tone  string       `json:"tone,omitempty"`
	Items []ColumnItem `json:"items,omitempty"`
}

// ColumnItem is one entry of a column.
type ColumnItem struct {
	Title string `json:"title"`
	Note  string `json:"note,omitempty"`
}

// SequenceData is a sequence diagram: actors and the messages between them,
// in order. From and To index Actors; From == To is a note on that actor.
type SequenceData struct {
	Caption string         `json:"caption,omitempty"`
	Source  []Anchor       `json:"source"`
	Actors  []string       `json:"actors"`
	Steps   []SequenceStep `json:"steps"`
}

// SequenceStep is one message of a sequence. Reply marks an answer to an
// earlier message, drawn dashed. Change marks what the pull request does to
// it (Changes); Was is a changed message's text before it.
type SequenceStep struct {
	From   int    `json:"from"`
	To     int    `json:"to"`
	Text   string `json:"text"`
	Tone   string `json:"tone,omitempty"`
	Reply  bool   `json:"reply,omitempty"`
	Change string `json:"change,omitempty"`
	Was    string `json:"was,omitempty"`
}

// Changes are what a pull request does to a sequence's message.
var Changes = []string{"added", "changed"}

// TableData is a table; every row is as long as Columns.
type TableData struct {
	Caption string   `json:"caption,omitempty"`
	Source  []Anchor `json:"source"`
	Columns []string `json:"columns"`
	Rows    [][]Cell `json:"rows"`
}

// Cell is one cell of a table: its text and, optionally, what the value was
// before the change. A cell encodes as a plain string when it has no Was,
// and decodes from either that string or {"text": ..., "was": ...}.
type Cell struct {
	Text string
	Was  string
}

// MarshalJSON encodes a cell without a Was as its text.
func (c Cell) MarshalJSON() ([]byte, error) {
	if c.Was == "" {
		return json.Marshal(c.Text)
	}
	return json.Marshal(struct {
		Text string `json:"text"`
		Was  string `json:"was"`
	}{c.Text, c.Was})
}

// UnmarshalJSON decodes a cell from a string or from {text, was}; was may be
// null.
func (c *Cell) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		*c = Cell{Text: text}
		return nil
	}
	var object struct {
		Text *string `json:"text"`
		Was  *string `json:"was"`
	}
	if err := json.Unmarshal(raw, &object); err != nil || object.Text == nil {
		return fmt.Errorf("a table cell is a string or {text, was}")
	}
	*c = Cell{Text: *object.Text, Was: str(object.Was)}
	return nil
}

// The limits of the native tiles.
const (
	MaxLanes        = 4
	MaxLaneSteps    = 6
	MaxLaneLabel    = 24
	MaxStepTitle    = 60
	MaxNote         = 80
	MaxMore         = 300
	MinColumns      = 2
	MaxColumns      = 3
	MaxColumnItems  = 8
	MaxColumnLabel  = 40
	MaxItemTitle    = 80
	MinActors       = 2
	MaxActors       = 4
	MaxActor        = 24
	MaxSequence     = 10
	MaxSequenceText = 80
	MinTableColumns = 2
	MaxTableColumns = 5
	MaxTableRows    = 12
	MaxTableHeading = 40
	MaxCell         = 120
	MinPathSteps    = 2
	MaxPathSteps    = 7
	MaxPathTitle    = 40
	MaxPathExits    = 5
	MaxPathSkips    = 2
	MaxPathLabel    = 32
	MaxPathText     = 60
	MinGraphNodes   = 2
	MaxGraphNodes   = 10
	MaxGraphEdges   = 14
	MaxNodeTitle    = 40
	MaxNodeNote     = 60
	MaxEdgeLabel    = 32
	MinDecisionRows = 2
	MaxDecisionRows = 8
	MaxSubject      = 60
	MaxDecisionText = 80
	// MaxMermaid is the most characters a Mermaid diagram may have, and
	// MaxMermaidLines the most lines: a diagram past either is cut short
	// nowhere, since a cut would break its syntax; it fails instead.
	MaxMermaid      = 6000
	MaxMermaidLines = 160
)

var (
	nativeID    = regexp.MustCompile(`^dg_[a-z0-9_]{1,60}$`)
	hunkMention = regexp.MustCompile(`\bh_[0-9a-f]{12}\b`)
	mdLink      = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\s]+\)`)
	mdHeading   = regexp.MustCompile(`^#{1,6}\s+`)
)

// nativeCheck checks one native tile's text and data, as the normaliser
// does: it says why the tile is dropped, or returns it with its text
// cleaned and cut and its anchors kept to the review's hunks.
type nativeCheck struct {
	review *Review
	report *Report
	// problem is the first reason the tile is dropped.
	problem string
}

func (n *nativeCheck) fail(format string, args ...any) {
	if n.problem == "" {
		n.problem = fmt.Sprintf(format, args...)
	}
}

// text cleans a text of the tile: required text that is empty, or any text
// that names a hunk, fails the tile; text over its limit is cut.
func (n *nativeCheck) text(s string, limit int, required bool, what string) string {
	out, problem := n.report.text(s, limit)
	switch {
	case problem != "":
		n.fail("%s %s", what, problem)
	case required && out == "":
		n.fail("%s is empty", what)
	}
	return out
}

func (n *nativeCheck) count(got, lo, hi int, what string) {
	if got < lo || got > hi {
		n.fail("it has %d %s, not %d to %d", got, what, lo, hi)
	}
}

func oneOf(value string, allowed []string) string {
	if value == "plain" || value == "arrow" || !slices.Contains(allowed, value) {
		return ""
	}
	return value
}

// anchors keeps the hunk anchors that cite a hunk of the review, once each,
// at most MaxSource; each anchor dropped is counted.
func (n *nativeCheck) anchors(in []Anchor) []Anchor {
	out := []Anchor{}
	seen := map[string]bool{}
	for _, a := range in {
		if a.Type != "hunk" || !n.review.HasHunk(a.ID) || seen[a.ID] || len(out) == MaxSource {
			n.report.fix(FixAnchor, "an anchor cites no hunk of this pull request")
			continue
		}
		seen[a.ID] = true
		if len(a.Lines) != 2 || a.Lines[0] < 1 || a.Lines[1] < a.Lines[0] {
			a.Lines = nil
		}
		out = append(out, Anchor{Type: "hunk", ID: a.ID, Lines: a.Lines})
	}
	return out
}

// check returns the tile checked, or false with the problem when it is
// dropped.
func (n *nativeCheck) check(t NativeTile) (NativeTile, bool) {
	if !nativeID.MatchString(t.ID) {
		n.fail("its ID is not dg_ followed by a slug")
		return t, false
	}
	t.Title = n.text(t.Title, MaxTitle, true, "its title")
	var data any
	switch t.Type {
	case TypeFlow:
		data = n.flow(t.Data)
	case TypeColumns:
		data = n.columns(t.Data)
	case TypeSequence:
		data = n.sequence(t.Data)
	case TypeTable:
		data = n.table(t.Data)
	case TypePath:
		data = n.path(t.Data)
	case TypeGraph:
		data = n.graph(t.Data)
	case TypeDecision:
		data = n.decision(t.Data)
	case TypeMermaid:
		data = n.mermaid(t.Data)
	default:
		n.fail("its type is not one of %s", strings.Join(NativeTypes, ", "))
	}
	if n.problem != "" {
		return t, false
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		n.fail("its data does not encode")
		return t, false
	}
	t.Data = encoded
	return t, true
}

func (n *nativeCheck) decode(raw json.RawMessage, into any) bool {
	if err := json.Unmarshal(raw, into); err != nil {
		n.fail("its data does not have its type's shape")
		return false
	}
	return true
}

func (n *nativeCheck) flow(raw json.RawMessage) any {
	var d FlowData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Lanes), 1, MaxLanes, "lanes")
	for i := range d.Lanes {
		lane := &d.Lanes[i]
		lane.Label = n.text(lane.Label, MaxLaneLabel, false, "a lane's label")
		// A branch names a step of the first lane; any other is dropped.
		if i == 0 || lane.From < 1 || lane.From > len(d.Lanes[0].Steps) {
			lane.From = 0
		}
		n.count(len(lane.Steps), 1, MaxLaneSteps, "steps in a lane")
		for j := range lane.Steps {
			step := &lane.Steps[j]
			step.Title = n.text(step.Title, MaxStepTitle, true, "a step's title")
			step.Note = n.text(step.Note, MaxNote, false, "a step's note")
			step.More = n.text(step.More, MaxMore, false, "a step's more")
			step.Tone, step.Join = oneOf(step.Tone, Tones), oneOf(step.Join, Joins)
			if j == 0 {
				step.Join = ""
			}
		}
	}
	return d
}

func (n *nativeCheck) columns(raw json.RawMessage) any {
	var d ColumnsData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Columns), MinColumns, MaxColumns, "columns")
	item := func(it *ColumnItem) {
		it.Title = n.text(it.Title, MaxItemTitle, true, "an item's title")
		it.Note = n.text(it.Note, MaxNote, false, "an item's note")
	}
	compared := len(d.Rows) > 0
	for i := range d.Columns {
		c := &d.Columns[i]
		c.Label = n.text(c.Label, MaxColumnLabel, true, "a column's label")
		c.Tone = oneOf(c.Tone, Tones)
		if compared {
			// Rows hold the items; a column's own list would be drawn nowhere.
			if len(c.Items) > 0 {
				n.report.fix(FixNativeItem, "a compared column has items of its own")
			}
			c.Items = nil
			continue
		}
		n.count(len(c.Items), 1, MaxColumnItems, "items in a column")
		for j := range c.Items {
			item(&c.Items[j])
		}
	}
	if !compared {
		return d
	}
	// A row is as wide as the columns: a short one is padded with gaps, a
	// long one cut, and a row of gaps only dropped.
	rows := [][]*ColumnItem{}
	for _, row := range d.Rows {
		if len(row) != len(d.Columns) {
			n.report.fix(FixNativeItem, "a compared row is not as long as the columns")
		}
		row = append(row, make([]*ColumnItem, max(0, len(d.Columns)-len(row)))...)[:len(d.Columns)]
		kept := false
		for _, it := range row {
			if it != nil {
				item(it)
				kept = true
			}
		}
		if kept {
			rows = append(rows, row)
		}
	}
	if len(rows) > MaxColumnItems {
		n.report.fix(FixNativeItem, "a columns tile has more rows than it may")
		rows = rows[:MaxColumnItems]
	}
	d.Rows = rows
	n.count(len(d.Rows), 1, MaxColumnItems, "rows")
	return d
}

func (n *nativeCheck) sequence(raw json.RawMessage) any {
	var d SequenceData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Actors), MinActors, MaxActors, "actors")
	n.count(len(d.Steps), 1, MaxSequence, "steps")
	for i := range d.Actors {
		d.Actors[i] = n.text(d.Actors[i], MaxActor, true, "an actor")
	}
	for i := range d.Steps {
		s := &d.Steps[i]
		if s.From < 0 || s.To < 0 || s.From >= len(d.Actors) || s.To >= len(d.Actors) {
			n.fail("a step names an actor it does not have")
		}
		s.Text = n.text(s.Text, MaxSequenceText, true, "a step's text")
		s.Tone = oneOf(s.Tone, Tones)
		s.Change = oneOf(s.Change, Changes)
		if s.Change != "changed" {
			s.Was = ""
		}
		s.Was = n.text(s.Was, MaxSequenceText, false, "a step's earlier text")
	}
	return d
}

func (n *nativeCheck) table(raw json.RawMessage) any {
	var d TableData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Columns), MinTableColumns, MaxTableColumns, "columns")
	for i := range d.Columns {
		d.Columns[i] = n.text(d.Columns[i], MaxTableHeading, true, "a column heading")
	}
	rows := [][]Cell{}
	for _, row := range d.Rows {
		if len(row) != len(d.Columns) {
			n.report.fix(FixNativeItem, "a table row is not as long as its columns")
			continue
		}
		for j := range row {
			row[j] = Cell{Text: n.text(row[j].Text, MaxCell, false, "a cell"), Was: n.text(row[j].Was, MaxCell, false, "a cell's was")}
		}
		rows = append(rows, row)
	}
	if len(rows) > MaxTableRows {
		n.report.fix(FixNativeItem, "a table has more rows than it may")
		rows = rows[:MaxTableRows]
	}
	d.Rows = rows
	n.count(len(d.Rows), 1, MaxTableRows, "rows")
	return d
}

// path checks a path. A way out, a skip or the band that names a step the
// path does not have is dropped and counted, as a row of the wrong length
// is; the path is still shown.
func (n *nativeCheck) path(raw json.RawMessage) any {
	var d PathData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Steps), MinPathSteps, MaxPathSteps, "steps")
	for i := range d.Steps {
		s := &d.Steps[i]
		s.Title = n.text(s.Title, MaxPathTitle, true, "a step's title")
		s.More = n.text(s.More, MaxMore, false, "a step's more")
		s.Tone = oneOf(s.Tone, Tones)
	}
	steps := len(d.Steps)
	var exits []PathExit
	for _, e := range d.Exits {
		if e.After < 1 || e.After > steps || len(exits) == MaxPathExits {
			n.report.fix(FixNativeItem, "a way out names no step of the path, or is past the limit")
			continue
		}
		e.Label = n.text(e.Label, MaxPathLabel, true, "a way out's label")
		e.Why = n.text(e.Why, MaxPathText, false, "a way out's why")
		e.Outcome = n.text(e.Outcome, MaxPathText, true, "a way out's outcome")
		e.Tone = oneOf(e.Tone, Tones)
		exits = append(exits, e)
	}
	slices.SortStableFunc(exits, func(a, b PathExit) int { return a.After - b.After })
	d.Exits = exits
	var skips []PathSkip
	for _, s := range d.Skips {
		if s.From < 1 || s.To > steps || s.To < s.From+2 || len(skips) == MaxPathSkips {
			n.report.fix(FixNativeItem, "a skip passes over no step of the path, or is past the limit")
			continue
		}
		s.Label = n.text(s.Label, MaxPathLabel, true, "a skip's label")
		s.Note = n.text(s.Note, MaxPathText, false, "a skip's note")
		skips = append(skips, s)
	}
	d.Skips = skips
	if b := d.Band; b != nil {
		if b.From < 1 || b.To > steps || b.To < b.From || strings.TrimSpace(b.Label) == "" {
			n.report.fix(FixNativeItem, "the band names no run of the path's steps")
			d.Band = nil
		} else {
			b.Label = n.text(b.Label, MaxPathLabel, true, "the band's label")
		}
	}
	return d
}

// graph checks a graph. An arrow that names a box the graph does not have,
// joins a box to itself or repeats another is dropped and counted; a graph
// left with no arrow, or with a box no arrow touches, fails.
func (n *nativeCheck) graph(raw json.RawMessage) any {
	var d GraphData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	n.count(len(d.Nodes), MinGraphNodes, MaxGraphNodes, "boxes")
	for i := range d.Nodes {
		node := &d.Nodes[i]
		node.Title = n.text(node.Title, MaxNodeTitle, true, "a box's title")
		node.Note = n.text(node.Note, MaxNodeNote, false, "a box's note")
		node.Tone = oneOf(node.Tone, Tones)
	}
	edges := []GraphEdge{}
	seen := map[[2]int]bool{}
	touched := map[int]bool{}
	for _, e := range d.Edges {
		key := [2]int{e.From, e.To}
		if e.From < 0 || e.To < 0 || e.From >= len(d.Nodes) || e.To >= len(d.Nodes) || e.From == e.To || seen[key] || len(edges) == MaxGraphEdges {
			n.report.fix(FixNativeItem, "an arrow names no box, joins a box to itself, repeats another or is past the limit")
			continue
		}
		seen[key] = true
		touched[e.From], touched[e.To] = true, true
		e.Label = n.text(e.Label, MaxEdgeLabel, false, "an arrow's label")
		e.Tone = oneOf(e.Tone, Tones)
		edges = append(edges, e)
	}
	d.Edges = edges
	n.count(len(d.Edges), 1, MaxGraphEdges, "arrows")
	if n.problem == "" && len(touched) != len(d.Nodes) {
		n.fail("%d of its boxes have no arrow", len(d.Nodes)-len(touched))
	}
	return d
}

func (n *nativeCheck) decision(raw json.RawMessage) any {
	var d DecisionData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	d.Subject = n.text(d.Subject, MaxSubject, false, "its subject")
	if len(d.Rows) > MaxDecisionRows {
		n.report.fix(FixNativeItem, "a decision has more rows than it may")
		d.Rows = d.Rows[:MaxDecisionRows]
	}
	n.count(len(d.Rows), MinDecisionRows, MaxDecisionRows, "rows")
	for i := range d.Rows {
		r := &d.Rows[i]
		r.When = n.text(r.When, MaxDecisionText, true, "a row's condition")
		r.WhenNote = n.text(r.WhenNote, MaxDecisionText, false, "a condition's note")
		r.Then = n.text(r.Then, MaxDecisionText, true, "a row's outcome")
		r.ThenNote = n.text(r.ThenNote, MaxDecisionText, false, "an outcome's note")
		r.Tone = oneOf(r.Tone, Tones)
	}
	return d
}

// clean makes text one plain line: control and zero-width characters
// removed, whitespace folded, and markdown other than `code` spans taken
// out (emphasis markers, links to their text, a heading's hashes).
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return ' '
		case unicode.IsControl(r), r == 0x200b, r == 0x200c, r == 0x200d, r == 0x2060, r == 0xfeff:
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdHeading.ReplaceAllString(s, "")
	if !strings.Contains(s, "`") {
		s = strings.NewReplacer("**", "", "__", "").Replace(s)
	} else {
		// Emphasis is taken out only outside code spans.
		parts := strings.Split(s, "`")
		for i := 0; i < len(parts); i += 2 {
			parts[i] = strings.NewReplacer("**", "", "__", "").Replace(parts[i])
		}
		s = strings.Join(parts, "`")
	}
	return strings.TrimSpace(s)
}

// cut shortens text to at most limit characters at a word boundary, with
// an ellipsis.
func cut(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)[:limit-1]
	out := string(runes)
	if i := strings.LastIndex(out, " "); i > limit/2 {
		out = out[:i]
	}
	return strings.TrimRight(out, " ,;:.-") + "…"
}

// CheckNative checks a native tile's data of type typ (one of NativeTypes) as Normalize checks a diagram: it returns the data
// cleaned (text made plain and cut to its limits, anchors kept to the hunks
// hasHunk knows, rows of the wrong length dropped), the reason the tile
// cannot be shown ("" when it can) and what the check fixed (Report.Counts:
// FixCut for each text cut, FixAnchor and FixNativeItem for each anchor or
// row dropped). A baum.review/2 tile carries its caption and citations
// beside its data; data without them checks the same.
func CheckNative(typ string, data json.RawMessage, hasHunk func(string) bool) (json.RawMessage, string, Report) {
	hunks := map[string]bool{}
	var anchors struct {
		Source []Anchor `json:"source"`
	}
	_ = json.Unmarshal(data, &anchors)
	for _, a := range anchors.Source {
		if hasHunk != nil && hasHunk(a.ID) {
			hunks[a.ID] = true
		}
	}
	report := &Report{}
	check := &nativeCheck{review: &Review{hunks: hunks}, report: report}
	out, ok := check.check(NativeTile{ID: "dg_check", Type: typ, Title: "check", Data: data})
	if !ok {
		return nil, check.problem, *report
	}
	return out.Data, "", *report
}

// Clean makes text one plain line as the native tiles' checks do: control
// and zero-width characters removed, whitespace folded and markdown other
// than `code` spans taken out.
func Clean(s string) string { return clean(s) }

// Cut shortens text to at most limit characters at a word boundary, with an
// ellipsis.
func Cut(s string, limit int) string { return cut(s, limit) }
