package orchestrate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/tiles/library"
)

func TestRegistry(t *testing.T) {
	r := NewRegistry(library.All())
	names := r.names()
	want := []string{"path", "graph", "mermaid", "decision", "sequence", "table", "columns", "flow", "code", "schema_change", "api_change"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("types: %v", names)
	}
	for _, name := range want[:8] {
		if typ, _ := r.Get(name); typ.Title == "" || typ.UseWhen == "" || len(typ.Schema) == 0 {
			t.Errorf("%s lacks a title, a use line or a schema: %+v", name, typ)
		}
	}
	flow, _ := r.Get("flow")
	if flow.Dedicated || flow.Host || flow.Fill(agent.ReviewV2Prompt{Natives: map[string]string{"flow": "F"}}) != "F" {
		t.Errorf("flow: %+v", flow)
	}
	code, _ := r.Get("code")
	if !code.Host || code.Fill(agent.ReviewV2Prompt{}) != "" {
		t.Errorf("code: %+v", code)
	}
	schema, ok := r.Get("schema_change")
	if !ok || !schema.Dedicated || schema.Entry == nil || schema.Fill(agent.ReviewV2Prompt{}) == "" || len(schema.Schema) == 0 {
		t.Errorf("schema_change: %+v", schema)
	}
	offer := r.Offer()
	if !strings.Contains(offer, "- `flow` (Flow, inline): ") || !strings.Contains(offer, "(dedicated)") && !strings.Contains(offer, ", dedicated)") {
		t.Errorf("offer: %s", offer)
	}
	for _, kind := range r.types {
		var s jsonschema.Schema
		if err := json.Unmarshal(kind.Schema, &s); err != nil {
			t.Errorf("%s schema: %v", kind.Name, err)
			continue
		}
		if _, err := s.Resolve(nil); err != nil {
			t.Errorf("%s schema does not resolve: %v", kind.Name, err)
		}
	}
	// A saved type that takes a native name is left out.
	clash := library.All()[0]
	clash.Definition.Name = "flow"
	if got := NewRegistry([]library.Entry{clash}).names(); len(got) != 9 {
		t.Errorf("a clashing saved type was offered: %v", got)
	}
}

func validates(t *testing.T, name string, schema []byte, reply string) {
	t.Helper()
	var s jsonschema.Schema
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatalf("%s does not resolve: %v", name, err)
	}
	var value any
	if err := json.Unmarshal([]byte(reply), &value); err != nil {
		t.Fatalf("%s reply: %v", name, err)
	}
	if err := resolved.Validate(value); err != nil {
		t.Errorf("%s rejects its sample: %v", name, err)
	}
}

func TestReplySchemas(t *testing.T) {
	types := NewRegistry(nil).names()
	validates(t, "map", MapSchema(types), mapReplyJSON)
	// The sample body has every block type (prose, points with a detail, a
	// tile and a note); a proposal carries its id.
	validates(t, "section", SectionSchema(types), sectionReplyJSON(`[]`))
	validates(t, "section with a proposal", SectionSchema(types), strings.Replace(sectionReplyJSON(`[]`), `"propose":null`,
		`"propose":{"id":"tl_more_cases","type":"table","shows":"The cases.","cites":[],"focus":null}`, 1))
	validates(t, "context", ContextSchema(), contextReplyJSON)
	validates(t, "overview", OverviewSchema(), overviewReplyJSON)
	r := NewRegistry(nil)
	flow, _ := r.Get("flow")
	validates(t, "flow", flow.Schema, flowReply)
	table, _ := r.Get("table")
	validates(t, "table", table.Schema, tableReply)
	for name, reply := range map[string]string{
		"path": `{"type":"path","title":"How an import is written","caption":null,"source":[],
			"steps":[{"title":"Check the arrival","more":null,"tone":null},{"title":"Save with its origin","more":"Version and origin together.","tone":"new"}],
			"exits":[{"after":1,"label":"Invalid input","why":null,"outcome":"error before any lock","tone":"bad"}],
			"skips":[],"band":{"from":1,"to":2,"label":"Under one writer lock"}}`,
		"graph": `{"type":"graph","title":"Life of a refused session","caption":null,"source":[],
			"nodes":[{"title":"Stopped","note":null,"tone":null},{"title":"Made again","note":"one new record sent","tone":null}],
			"edges":[{"from":0,"to":1,"label":"after 22 to 26 h","tone":"new","dashed":null},{"from":1,"to":0,"label":null,"tone":"bad","dashed":true}]}`,
		"decision": `{"type":"decision","title":"Where a chip click goes","caption":null,"source":[],"subject":null,
			"rows":[{"when":"it names a directory","when_note":null,"then":"Opens on GitHub","then_note":null,"tone":"muted"},
				{"when":"otherwise","when_note":null,"then":"Column shows the file","then_note":"whole file at the head","tone":"new"}]}`,
	} {
		typ, _ := r.Get(name)
		validates(t, name, typ.Schema, reply)
	}
	// Every object is closed and requires every property, as a strict
	// structured output needs.
	for name, schema := range map[string][]byte{"map": MapSchema(types), "section": SectionSchema(types), "context": ContextSchema(), "overview": OverviewSchema()} {
		var walk func(any)
		walk = func(v any) {
			switch v := v.(type) {
			case map[string]any:
				if props, ok := v["properties"].(map[string]any); ok {
					required, _ := v["required"].([]any)
					if v["additionalProperties"] != false || len(required) != len(props) {
						t.Errorf("%s: an object is not closed or does not require every property: %v", name, v["required"])
					}
				}
				for _, item := range v {
					walk(item)
				}
			case []any:
				for _, item := range v {
					walk(item)
				}
			}
		}
		var value any
		_ = json.Unmarshal(schema, &value)
		walk(value)
	}
}

