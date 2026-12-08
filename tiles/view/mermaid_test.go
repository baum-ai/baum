package view_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/baum-ai/baum/tiles/view"
)

func TestCleanMermaidKeepsTheShapeAndDropsStyling(t *testing.T) {
	in := "---\r\ntitle: Checks\r\nconfig:\r\n  layout: grid\r\n  theme: forest\r\n  grid:\r\n    columnGap: 40\r\n  themeVariables:\r\n    primaryColor: '#f00'\r\n---\r\n" +
		"%%{init: {'theme': 'dark'}}%%\n" +
		"flowchart TB\n" +
		"  a[\"Open\"]:::new@{ row: 1, column: 1 } --> b:::loud\n" +
		"  style --> click\n" +
		"  classDef loud fill:#f00\n" +
		"  style a fill:#0f0,stroke:#333\n" +
		"  linkStyle 0 stroke:#f00\n" +
		"  click a href \"https://example.com\"\n" +
		"  class a,b loud\n" +
		"  class b bad\n" +
		"  %% a comment\n"
	out, removed, kind := view.CleanMermaid(in)
	if kind != "flowchart" {
		t.Errorf("kind %q", kind)
	}
	want := "---\nconfig:\n  grid:\n    columnGap: 40\n  layout: grid\ntitle: Checks\n---\n" +
		"flowchart TB\n" +
		"  a[\"Open\"]:::new@{ row: 1, column: 1 } --> b\n" +
		"  style --> click\n" +
		"  class b bad\n" +
		"  %% a comment"
	if out != want {
		t.Errorf("cleaned:\n%s\nwant:\n%s", out, want)
	}
	// theme, themeVariables, %%{init}%%, :::loud, classDef, style,
	// linkStyle, click and class a,b loud.
	if removed != 9 {
		t.Errorf("removed %d, want 9", removed)
	}
}

func TestCleanMermaidClassLists(t *testing.T) {
	out, removed, _ := view.CleanMermaid("erDiagram\n  TILE:::new,loud ||--o{ HUNK : cites\n  class TILE,HUNK loud,muted")
	if out != "erDiagram\n  TILE:::new ||--o{ HUNK : cites\n  class TILE,HUNK muted" || removed != 2 {
		t.Errorf("%q, removed %d", out, removed)
	}
	// In a class diagram, class declares a class; cssClass gives one.
	out, removed, _ = view.CleanMermaid("classDiagram\n  class Checker\n  cssClass \"Checker\" loud")
	if out != "classDiagram\n  class Checker" || removed != 1 {
		t.Errorf("%q, removed %d", out, removed)
	}
}

func TestCleanMermaidStatementsOnOneLine(t *testing.T) {
	// A semicolon ends a statement: styling after it is taken out as on a
	// line of its own.
	for in, want := range map[string]string{
		"flowchart LR\n  A --> B; style A fill:#000,color:#000":     "flowchart LR\n  A --> B",
		"flowchart LR\n  A --> B; style A fill:#000;":               "flowchart LR\n  A --> B;",
		"flowchart LR; A --> B; classDef loud fill:#f00; C --> D":   "flowchart LR; A --> B; C --> D",
		"flowchart LR\n  A --> B; class A,B loud,new":               "flowchart LR\n  A --> B; class A,B new",
		"flowchart LR\n  style A fill:#000; linkStyle 0 stroke:red": "flowchart LR",
	} {
		if out, removed, _ := view.CleanMermaid(in); out != want || removed == 0 {
			t.Errorf("%q: %q, removed %d", in, out, removed)
		}
	}
	// A semicolon in a quoted label, a label's brackets or an arrow's label
	// is text: nothing there is a statement.
	for _, in := range []string{
		"flowchart LR\n  A[\"a; style A fill:#000\"] --> B",
		"flowchart LR\n  A[a; style A fill:#000] --> B",
		"flowchart LR\n  A -->|a; style A fill:#000| B",
		"flowchart LR\n  A[\"#quot;quoted#quot;\"] --> B",
		"stateDiagram-v2\n  s1: says #quot;hi#quot;",
		"erDiagram\n  REVIEW ||--o{ TILE : has",
	} {
		if out, removed, _ := view.CleanMermaid(in); out != in || removed != 0 {
			t.Errorf("%q changed: %q, removed %d", in, out, removed)
		}
	}
}

