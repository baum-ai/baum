package sessioncorrelate

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/baum-ai/agentsessions/codexsession"
	"github.com/baum-ai/agentsessions/codextranscript"
	"github.com/baum-ai/agentsessions/collector/model"
	"github.com/baum-ai/agentsessions/cursorsession"
	"github.com/baum-ai/agentsessions/cursortranscript"
	"github.com/baum-ai/agentsessions/session"
	"github.com/baum-ai/agentsessions/traceprocessing"
)

func TestCodexCommandInputShapesCorrelateCreatedCommits(t *testing.T) {
	program := `const r = await tools.exec_command({cmd:"git add -A && git commit -m \"fix\"",workdir:"/repo",yield_time_ms:10000});` + "\n" + `text(r.output);`
	programJSON, _ := json.Marshal(program)

	cases := []struct {
		name, call, output string
	}{
		{
			"exec_command",
			`{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"git add -A && git commit -m fix\",\"workdir\":\"/repo\"}","call_id":"c"}`,
			`{"type":"function_call_output","call_id":"c","output":"[main 3fa9b21] fix"}`,
		},
		{
			"shell_command",
			`{"type":"function_call","name":"shell_command","arguments":"{\"command\":\"git add -A && git commit -m fix\",\"workdir\":\"/repo\"}","call_id":"c"}`,
			`{"type":"function_call_output","call_id":"c","output":"[main 3fa9b21] fix"}`,
		},
		{
			"shell argv",
			`{"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"git add -A && git commit -m fix\"]}","call_id":"c"}`,
			`{"type":"function_call_output","call_id":"c","output":"[main 3fa9b21] fix"}`,
		},
		{
			"exec code mode",
			`{"type":"custom_tool_call","name":"exec","input":` + string(programJSON) + `,"call_id":"c","status":"completed"}`,
			`{"type":"custom_tool_call_output","call_id":"c","output":"[main 3fa9b21] fix"}`,
		},
	}

	profiles := []struct {
		name    string
		profile traceprocessing.MappingProfile
	}{
		{"local", traceprocessing.Local},
		{"hosted", traceprocessing.Hosted},
	}

	for _, p := range profiles {
		for _, tt := range cases {
			t.Run(p.name+"/"+tt.name, func(t *testing.T) {
				raw := strings.Join([]string{
					`{"timestamp":"2026-08-01T12:00:00Z","type":"session_meta","payload":{"id":"019f0000-0000-7000-8000-000000000001","cwd":"/repo","cli_version":"0.69.0","model_provider":"openai"}}`,
					`{"timestamp":"2026-08-01T12:00:01Z","type":"turn_context","payload":{"turn_id":"turn","cwd":"/repo","model":"gpt-5.4"}}`,
					`{"timestamp":"2026-08-01T12:00:02Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn"}}`,
					`{"timestamp":"2026-08-01T12:00:03Z","type":"event_msg","payload":{"type":"user_message","message":"commit it"}}`,
					`{"timestamp":"2026-08-01T12:00:04Z","type":"response_item","payload":` + tt.call + `}`,
					`{"timestamp":"2026-08-01T12:00:05Z","type":"response_item","payload":` + tt.output + `}`,
					`{"timestamp":"2026-08-01T12:00:06Z","type":"event_msg","payload":{"type":"exec_command_end","call_id":"c","status":"completed","exit_code":0,"stdout":"[main 3fa9b21] fix"}}`,
					`{"timestamp":"2026-08-01T12:00:07Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn"}}`,
				}, "\n") + "\n"
				const name = "rollout-2026-08-01T12-00-00-019f0000-0000-7000-8000-000000000001.jsonl"
				files := model.Files([]model.SessionFile{{Path: name, Name: name, Kind: model.KindTranscript}})
				tree, err := codextranscript.DecodeFiles(fstest.MapFS{name: {Data: []byte(raw)}}, files)
				if err != nil {
					t.Fatal(err)
				}
				graph, _, err := codexsession.BuildWith(tree, p.profile)
				if err != nil {
					t.Fatal(err)
				}
				refs := Correlate(graph, "codex").CommitRefs
				if len(refs) != 1 || refs[0].SHA != "3fa9b21" || refs[0].Role != RoleCreated {
					t.Fatalf("commit refs = %+v", refs)
				}
			})
		}
	}
}

func TestCursorWindowsDiffCorrelatesRelativeFileTouch(t *testing.T) {
	toolName := "edit_file_v2"
	input := &cursortranscript.Bubble{
		BubbleID: "u", Type: cursortranscript.BubbleTypeUser, Text: "edit file", CreatedAt: "2026-01-01T00:00:00Z",
	}
	edit := &cursortranscript.Bubble{
		BubbleID: "edit", Type: cursortranscript.BubbleTypeAssistant, CreatedAt: "2026-01-01T00:00:01Z",
		ModelInfo: &cursortranscript.ModelInfo{ModelName: "model"},
		Tool: &cursortranscript.ToolRecord{
			ToolCallID: "call-edit",
			Name:       &toolName,
			Status:     "completed",
			Params:     json.RawMessage(`{"relativeWorkspacePath":"pkg\\edit.go"}`),
		},
	}
	refs := cursortranscript.CodeBlockData{
		{
			BubbleID: "edit", DiffID: "windows", Status: "accepted",
			URI: cursortranscript.ResourceURI{FSPath: `D:\repo\pkg\edit.go`},
		},
	}
	diffs := []*cursortranscript.CodeBlockDiff{
		{
			DiffID: "windows",
			NewModelDiffWrtV0: []cursortranscript.DiffHunk{
				{
					Original: cursortranscript.DiffRange{StartLineNumber: 2, EndLineNumberExclusive: 3},
					Modified: []string{"replacement"},
				},
			},
		},
	}
	tree := &cursortranscript.Tree{
		Composer: &cursortranscript.Composer{
			Data: &cursortranscript.ComposerData{
				ComposerID: "test", Status: "completed", CreatedAt: 1767225600000,
				Headers: []cursortranscript.BubbleRef{
					{BubbleID: input.BubbleID, Type: input.Type},
					{BubbleID: edit.BubbleID, Type: edit.Type},
				},
				CodeBlocks: refs,
				WorkspaceIdentifier: &cursortranscript.WorkspaceIdentifier{
					URI: cursortranscript.ResourceURI{FSPath: `d:\repo`},
					Raw: json.RawMessage(`{"uri":{"scheme":"file","fsPath":"/repo"}}`),
				},
			},
			Bubbles: []*cursortranscript.Bubble{input, edit},
			Diffs:   diffs,
		},
	}

	for _, p := range []struct {
		name    string
		profile traceprocessing.MappingProfile
	}{
		{"local", traceprocessing.Local},
		{"hosted", traceprocessing.Hosted},
	} {
		t.Run(p.name, func(t *testing.T) {
			graph, _, err := cursorsession.BuildWith(tree, p.profile)
			if err != nil {
				t.Fatal(err)
			}
			correlated := Correlate(graph, cursorsession.Vendor)
			if len(correlated.Files) != 1 || correlated.Files[0].Path != "pkg/edit.go" || correlated.Files[0].Kind != session.TouchEdit {
				t.Fatalf("Windows diff evidence = %+v, want pkg/edit.go edit", correlated.Files)
			}
		})
	}
}
