package view

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MermaidReference is the Mermaid a model needs to write a mermaid tile:
// the grid layout, the kinds and their syntax, what breaks a diagram and
// the app's rules. The review's tile prompt and add_tile's instructions
// both carry it; the app's tests draw every example in it.
//
//go:embed mermaid-reference.md
var MermaidReference string

// MermaidClasses are the classes a Mermaid diagram's nodes may carry: the
// Tones the app styles, each in its colours for light and dark.
var MermaidClasses = []string{"new", "good", "bad", "muted", "missing"}

var (
	// A node's classes written after it: A:::new, or A:::new,bad in an
	// entity relationship diagram.
	mermaidClassSuffix = regexp.MustCompile(`:::([A-Za-z0-9_-]+(?:,[A-Za-z0-9_-]+)*)`)
	// A statement that gives nodes classes: class A,B new (flowcharts, state
	// and entity relationship diagrams), or cssClass "A,B" new (class
	// diagrams).
	mermaidClassLine = regexp.MustCompile(`^(class|cssClass)\s+("[^"]*"|\S+(?:,\s*\S+)*)\s+([A-Za-z0-9_-]+(?:,[A-Za-z0-9_-]+)*)\s*;?$`)
	// Statements that set styling or behaviour the app keeps its own, each
	// in the form only that statement has, so a node that happens to be
	// called style or click is kept: classDef and style set CSS properties
	// (a colon), linkStyle names a link or default, and click, link and
	// callback name a URL or a function.
	mermaidStyling = []*regexp.Regexp{
		regexp.MustCompile(`^classDef\s+\S+\s+.*:`),
		regexp.MustCompile(`^style\s+\S+\s+.*:`),
		regexp.MustCompile(`^linkStyle\s+(default|\d)`),
		regexp.MustCompile(`^(click|link|callback)\s+\S+\s+(href\b|call\b|callback\b|")`),
	}
)

// The kinds whose `class` statement gives nodes classes; in a class
// diagram it declares a class.
var mermaidClassStatement = []string{"flowchart", "graph", "stateDiagram", "stateDiagram-v2", "erDiagram"}

// styling reports whether a statement sets styling or behaviour.
func styling(statement string) bool {
	return slices.ContainsFunc(mermaidStyling, func(re *regexp.Regexp) bool { return re.MatchString(statement) })
}

// keepClasses is the classes of a comma-separated list that are
// MermaidClasses, and how many it dropped.
func keepClasses(list string) (string, int) {
	var kept []string
	dropped := 0
	for name := range strings.SplitSeq(list, ",") {
		if slices.Contains(MermaidClasses, name) {
			kept = append(kept, name)
		} else {
			dropped++
		}
	}
	return strings.Join(kept, ","), dropped
}

// CleanMermaid makes a Mermaid diagram one the app draws in its own theme:
// line endings made \n and blank edges trimmed; frontmatter kept to the
// diagram's title and its config's layout and grid (the shape), dropping
// a theme, colours, fonts and anything else; %%{init}%% directives and
// statements that style nodes or links or make them clickable taken out,
// whether on a line of their own or after a semicolon; and a
// class other than MermaidClasses taken off its node. It returns the
// diagram, how many things it took out, and the diagram's kind (the first
// word of its first statement), "" when it has none.
func CleanMermaid(source string) (out string, removed int, kind string) {
	text := strings.Trim(strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n"), "\n")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	var front []string
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		end := slices.IndexFunc(lines[1:], func(line string) bool { return strings.TrimSpace(line) == "---" })
		if end < 0 {
			// Frontmatter that never closes: Mermaid reads the whole diagram
			// as YAML. Drop the opening line and let the check say what is
			// left.
			lines = lines[1:]
			removed++
		} else {
			kept, dropped := mermaidFrontmatter(strings.Join(lines[1:end+1], "\n"))
			removed += dropped
			if kept != "" {
				front = []string{"---", kept, "---"}
			}
			lines = lines[end+2:]
		}
	}
	body := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "%%{") {
			removed++
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "%%") {
			body = append(body, line)
			continue
		}
		// A line may hold several statements, each ended by a semicolon:
		// each is cleaned as a line of its own would be.
		var kept []string
		dropped := false
		for _, statement := range mermaidStatements(line, kind) {
			if kind == "" && strings.TrimSpace(statement) != "" {
				kind = strings.Fields(statement)[0]
			}
			out, gone := cleanStatement(statement, kind)
			removed += gone
			if out == nil {
				dropped = true
				continue
			}
			kept = append(kept, *out)
		}
		if dropped && strings.TrimSpace(strings.Join(kept, "")) == "" {
			continue
		}
		body = append(body, strings.Join(kept, ";"))
	}
	out = strings.Trim(strings.Join(append(front, body...), "\n"), "\n")
	return out, removed, kind
}

