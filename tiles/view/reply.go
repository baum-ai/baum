package view

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// ReplyDiagram is a native tile as a model writes it: the fields of
// its type are set, the others absent. Columns is a columns tile's columns
// (objects) or a table's headings (strings), and Rows a columns tile's
// compared items or a table's cells.
type ReplyDiagram struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Title   string          `json:"title"`
	Caption *string         `json:"caption"`
	Source  []string        `json:"source"`
	Lanes   []replyLane     `json:"lanes,omitempty"`
	Columns json.RawMessage `json:"columns,omitempty"`
	Actors  []string        `json:"actors,omitempty"`
	// Steps is a sequence's messages or a path's steps; Rows a columns
	// tile's compared items, a table's cells or a decision's rows.
	Steps   json.RawMessage `json:"steps,omitempty"`
	Rows    json.RawMessage `json:"rows,omitempty"`
	Exits   []replyExit     `json:"exits,omitempty"`
	Skips   []replySkip     `json:"skips,omitempty"`
	Band    *replyBand      `json:"band,omitempty"`
	Nodes   []replyNode     `json:"nodes,omitempty"`
	Edges   []replyEdge     `json:"edges,omitempty"`
	Subject *string         `json:"subject,omitempty"`
	// Mermaid is a mermaid tile's diagram, in Mermaid's language.
	Mermaid *string `json:"mermaid,omitempty"`
}

type replyPathStep struct {
	Title string  `json:"title"`
	More  *string `json:"more"`
	Tone  *string `json:"tone"`
}

type replyExit struct {
	After   int     `json:"after"`
	Label   string  `json:"label"`
	Why     *string `json:"why"`
	Outcome string  `json:"outcome"`
	Tone    *string `json:"tone"`
}

type replySkip struct {
	From  int     `json:"from"`
	To    int     `json:"to"`
	Label string  `json:"label"`
	Note  *string `json:"note"`
}

type replyBand struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Label string `json:"label"`
}

type replyNode struct {
	Title string  `json:"title"`
	Note  *string `json:"note"`
	Tone  *string `json:"tone"`
}

type replyEdge struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Label  *string `json:"label"`
	Tone   *string `json:"tone"`
	Dashed *bool   `json:"dashed"`
}

type replyDecisionRow struct {
	When     string  `json:"when"`
	WhenNote *string `json:"when_note"`
	Then     string  `json:"then"`
	ThenNote *string `json:"then_note"`
	Tone     *string `json:"tone"`
}

type replyLane struct {
	Label *string         `json:"label"`
	From  *int            `json:"from"`
	Steps []replyFlowStep `json:"steps"`
}

type replyFlowStep struct {
	Title string  `json:"title"`
	Note  *string `json:"note"`
	More  *string `json:"more"`
	Tone  *string `json:"tone"`
	Join  *string `json:"join"`
}

type replyColumn struct {
	Label string      `json:"label"`
	Tone  *string     `json:"tone"`
	Items []replyItem `json:"items"`
}

type replyItem struct {
	Title string  `json:"title"`
	Note  *string `json:"note"`
}

