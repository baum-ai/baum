package view_test

import (
	"encoding/json"
	"testing"

	"github.com/baum-ai/baum/tiles/view"
)

func TestNativeTypesHaveTitlesAndUseLines(t *testing.T) {
	for _, kind := range view.NativeTypes {
		if view.NativeTitles[kind] == "" || view.NativeUseWhen[kind] == "" {
			t.Errorf("%s lacks a title or a use line", kind)
		}
	}
	if len(view.NativeUseWhen) != len(view.NativeTypes) {
		t.Errorf("use lines for %d types, not %d", len(view.NativeUseWhen), len(view.NativeTypes))
	}
}

func TestCheckDiagramPath(t *testing.T) {
	has := func(id string) bool { return id == "h_aaaaaaaaaaaa" }
	var d view.ReplyDiagram
	_ = json.Unmarshal([]byte(`{"type":"path","title":"How an import is written","caption":null,"source":["h_aaaaaaaaaaaa"],
		"steps":[{"title":"Check the arrival","more":null,"tone":null},{"title":"Look up the global ID","more":"Is this version held already?","tone":null},
			{"title":"Compare with the latest","more":null,"tone":"good"},{"title":"Rewrite the document","more":null,"tone":"new"},{"title":"Save with its origin","more":null,"tone":null}],
		"exits":[{"after":3,"label":"Older or equal","why":null,"outcome":"refused, the local latest stays","tone":"bad"},
			{"after":1,"label":"Invalid input","why":null,"outcome":"error before any lock","tone":"bad"},
			{"after":9,"label":"Nowhere","why":null,"outcome":"dropped","tone":null}],
		"skips":[{"from":1,"to":2,"label":"Too short","note":null},{"from":2,"to":5,"label":"Held already","note":"returns its number"}],
		"band":{"from":2,"to":5,"label":"Under one writer lock"}}`), &d)
	_, data, report, problem := view.CheckDiagram(d, has)
	if problem != "" {
		t.Fatalf("problem %q", problem)
	}
	var path view.PathData
	_ = json.Unmarshal(data, &path)
	if len(path.Steps) != 5 || path.Steps[3].Tone != "new" || path.Steps[1].More == "" {
		t.Errorf("steps: %+v", path.Steps)
	}
	if len(path.Exits) != 2 || path.Exits[0].After != 1 || path.Exits[1].After != 3 {
		t.Errorf("exits are not the two that name a step, in step order: %+v", path.Exits)
	}
	if len(path.Skips) != 1 || path.Skips[0].To != 5 || path.Band == nil || path.Band.From != 2 {
		t.Errorf("skips %+v band %+v", path.Skips, path.Band)
	}
	if report.Counts()[view.FixNativeItem] != 2 {
		t.Errorf("fixes: %v", report.Counts())
	}
	_ = json.Unmarshal([]byte(`{"type":"path","title":"One step","caption":null,"source":[],"steps":[{"title":"Only","more":null,"tone":null}],"exits":[],"skips":[],"band":null}`), &d)
	if _, _, _, problem := view.CheckDiagram(d, has); problem == "" {
		t.Error("a path of one step passed")
	}
}

func TestCheckDiagramGraph(t *testing.T) {
	var d view.ReplyDiagram
	_ = json.Unmarshal([]byte(`{"type":"graph","title":"Life of a refused session","caption":null,"source":[],
		"nodes":[{"title":"Stopped","note":"problem on the session","tone":null},{"title":"Made again","note":null,"tone":null},{"title":"Cleared","note":null,"tone":"good"}],
		"edges":[{"from":0,"to":1,"label":"after 22 to 26 h","tone":"new","dashed":null},{"from":1,"to":0,"label":"refused again","tone":"bad","dashed":true},
			{"from":1,"to":2,"label":"accepted","tone":null,"dashed":null},{"from":1,"to":2,"label":"twice","tone":null,"dashed":null},
			{"from":2,"to":2,"label":"itself","tone":null,"dashed":null},{"from":2,"to":7,"label":"nowhere","tone":null,"dashed":null}]}`), &d)
	_, data, report, problem := view.CheckDiagram(d, nil)
	if problem != "" {
		t.Fatalf("problem %q", problem)
	}
	var graph view.GraphData
	_ = json.Unmarshal(data, &graph)
	if len(graph.Nodes) != 3 || len(graph.Edges) != 3 || !graph.Edges[1].Dashed || graph.Edges[1].To != 0 {
		t.Errorf("graph: %+v", graph)
	}
	if report.Counts()[view.FixNativeItem] != 3 {
		t.Errorf("fixes: %v", report.Counts())
	}
	_ = json.Unmarshal([]byte(`{"type":"graph","title":"A box alone","caption":null,"source":[],
		"nodes":[{"title":"A","note":null,"tone":null},{"title":"B","note":null,"tone":null},{"title":"C","note":null,"tone":null}],
		"edges":[{"from":0,"to":1,"label":null,"tone":null,"dashed":null}]}`), &d)
	if _, _, _, problem := view.CheckDiagram(d, nil); problem == "" {
		t.Error("a graph with a box no arrow touches passed")
	}
}

func TestCheckDiagramDecision(t *testing.T) {
	var d view.ReplyDiagram
	_ = json.Unmarshal([]byte(`{"type":"decision","title":"Where a chip click goes","caption":null,"source":[],"subject":"When a chip is clicked and…",
		"rows":[{"when":"it names a directory","when_note":null,"then":"Opens on GitHub","then_note":"as before","tone":"muted"},
			{"when":"otherwise","when_note":"a saved review on a wide section","then":"Column shows the file","then_note":null,"tone":"new"}]}`), &d)
	_, data, _, problem := view.CheckDiagram(d, nil)
	if problem != "" {
		t.Fatalf("problem %q", problem)
	}
	var decision view.DecisionData
	_ = json.Unmarshal(data, &decision)
	if decision.Subject == "" || len(decision.Rows) != 2 || decision.Rows[1].Tone != "new" || decision.Rows[0].ThenNote != "as before" {
		t.Errorf("decision: %+v", decision)
	}
	_ = json.Unmarshal([]byte(`{"type":"decision","title":"One row","caption":null,"source":[],"subject":null,"rows":[{"when":"always","when_note":null,"then":"Yes","then_note":null,"tone":null}]}`), &d)
	if _, _, _, problem := view.CheckDiagram(d, nil); problem == "" {
		t.Error("a decision of one row passed")
	}
}

// A sequence's messages and a path's steps share the reply's steps field.
func TestCheckDiagramSequenceSteps(t *testing.T) {
	var d view.ReplyDiagram
	_ = json.Unmarshal([]byte(`{"type":"sequence","title":"A handshake","caption":null,"source":[],"actors":["Phone","Relay"],
		"steps":[{"from":0,"to":1,"text":"dials","tone":null,"reply":null,"change":"added","was":null}]}`), &d)
	_, data, _, problem := view.CheckDiagram(d, nil)
	var sequence view.SequenceData
	_ = json.Unmarshal(data, &sequence)
	if problem != "" || len(sequence.Steps) != 1 || sequence.Steps[0].Change != "added" {
		t.Errorf("problem %q, sequence %+v", problem, sequence)
	}
}