func TestCleanMermaidFrontmatter(t *testing.T) {
	// Frontmatter with nothing to keep goes.
	out, removed, kind := view.CleanMermaid("---\nconfig:\n  look: handDrawn\n---\npie\n  \"a\" : 1")
	if out != "pie\n  \"a\" : 1" || removed != 1 || kind != "pie" {
		t.Errorf("%q, removed %d, kind %q", out, removed, kind)
	}
	// Frontmatter that is not YAML goes whole.
	if out, _, _ := view.CleanMermaid("---\n: : :\n---\nmindmap\n  root"); out != "mindmap\n  root" {
		t.Errorf("%q", out)
	}
	// Frontmatter that never closes: the opening line goes.
	if _, _, kind := view.CleanMermaid("---\nflowchart TB\n  a --> b"); kind != "flowchart" {
		t.Errorf("kind %q", kind)
	}
}

func TestCheckNativeMermaid(t *testing.T) {
	has := func(id string) bool { return id == "h_aaaaaaaaaaaa" }
	data := `{"caption":"How checks run","source":[{"type":"hunk","id":"h_aaaaaaaaaaaa"}],"mermaid":"flowchart TB\n  a --> b\n  style a fill:#f00"}`
	out, problem, report := view.CheckNative(view.TypeMermaid, json.RawMessage(data), has)
	if problem != "" {
		t.Fatalf("problem %q", problem)
	}
	var d view.MermaidData
	_ = json.Unmarshal(out, &d)
	if d.Mermaid != "flowchart TB\n  a --> b" || len(d.Source) != 1 || report.Total() != 1 {
		t.Errorf("%+v, fixes %d", d, report.Total())
	}
	for name, mermaid := range map[string]string{
		"empty":     "",
		"only text": "%% nothing but a comment",
		"too long":  "flowchart TB\n" + strings.Repeat("  a --> b\n", 700),
		"too many":  "flowchart TB\n" + strings.Repeat("a\n", view.MaxMermaidLines),
	} {
		raw, _ := json.Marshal(view.MermaidData{Source: []view.Anchor{}, Mermaid: mermaid})
		if _, problem, _ := view.CheckNative(view.TypeMermaid, raw, has); problem == "" {
			t.Errorf("%s: passed", name)
		}
	}
}

func TestCheckDiagramMermaid(t *testing.T) {
	var d view.ReplyDiagram
	_ = json.Unmarshal([]byte(`{"type":"mermaid","title":"Checks","caption":null,"source":[],"mermaid":"stateDiagram-v2\n  [*] --> Queued"}`), &d)
	title, data, _, problem := view.CheckDiagram(d, nil)
	if problem != "" || title != "Checks" || !strings.Contains(string(data), "stateDiagram-v2") {
		t.Errorf("title %q data %s problem %q", title, data, problem)
	}
	_ = json.Unmarshal([]byte(`{"type":"mermaid","title":"Checks","caption":null,"source":[]}`), &d)
	d.Mermaid = nil
	if _, _, _, problem := view.CheckDiagram(d, nil); problem == "" {
		t.Error("a mermaid tile without its diagram passed")
	}
}

func TestMermaidReferenceExamplesFollowTheRules(t *testing.T) {
	// Every example in the reference is one the check keeps as it is.
	blocks := strings.Split(view.MermaidReference, "```")
	examples := 0
	for i := 1; i < len(blocks); i += 2 {
		example := strings.TrimPrefix(blocks[i], "\n")
		out, removed, kind := view.CleanMermaid(example)
		if removed != 0 || kind == "" || out != strings.Trim(example, "\n") {
			t.Errorf("example %d changed (removed %d, kind %q):\n%s", examples, removed, kind, out)
		}
		examples++
	}
	if examples < 5 {
		t.Errorf("%d examples", examples)
	}
}