func TestMapChecks(t *testing.T) {
	f := newFacts(testBundle(), nil)
	r := NewRegistry(nil)
	p, findings := checkMap([]byte(mapReplyJSON), f, r, false)
	if findings != "" {
		t.Fatalf("a valid map: %s", findings)
	}
	if len(p.Sections) != 3 || p.Sections[2].Level != nil || len(p.Tiles) != 3 || p.Hunks["tl_backoff"][0] != hunkA {
		t.Fatalf("plan: %+v", p)
	}
	bad := strings.NewReplacer(`"kind":"mechanical"`, `"kind":"logical"`, `"level":null`, `"level":null`,
		`"owner":"sec_api"`, `"owner":"sec_nope"`, `"title":"Retry failed jobs"`, `"title":"Retry, and requeue"`).Replace(mapReplyJSON)
	_, findings = checkMap([]byte(bad), f, r, false)
	for _, want := range []string{"/sections/2/level", "/tiles/2/owner", "sections[0] (sec_retry).title"} {
		if !strings.Contains(findings, want) {
			t.Errorf("findings lack %s:\n%s", want, findings)
		}
	}
	missing := strings.Replace(mapReplyJSON, `"hunks":["`+hunkD+`"]`, `"hunks":[]`, 1)
	if _, findings = checkMap([]byte(missing), f, r, false); !strings.Contains(findings, hunkD) {
		t.Errorf("an uncovered hunk is not reported: %s", findings)
	}
}

// In a review of several pull requests the map must still put every open
// hunk in a section, but a done member's hunks (Refs.Context) may stay out,
// and its text may name the members by number, and no other pull request.
func TestMapChecksOfAGroup(t *testing.T) {
	f := newFacts(testBundle(), nil)
	f.members = map[int]bool{12: true, 14: true}
	f.refs.Context = map[string]bool{hunkD: true}
	r := NewRegistry(nil)
	withoutD := strings.Replace(mapReplyJSON, `"hunks":["`+hunkD+`"]`, `"hunks":[]`, 1)
	if _, findings := checkMap([]byte(withoutD), f, r, false); strings.Contains(findings, hunkD) {
		t.Errorf("a done member's hunk must stay out: %s", findings)
	}
	withoutC := strings.Replace(mapReplyJSON, `"hunks":["`+hunkC+`"]`, `"hunks":[]`, 1)
	if _, findings := checkMap([]byte(withoutC), f, r, false); !strings.Contains(findings, hunkC) {
		t.Errorf("an open hunk left out is not reported: %s", findings)
	}
	named := strings.Replace(mapReplyJSON, "Failed jobs retry with a growing wait.", "#12 retries failed jobs before #14 merges.", 1)
	if _, findings := checkMap([]byte(named), f, r, false); strings.Contains(findings, "by number") {
		t.Errorf("naming the members is refused: %s", findings)
	}
	other := strings.Replace(mapReplyJSON, "Failed jobs retry with a growing wait.", "Failed jobs retry as #99 asked.", 1)
	if _, findings := checkMap([]byte(other), f, r, false); !strings.Contains(findings, "by number") {
		t.Errorf("naming another pull request is let through: %s", findings)
	}
}