type replySeqStep struct {
	From   int     `json:"from"`
	To     int     `json:"to"`
	Text   string  `json:"text"`
	Tone   *string `json:"tone"`
	Reply  *bool   `json:"reply"`
	Change *string `json:"change"`
	Was    *string `json:"was"`
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// DiagramSchema is the JSON Schema of one native tile of a type (one of
// NativeTypes) as a tile agent writes it, without its id:
// its title, caption, source hunk IDs and its type's own fields, every
// property required and absent values null, so it serves providers' strict
// structured outputs. Nil for any other type.
func DiagramSchema(kind string) []byte {
	if !slices.Contains(NativeTypes, kind) {
		return nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(diagramSchema(kind))); err != nil {
		panic("view: a diagram schema is not JSON: " + err.Error())
	}
	return compact.Bytes()
}

// diagramSchema is the schema of one reply diagram of a type, without its
// id.
func diagramSchema(kind string) string {
	nullable := func(limit int) string { return fmt.Sprintf(`{"type": ["string", "null"], "maxLength": %d}`, limit) }
	text := func(limit int) string {
		return fmt.Sprintf(`{"type": "string", "minLength": 1, "maxLength": %d}`, limit)
	}
	tone := `{"type": ["string", "null"], "enum": ["plain", "new", "good", "bad", "muted", "missing", null]}`
	source := fmt.Sprintf(`{"type": "array", "maxItems": %d, "items": {"type": "string", "pattern": "^h_[0-9a-f]{12}(-[0-9]+)?$"}}`, MaxSource)
	diagram := func(props, required string) string {
		return fmt.Sprintf(`{
          "type": "object",
          "additionalProperties": false,
          "required": ["type", "title", "caption", "source", %s],
          "properties": {
            "type": {"type": "string", "enum": [%q]},
            "title": %s,
            "caption": %s,
            "source": %s,
            %s
          }
        }`, required, kind, text(MaxTitle), nullable(MaxCaption), source, props)
	}
	moreRequired, moreProperty := `, "more"`, fmt.Sprintf(`, "more": %s`, nullable(MaxMore))
	switch kind {
	case TypeFlow:
		return diagram(fmt.Sprintf(`"lanes": {"type": "array", "minItems": 1, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["label", "from", "steps"],
              "properties": {
                "label": %s,
                "from": {"type": ["integer", "null"], "minimum": 1, "maximum": %d},
                "steps": {"type": "array", "minItems": 1, "maxItems": %d, "items": {
                  "type": "object", "additionalProperties": false, "required": ["title", "note"%s, "tone", "join"],
                  "properties": {"title": %s, "note": %s%s, "tone": %s, "join": {"type": ["string", "null"], "enum": ["arrow", "both", "none", null]}}
                }}
              }
            }}`, MaxLanes, nullable(MaxLaneLabel), MaxLaneSteps, MaxLaneSteps, moreRequired, text(MaxStepTitle), nullable(MaxNote), moreProperty, tone), `"lanes"`)
	case TypeColumns:
		item := fmt.Sprintf(`{"type": "object", "additionalProperties": false, "required": ["title", "note"], "properties": {"title": %s, "note": %s}}`, text(MaxItemTitle), nullable(MaxNote))
		return diagram(fmt.Sprintf(`"columns": {"type": "array", "minItems": %d, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["label", "tone", "items"],
              "properties": {
                "label": %s, "tone": %s,
                "items": {"type": ["array", "null"], "minItems": 1, "maxItems": %d, "items": %s, "description": "The column's list; null when rows compare the columns."}
              }
            }},
            "rows": {"type": ["array", "null"], "description": "When the columns are states of one thing (before and after), the items compared one row at a time: one item per column, the same item in each state, null where a column has none; then every column's items are null. Null for lists of different things.", "minItems": 1, "maxItems": %d, "items": {"type": "array", "minItems": %d, "maxItems": %d, "items": {"anyOf": [%s, {"type": "null"}]}}}`,
			MinColumns, MaxColumns, text(MaxColumnLabel), tone, MaxColumnItems, item, MaxColumnItems, MinColumns, MaxColumns, item), `"columns", "rows"`)
	case TypeSequence:
		return diagram(fmt.Sprintf(`"actors": {"type": "array", "minItems": %d, "maxItems": %d, "items": %s},
            "steps": {"type": "array", "minItems": 1, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["from", "to", "text", "tone", "reply", "change", "was"],
              "properties": {"from": {"type": "integer", "minimum": 0, "maximum": %d}, "to": {"type": "integer", "minimum": 0, "maximum": %d}, "text": %s, "tone": %s, "reply": {"type": ["boolean", "null"]},
                "change": {"type": ["string", "null"], "enum": ["added", "changed", null]}, "was": %s}
            }}`, MinActors, MaxActors, text(MaxActor), MaxSequence, MaxActors-1, MaxActors-1, text(MaxSequenceText), tone, nullable(MaxSequenceText)), `"actors", "steps"`)
	case TypePath:
		step := fmt.Sprintf(`{"type": "integer", "minimum": 1, "maximum": %d}`, MaxPathSteps)
		return diagram(fmt.Sprintf(`"steps": {"type": "array", "minItems": %d, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["title", "more", "tone"],
              "properties": {"title": %s, "more": %s, "tone": %s}
            }},
            "exits": {"type": "array", "maxItems": %d, "description": "The ways the path ends early; empty when it has none.", "items": {
              "type": "object", "additionalProperties": false, "required": ["after", "label", "why", "outcome", "tone"],
              "properties": {"after": %s, "label": %s, "why": %s, "outcome": %s, "tone": %s}
            }},
            "skips": {"type": "array", "maxItems": %d, "description": "The cases that pass over steps and join the path again; empty when it has none.", "items": {
              "type": "object", "additionalProperties": false, "required": ["from", "to", "label", "note"],
              "properties": {"from": %s, "to": %s, "label": %s, "note": %s}
            }},
            "band": {"anyOf": [{"type": "null"}, {
              "type": "object", "additionalProperties": false, "required": ["from", "to", "label"],
              "properties": {"from": %s, "to": %s, "label": %s}
            }]}`,
			MinPathSteps, MaxPathSteps, text(MaxPathTitle), nullable(MaxMore), tone,
			MaxPathExits, step, text(MaxPathLabel), nullable(MaxPathText), text(MaxPathText), tone,
			MaxPathSkips, step, step, text(MaxPathLabel), nullable(MaxPathText),
			step, step, text(MaxPathLabel)), `"steps", "exits", "skips", "band"`)
	case TypeGraph:
		index := fmt.Sprintf(`{"type": "integer", "minimum": 0, "maximum": %d}`, MaxGraphNodes-1)
		return diagram(fmt.Sprintf(`"nodes": {"type": "array", "minItems": %d, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["title", "note", "tone"],
              "properties": {"title": %s, "note": %s, "tone": %s}
            }},
            "edges": {"type": "array", "minItems": 1, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["from", "to", "label", "tone", "dashed"],
              "properties": {"from": %s, "to": %s, "label": %s, "tone": %s, "dashed": {"type": ["boolean", "null"]}}
            }}`, MinGraphNodes, MaxGraphNodes, text(MaxNodeTitle), nullable(MaxNodeNote), tone,
			MaxGraphEdges, index, index, nullable(MaxEdgeLabel), tone), `"nodes", "edges"`)
	case TypeMermaid:
		return diagram(fmt.Sprintf(`"mermaid": {"type": "string", "minLength": 1, "maxLength": %d, "description": "The diagram in Mermaid's language, of any kind Mermaid draws. For boxes and arrows, place each box with the grid layout: frontmatter config layout grid, and A[\"Label\"]@{ row: 1, column: 2 } on a node. Style with the classes :::new, :::good, :::bad, :::muted only."}`, MaxMermaid), `"mermaid"`)
	case TypeDecision:
		return diagram(fmt.Sprintf(`"subject": %s,
            "rows": {"type": "array", "minItems": %d, "maxItems": %d, "items": {
              "type": "object", "additionalProperties": false, "required": ["when", "when_note", "then", "then_note", "tone"],
              "properties": {"when": %s, "when_note": %s, "then": %s, "then_note": %s, "tone": %s}
            }}`, nullable(MaxSubject), MinDecisionRows, MaxDecisionRows,
			text(MaxDecisionText), nullable(MaxDecisionText), text(MaxDecisionText), nullable(MaxDecisionText), tone), `"subject", "rows"`)
	case TypeTable:
		return diagram(fmt.Sprintf(`"columns": {"type": "array", "minItems": %d, "maxItems": %d, "items": %s},
            "rows": {"type": "array", "minItems": 1, "maxItems": %d, "items": {"type": "array", "minItems": %d, "maxItems": %d, "items": {"anyOf": [{"type": "string", "maxLength": %d}, {
              "type": "object", "additionalProperties": false, "required": ["text", "was"],
              "properties": {"text": {"type": "string", "maxLength": %d}, "was": %s}
            }]}}}`,
			MinTableColumns, MaxTableColumns, text(MaxTableHeading), MaxTableRows, MinTableColumns, MaxTableColumns, MaxCell, MaxCell, nullable(MaxCell)), `"columns", "rows"`)
	}
	return ""
}

// CheckDiagram checks one native tile as a tile agent writes it (a
// ReplyDiagram, its ID ignored) against the hunks of the pull request, as
// Normalize checks a composition's diagrams: it returns the tile's title and
// its data in its type's stored shape (PathData, FlowData and the others),
// cleaned and cut, with its anchors kept to hunks hasHunk
// knows, and the fixes made; or the problem that drops it, in the host's
// words.
func CheckDiagram(d ReplyDiagram, hasHunk func(string) bool) (title string, data json.RawMessage, report Report, problem string) {
	encoded, ok := diagramData(d)
	if !ok {
		return "", nil, report, "it does not have the properties of its type"
	}
	raw, err := json.Marshal(encoded)
	if err != nil || encoded == nil {
		return "", nil, report, fmt.Sprintf("its type is not one of %s", strings.Join(NativeTypes, ", "))
	}
	hunks := map[string]bool{}
	for _, id := range d.Source {
		if hasHunk != nil && hasHunk(id) {
			hunks[id] = true
		}
	}
	check := &nativeCheck{review: &Review{hunks: hunks}, report: &report}
	checked, ok := check.check(NativeTile{ID: "dg_tile", Type: d.Type, Title: d.Title, Data: raw})
	if !ok {
		return "", nil, report, check.problem
	}
	return checked.Title, checked.Data, report, ""
}

// diagramData is a reply diagram's data in its type's stored shape; false
// when it does not have its type's fields. An unknown type gives no data
// and true: normalisation drops the tile.
func diagramData(d ReplyDiagram) (any, bool) {
	source := []Anchor{}
	for _, id := range d.Source {
		source = append(source, Anchor{Type: "hunk", ID: id})
	}
	caption := str(d.Caption)
	switch d.Type {
	case TypeFlow:
		if len(d.Lanes) == 0 {
			return nil, false
		}
		out := FlowData{Caption: caption, Source: source}
		for _, l := range d.Lanes {
			lane := Lane{Label: str(l.Label), Steps: []FlowStep{}}
			if l.From != nil {
				lane.From = *l.From
			}
			for _, s := range l.Steps {
				lane.Steps = append(lane.Steps, FlowStep{Title: s.Title, Note: str(s.Note), More: str(s.More), Tone: str(s.Tone), Join: str(s.Join)})
			}
			out.Lanes = append(out.Lanes, lane)
		}
		return out, true
	case TypeColumns:
		var columns []replyColumn
		if json.Unmarshal(d.Columns, &columns) != nil || len(columns) == 0 {
			return nil, false
		}
		out := ColumnsData{Caption: caption, Source: source}
		for _, c := range columns {
			column := Column{Label: c.Label, Tone: str(c.Tone)}
			for _, item := range c.Items {
				column.Items = append(column.Items, ColumnItem{Title: item.Title, Note: str(item.Note)})
			}
			out.Columns = append(out.Columns, column)
		}
		var rows [][]*replyItem
		if len(d.Rows) > 0 && json.Unmarshal(d.Rows, &rows) != nil {
			return nil, false
		}
		for _, r := range rows {
			row := make([]*ColumnItem, len(r))
			for i, item := range r {
				if item != nil {
					row[i] = &ColumnItem{Title: item.Title, Note: str(item.Note)}
				}
			}
			out.Rows = append(out.Rows, row)
		}
		return out, true
	case TypeSequence:
		var steps []replySeqStep
		if len(d.Actors) == 0 || json.Unmarshal(d.Steps, &steps) != nil || len(steps) == 0 {
			return nil, false
		}
		out := SequenceData{Caption: caption, Source: source, Actors: d.Actors}
		for _, s := range steps {
			out.Steps = append(out.Steps, SequenceStep{From: s.From, To: s.To, Text: s.Text, Tone: str(s.Tone), Reply: s.Reply != nil && *s.Reply, Change: str(s.Change), Was: str(s.Was)})
		}
		return out, true
	case TypeTable:
		var headings []string
		var rows [][]Cell
		if json.Unmarshal(d.Columns, &headings) != nil || len(headings) == 0 ||
			json.Unmarshal(d.Rows, &rows) != nil || len(rows) == 0 {
			return nil, false
		}
		return TableData{Caption: caption, Source: source, Columns: headings, Rows: rows}, true
	case TypePath:
		var steps []replyPathStep
		if json.Unmarshal(d.Steps, &steps) != nil || len(steps) == 0 {
			return nil, false
		}
		out := PathData{Caption: caption, Source: source}
		for _, s := range steps {
			out.Steps = append(out.Steps, PathStep{Title: s.Title, More: str(s.More), Tone: str(s.Tone)})
		}
		for _, e := range d.Exits {
			out.Exits = append(out.Exits, PathExit{After: e.After, Label: e.Label, Why: str(e.Why), Outcome: e.Outcome, Tone: str(e.Tone)})
		}
		for _, s := range d.Skips {
			out.Skips = append(out.Skips, PathSkip{From: s.From, To: s.To, Label: s.Label, Note: str(s.Note)})
		}
		if b := d.Band; b != nil {
			out.Band = &PathBand{From: b.From, To: b.To, Label: b.Label}
		}
		return out, true
	case TypeGraph:
		if len(d.Nodes) == 0 || len(d.Edges) == 0 {
			return nil, false
		}
		out := GraphData{Caption: caption, Source: source}
		for _, node := range d.Nodes {
			out.Nodes = append(out.Nodes, GraphNode{Title: node.Title, Note: str(node.Note), Tone: str(node.Tone)})
		}
		for _, e := range d.Edges {
			out.Edges = append(out.Edges, GraphEdge{From: e.From, To: e.To, Label: str(e.Label), Tone: str(e.Tone), Dashed: e.Dashed != nil && *e.Dashed})
		}
		return out, true
	case TypeMermaid:
		if d.Mermaid == nil {
			return nil, false
		}
		return MermaidData{Caption: caption, Source: source, Mermaid: *d.Mermaid}, true
	case TypeDecision:
		var rows []replyDecisionRow
		if json.Unmarshal(d.Rows, &rows) != nil || len(rows) == 0 {
			return nil, false
		}
		out := DecisionData{Caption: caption, Source: source, Subject: str(d.Subject)}
		for _, r := range rows {
			out.Rows = append(out.Rows, DecisionRow{When: r.When, WhenNote: str(r.WhenNote), Then: r.Then, ThenNote: str(r.ThenNote), Tone: str(r.Tone)})
		}
		return out, true
	}
	return nil, true
}
