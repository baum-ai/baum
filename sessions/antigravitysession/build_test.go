package antigravitysession

import (
	"encoding/json"
	"testing"

	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/session"
)

func i64(v int64) *int64 { return &v }

func TestBuildFullTreeWithSubagent(t *testing.T) {
	tree := &antigravitytranscript.Tree{
		Sessions: []*antigravitytranscript.Session{
			{
				ID:         "root-1",
				Title:      "Add Antigravity support",
				WorkingDir: "/repo",
				Steps: []antigravitytranscript.Step{
					{
						StepIndex: 0, Source: "USER_EXPLICIT", Type: antigravitytranscript.TypeUserInput,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:00Z",
						Content: "<USER_REQUEST>\nImplement Antigravity support\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>",
					},
					{
						StepIndex: 1, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:01Z",
						Model: "gemini-4-neon-high", InputTokens: i64(1200), CacheReadTokens: i64(8000), OutputTokens: i64(300),
						ToolCalls: []antigravitytranscript.ToolCall{
							{Name: "read_file", Args: json.RawMessage(`{"Path":"/repo/main.go"}`)},
							{Name: "edit_file", Args: json.RawMessage(`{"Path":"/repo/main.go","Target":"a","Replacement":"b"}`)},
							{Name: "run_command", Args: json.RawMessage(`{"CommandLine":"git commit -m feat"}`)},
							{Name: "invoke_subagent", Args: json.RawMessage(`{"TypeName":"research","Role":"Auditor","Prompt":"audit"}`)},
						},
					},
					{
						StepIndex: 2, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:02Z",
						Content: "Created At: 2026-12-11T16:00:02Z\nCompleted At: 2026-12-11T16:00:03Z\npackage main",
					},
					{
						StepIndex: 3, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:03Z",
						Content: "Created At: 2026-12-11T16:00:03Z\nCompleted At: 2026-12-11T16:00:04Z\nEdited",
					},
					{
						StepIndex: 4, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:04Z",
						Content: "Created At: 2026-12-11T16:00:04Z\nCompleted At: 2026-12-11T16:00:06Z\nCommand exited with code 0.\n[main abc1234] feat",
					},
					{
						StepIndex: 5, Source: "MODEL", Type: antigravitytranscript.TypeGeneric,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:05Z",
						Content: "Created At: 2026-12-11T16:00:05Z\nCompleted At: 2026-12-11T16:00:06Z\nCreated the following subagent:\n{\"conversationId\": \"child-1\"}",
					},
					{
						StepIndex: 6, Source: "SYSTEM", Type: antigravitytranscript.TypeSystemMessage,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:07Z",
						Content: "notice",
					},
					{
						StepIndex: 7, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:08Z",
						Model: "gemini-4-neon-high", InputTokens: i64(500), CacheReadTokens: i64(9000), OutputTokens: i64(100),
						Content: "Done!",
					},
				},
			},
			{
				ID:         "child-1",
				ParentID:   "root-1",
				AgentName:  "research",
				WorkingDir: "/repo",
				Steps: []antigravitytranscript.Step{
					{
						StepIndex: 0, Source: "USER_EXPLICIT", Type: antigravitytranscript.TypeUserInput,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:06Z",
						Content: "audit",
					},
					{
						StepIndex: 1, Source: "MODEL", Type: antigravitytranscript.TypePlannerResponse,
						Status: antigravitytranscript.StatusDone, CreatedAt: "2026-12-11T16:00:07Z",
						Model: "gemini-4-neon-high", InputTokens: i64(200), CacheReadTokens: i64(0), OutputTokens: i64(50),
						Content: "Audit complete.",
					},
				},
			},
		},
	}

	graph, report, err := Build(tree)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Steps.Balanced() {
		t.Fatalf("report unbalanced: %+v", report.Steps)
	}
	if err := session.Validate(graph); err != nil {
		t.Fatalf("graph invalid: %v", err)
	}
	if len(graph.Sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(graph.Sessions))
	}
	if graph.Sessions[1].ParentSessionID == nil || *graph.Sessions[1].ParentSessionID != graph.Sessions[0].ID {
		t.Fatalf("child parent = %v", graph.Sessions[1].ParentSessionID)
	}
	if graph.Sessions[1].SpawnedByToolUseID == nil || *graph.Sessions[1].SpawnedByToolUseID == "" {
		t.Fatal("child missing SpawnedByToolUseID")
	}
	if graph.UserInputs[0].Text != "Implement Antigravity support" {
		t.Fatalf("prompt = %q", graph.UserInputs[0].Text)
	}
	if got := graph.ModelInvocations[0].TotalTokens; got != 9500 {
		t.Fatalf("TotalTokens = %d, want 9500", got)
	}
	if len(graph.ToolUses) != 4 || len(graph.ToolResults) != 4 {
		t.Fatalf("tools = %d, results = %d", len(graph.ToolUses), len(graph.ToolResults))
	}
	if graph.ToolUses[2].Verb != session.VerbExecute || graph.ToolUses[2].Status != session.StatusOK {
		t.Fatalf("run_command tool = %+v", graph.ToolUses[2])
	}
	if len(graph.FileTouches) != 2 {
		t.Fatalf("file touches = %d, want 2", len(graph.FileTouches))
	}
}

func TestBuildCommandNonZeroExitMarksError(t *testing.T) {
	tree := &antigravitytranscript.Tree{
		Sessions: []*antigravitytranscript.Session{
			{
				ID:         "conv-err",
				WorkingDir: "/repo",
				Steps: []antigravitytranscript.Step{
					{StepIndex: 0, Type: antigravitytranscript.TypeUserInput, Content: "commit"},
					{
						StepIndex: 1, Type: antigravitytranscript.TypePlannerResponse,
						ToolCalls: []antigravitytranscript.ToolCall{
							{Name: "run_command", Args: json.RawMessage(`{"CommandLine":"git commit -m nope"}`)},
						},
					},
					{
						StepIndex: 2, Type: antigravitytranscript.TypeGeneric,
						Status:  antigravitytranscript.StatusDone,
						Content: "Created At: 2026-12-11T16:00:01Z\nCompleted At: 2026-12-11T16:00:02Z\nCommand exited with code 1.\nnothing to commit",
					},
					{StepIndex: 3, Type: "FUTURE_STEP_TYPE", Status: antigravitytranscript.StatusDone, ExtraKeys: []string{"future_field"}},
				},
			},
		},
	}

	graph, report, err := Build(tree)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Steps.Balanced() {
		t.Fatalf("unbalanced: %+v", report.Steps)
	}
	if graph.ToolUses[0].Status != session.StatusError || graph.ToolResults[0].Status != session.StatusError {
		t.Fatalf("expected error status for non-zero exit: use=%s result=%s", graph.ToolUses[0].Status, graph.ToolResults[0].Status)
	}
	if report.Steps.Discarded["unknown/future_step_type"] != 1 {
		t.Fatalf("discarded = %+v", report.Steps.Discarded)
	}
	if report.UnreadKeys["future_field"] != 1 {
		t.Fatalf("unread keys = %+v, want future_field=1", report.UnreadKeys)
	}
}