// cleanStatement cleans one statement of a diagram of the kind given: nil
// when it styles the diagram or gives only classes the app does not style,
// else the statement with those classes taken off. It counts what it took
// out.
func cleanStatement(statement, kind string) (*string, int) {
	trimmed := strings.TrimSpace(statement)
	if styling(trimmed) {
		return nil, 1
	}
	removed := 0
	if match := mermaidClassLine.FindStringSubmatch(trimmed); match != nil &&
		(match[1] == "cssClass" || slices.Contains(mermaidClassStatement, kind)) {
		kept, dropped := keepClasses(match[3])
		removed += dropped
		if kept == "" {
			return nil, removed
		}
		if dropped > 0 {
			indent := statement[:len(statement)-len(strings.TrimLeft(statement, " \t"))]
			statement = indent + match[1] + " " + match[2] + " " + kept
		}
	}
	statement = mermaidClassSuffix.ReplaceAllStringFunc(statement, func(suffix string) string {
		kept, dropped := keepClasses(suffix[3:])
		removed += dropped
		if kept == "" {
			return ""
		}
		return ":::" + kept
	})
	return &statement, removed
}

// mermaidStatements splits a line at the semicolons that end statements:
// those outside a quoted string, a label's brackets or, in a flowchart, an
// arrow's |label|. Joined with ";" again, the parts are the line.
func mermaidStatements(line, kind string) []string {
	pipes := kind == "" || kind == "flowchart" || kind == "graph"
	var parts []string
	depth, start := 0, 0
	quoted, piped := false, false
	for at, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '|' && pipes:
			piped = !piped
		case piped:
		case r == '[' || r == '(':
			depth++
		case (r == ']' || r == ')') && depth > 0:
			depth--
		case r == ';' && depth == 0:
			parts = append(parts, line[start:at])
			start = at + 1
		}
	}
	return append(parts, line[start:])
}

// mermaidFrontmatter keeps a frontmatter's title and its config's layout
// and grid, as YAML without the --- lines ("" when nothing is kept), and
// counts what it dropped. Frontmatter that is not a YAML mapping is dropped
// whole.
func mermaidFrontmatter(text string) (string, int) {
	var in map[string]any
	if err := yaml.Unmarshal([]byte(text), &in); err != nil || in == nil {
		return "", 1
	}
	out := map[string]any{}
	dropped := 0
	for key, value := range in {
		switch key {
		case "title":
			if title, ok := value.(string); ok {
				out["title"] = title
				continue
			}
			dropped++
		case "config":
			config, ok := value.(map[string]any)
			if !ok {
				dropped++
				continue
			}
			kept := map[string]any{}
			for name, setting := range config {
				if name == "layout" || name == "grid" {
					kept[name] = setting
				} else {
					dropped++
				}
			}
			if len(kept) > 0 {
				out["config"] = kept
			}
		default:
			dropped++
		}
	}
	switch {
	case len(out) == 0:
		return "", dropped
	case dropped == 0:
		// Nothing to take out: the model's frontmatter as it wrote it.
		return strings.Trim(text, "\n"), 0
	}
	var encoded strings.Builder
	encoder := yaml.NewEncoder(&encoded)
	encoder.SetIndent(2)
	if encoder.Encode(out) != nil || encoder.Close() != nil {
		return "", dropped + 1
	}
	return strings.TrimRight(encoded.String(), "\n"), dropped
}

// mermaid checks a Mermaid diagram: it is cleaned (CleanMermaid; each
// thing taken out is counted), and fails when nothing is left to draw or it
// is past MaxMermaid characters or MaxMermaidLines lines, which no cut can
// mend without breaking its syntax. Whether Mermaid can draw it is for the
// app to say.
func (n *nativeCheck) mermaid(raw json.RawMessage) any {
	var d MermaidData
	if !n.decode(raw, &d) {
		return nil
	}
	d.Caption = n.text(d.Caption, MaxCaption, false, "its caption")
	d.Source = n.anchors(d.Source)
	out, removed, kind := CleanMermaid(d.Mermaid)
	for range removed {
		n.report.fix(FixNativeItem, "a Mermaid line set its own styling, theme or clicks, or a class not one of "+strings.Join(MermaidClasses, ", "))
	}
	switch {
	case kind == "":
		n.fail("its mermaid has no diagram")
	case utf8.RuneCountInString(out) > MaxMermaid:
		n.fail("its mermaid has %d characters, not at most %d", utf8.RuneCountInString(out), MaxMermaid)
	case strings.Count(out, "\n")+1 > MaxMermaidLines:
		n.fail("its mermaid has %d lines, not at most %d", strings.Count(out, "\n")+1, MaxMermaidLines)
	}
	d.Mermaid = out
	return d
}
