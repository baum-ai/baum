package generate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/anthropic"
	"github.com/baum-ai/baum/agent/anthropic/anthropictest"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/generate/generatetest"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/reviewv2"
)

const anthropicTestKey = "sk-ant-api03-generate-test-KEY-abcdef"

// messagesCall is one request the stub Messages API received.
type messagesCall struct {
	key       string
	maxTokens int
	prompt    string
	schema    string
	// last holds the blocks of the last user message.
	last []struct {
		Type    string `json:"type"`
		IsError bool   `json:"is_error"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	turns int
}

func (c messagesCall) v2Stage() string {
	switch {
	case strings.Contains(c.schema, `"change_kind"`):
		return "map"
	case strings.Contains(c.schema, `"propose"`):
		return "section-sec-changes"
	case strings.Contains(c.schema, `"reached_by"`):
		return "context"
	case strings.Contains(c.schema, `"risk_why"`):
		return "overview"
	default:
		return "tile-other"
	}
}

// messagesStub is a Messages API whose answers a test scripts per call.
func messagesStub(t *testing.T, answer func(n int, call messagesCall) string) (*httptest.Server, func() []messagesCall) {
	var mu sync.Mutex
	var calls []messagesCall
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Tools     []struct {
				Name        string          `json:"name"`
				InputSchema json.RawMessage `json:"input_schema"`
			} `json:"tools"`
			Messages []struct {
				Role    string            `json:"role"`
				Content []json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || len(body.Messages) == 0 {
			t.Errorf("request: %v", err)
			return
		}
		call := messagesCall{key: r.Header.Get("x-api-key"), maxTokens: body.MaxTokens, turns: len(body.Messages)}
		for _, tool := range body.Tools {
			if tool.Name == "StructuredOutput" {
				call.schema = string(tool.InputSchema)
			}
		}
		var first struct{ Text string }
		_ = json.Unmarshal(body.Messages[0].Content[0], &first)
		call.prompt = first.Text
		for _, block := range body.Messages[len(body.Messages)-1].Content {
			var b = struct {
				Type    string `json:"type"`
				IsError bool   `json:"is_error"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}{}
			_ = json.Unmarshal(block, &b)
			call.last = append(call.last, b)
		}
		mu.Lock()
		n := len(calls)
		calls = append(calls, call)
		mu.Unlock()
		answered := answer(n, call)
		if strings.HasPrefix(answered, "HTTP ") {
			// "HTTP <status> <body>" answers with an error status.
			var status int
			var body string
			_, _ = fmt.Sscanf(answered, "HTTP %d", &status)
			body = answered[strings.Index(answered[5:], " ")+6:]
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		if err := anthropictest.WriteMessage(w, answered); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server, func() []messagesCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]messagesCall(nil), calls...)
	}
}

func messagesReply(n int, stop, usage string, blocks ...string) string {
	return fmt.Sprintf(`{"id":"msg_%d","type":"message","role":"assistant","model":"claude-opus-5-5","content":[%s],"stop_reason":%q,"usage":%s}`, n, strings.Join(blocks, ","), stop, usage)
}

func toolCall(id, name string, input any) string {
	encoded, _ := json.Marshal(map[string]any{"type": "tool_use", "id": id, "name": name, "input": input})
	return string(encoded)
}

// The usage of the three calls of a run with one repair: the first reads,
// the second submits a document the validator rejects, the third (the repair)
// submits a valid one.
const (
	readUsage   = `{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":2000,"cache_creation":{"ephemeral_5m_input_tokens":2000,"ephemeral_1h_input_tokens":0}}`
	submitUsage = `{"input_tokens":200,"output_tokens":500,"cache_read_input_tokens":2000,"cache_creation_input_tokens":0}`
	repairUsage = `{"input_tokens":1000,"output_tokens":400,"cache_read_input_tokens":0,"cache_creation_input_tokens":1500,"cache_creation":{"ephemeral_5m_input_tokens":1500,"ephemeral_1h_input_tokens":0}}`
)

// reviewScript answers a v2 review with tool calls on the map, a rejected map
// and a repaired one, then valid replies for the section, context and overview.
// repair, when set, answers the map's repair calls instead.
func reviewScript(t *testing.T, bundleFile string, repair func(n int, call messagesCall) string) func(int, messagesCall) string {
	return func(n int, call messagesCall) string {
		stage := call.v2Stage()
		replyFor := func(stage string) string {
			dir := filepath.Dir(bundleFile)
			encoded, err := generatetest.V2Reply(agent.Request{Directory: dir, Stage: stage})
			if err != nil {
				t.Fatal(err)
			}
			return string(encoded)
		}
		isRepair := strings.Contains(call.prompt, "This is validation repair")
		if stage != "map" {
			reply := replyFor(stage)
			if stage == "overview" {
				reply = strings.Replace(reply, "Adds notes, settings and a renamed guide.", "The change reads "+assembletest.PlantedSecret+" from the settings.", 1)
			}
			return messagesReply(n, "tool_use", smallRepairUsage, toolCall(fmt.Sprintf("toolu_%d", n), "StructuredOutput", json.RawMessage(reply)))
		}
		switch {
		case !isRepair && call.turns == 1:
			raw, err := os.ReadFile(bundleFile)
			if err != nil {
				t.Fatal(err)
			}
			var b struct {
				Diff []struct{ Path, Change, Patch string }
			}
			_ = json.Unmarshal(raw, &b)
			path := ""
			for _, hunk := range b.Diff {
				if hunk.Patch != "" && hunk.Change != "deleted" && path == "" {
					path = hunk.Path
				}
			}
			return messagesReply(n, "tool_use", readUsage,
				toolCall("toolu_read", "Read", map[string]any{"file_path": "head/" + path}),
				toolCall("toolu_glob", "Glob", map[string]any{"pattern": "**", "path": "head"}),
				toolCall("toolu_grep", "Grep", map[string]any{"pattern": ".", "path": "head"}),
				toolCall("toolu_escape", "Read", map[string]any{"file_path": "../" + filepath.Base(os.TempDir())}))
		case !isRepair:
			if len(call.last) != 4 {
				t.Errorf("tool results = %+v", call.last)
			}
			for i, result := range call.last {
				// The fourth call tried to leave the run directory.
				if result.Type != "tool_result" || result.IsError != (i == 3) || len(result.Content) == 0 {
					t.Errorf("tool result %d = %+v", i, result)
				}
			}
			// A schema-valid map referencing an unknown hunk: passes tool schema, rejected by checkMap.
			var bad map[string]any
			if err := json.Unmarshal([]byte(replyFor("map")), &bad); err != nil {
				t.Fatal(err)
			}
			secs := bad["sections"].([]any)
			secs[0].(map[string]any)["hunks"] = []string{"h_deadbeef0000"}
			badJSON, _ := json.Marshal(bad)
			return messagesReply(n, "tool_use", submitUsage, toolCall("toolu_submit", "StructuredOutput", json.RawMessage(badJSON)))
		case repair != nil:
			return repair(n, call)
		default:
			return messagesReply(n, "tool_use", repairUsage, toolCall("toolu_repair", "StructuredOutput", json.RawMessage(replyFor("map"))))
		}
	}
}

func anthropicOptions(t *testing.T, f *fixture, server *httptest.Server) generate.Options {
	options := f.options(t)
	options.Backend = &anthropic.Backend{APIKey: anthropicTestKey, BaseURL: server.URL}
	options.BackendVersion = ""
	options.Model = anthropic.DefaultModel
	options.Budgets = agent.Budgets{WallClock: time.Minute, MaxCalls: 25, MaxTokens: 100000, MaxProviderAttempts: 1, MaxRepairAttempts: 2}
	return options
}

func TestAnthropicBackendGeneratesARepairedRedactedDocument(t *testing.T) {
	f := newFixture(t)
	f.repo.Dirty(t)
	bundleFile := filepath.Join(t.TempDir(), "bundle.json")
	server, calls := messagesStub(t, reviewScript(t, bundleFile, nil))
	options := anthropicOptions(t, f, server)
	options.BundleOut = bundleFile
	options.DiagnosticsOut = filepath.Join(t.TempDir(), "diagnostics.json")
	result, err := generate.Run(context.Background(), options)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, f.progress.String())
	}
	got := calls()
	if len(got) != 6 || got[0].key != anthropicTestKey {
		t.Fatalf("%d calls", len(got))
	}
	if !strings.Contains(got[2].prompt, "is not a hunk of this pull request") || !strings.Contains(got[2].prompt, "The host found:") {
		t.Errorf("the repair prompt lacks the findings: %.400s", got[2].prompt)
	}

	if _, err := reviewv2.Read(result.Document); err != nil {
		t.Errorf("the stored document is invalid: %v", err)
	}
	if strings.Contains(string(result.Document), assembletest.PlantedSecret) || !strings.Contains(string(result.Document), "The change reads") {
		t.Errorf("the free text was not masked in place")
	}
	var document struct {
		Review struct {
			Generator struct{ Model, PromptVersion string } `json:"generator"`
		} `json:"review"`
	}
	if err := json.Unmarshal(result.Document, &document); err != nil || document.Review.Generator.Model != "claude-opus-5-5" {
		t.Errorf("generator = %+v %v", document.Review.Generator, err)
	}
	if result.Metadata.Backend != "anthropic" || result.Metadata.Model != "claude-opus-5-5" || result.Metadata.Calls != 6 {
		t.Errorf("metadata = %+v", result.Metadata)
	}

	outcome := result.Outcome
	if outcome.ValidationRepairs != 1 || outcome.Calls != 6 || outcome.Tokens != 3100+700+2900+60 {
		t.Errorf("repairs %d calls %d tokens %d", outcome.ValidationRepairs, outcome.Calls, outcome.Tokens)
	}
	a := outcome.Accounting
	if a == nil || len(a.Attempts) != 6 || a.Usage.Unreported || a.Usage.CacheRead != 2000 || a.Usage.CacheCreate != 3500 || a.Usage.Input != 2230 || a.Usage.Output != 1030 {
		t.Fatalf("accounting = %+v", a)
	}
	// Recorded cost: each call at Claude Opus 5.5's rates (input 4, output
	// 20, cache read 0.2, 5-minute cache write 5 USD per million tokens).
	cost, reason := pricing.Embedded().AccountingCost(a)
	want := (1000*4 + 100*20 + 2000*5 + 200*4 + 500*20 + 2000*0.2 + 1000*4 + 400*20 + 1500*5 + 3*(10*4+10*20)) / 1e6
	if cost == nil || math.Abs(*cost-want) > 1e-9 {
		t.Errorf("cost = %v (%s), want %v", cost, reason, want)
	}

	for name, text := range map[string]string{"progress": f.progress.String(), "document": string(result.Document)} {
		if strings.Contains(text, anthropicTestKey) {
			t.Errorf("the key is in the %s", name)
		}
	}
	diagnostics, err := os.ReadFile(options.DiagnosticsOut)
	if err != nil || strings.Contains(string(diagnostics), anthropicTestKey) || strings.Contains(string(diagnostics), assembletest.PlantedSecret) {
		t.Errorf("diagnostics: %v", err)
	}
	for _, want := range []string{`"tool": "Glob"`, `"tool": "Grep"`, `"status": "invalid_path"`, `"kind": "document"`} {
		if !strings.Contains(string(diagnostics), want) {
			t.Errorf("diagnostics lack %s", want)
		}
	}
	f.requireClean(t)
}

func TestAnthropicBudgetsSpanRepairs(t *testing.T) {
	t.Run("calls", func(t *testing.T) {
		f := newFixture(t)
		f.repo.Dirty(t)
		bundleFile := filepath.Join(t.TempDir(), "bundle.json")
		// The repair reads first, so it needs two calls; the map's share (20% of 15 = 3) has one left.
		server, calls := messagesStub(t, reviewScript(t, bundleFile, func(n int, _ messagesCall) string {
			return messagesReply(n, "tool_use", smallRepairUsage, toolCall("toolu_r", "Read", map[string]any{"file_path": "bundle.json"}))
		}))
		options := anthropicOptions(t, f, server)
		options.BundleOut = bundleFile
		options.Budgets.MaxCalls = 15
		result, err := generate.Run(context.Background(), options)
		if generate.CategoryOf(err) != generate.CategoryBudget || !strings.Contains(err.Error(), agent.GenerationBudgetExceededReason("model calls")) {
			t.Fatalf("err = %v", err)
		}
		if len(calls()) != 3 || result.Outcome.Calls != 3 || result.Document != nil {
			t.Errorf("%d calls, outcome %d", len(calls()), result.Outcome.Calls)
		}
	})
	t.Run("tokens", func(t *testing.T) {
		f := newFixture(t)
		f.repo.Dirty(t)
		bundleFile := filepath.Join(t.TempDir(), "bundle.json")
		server, calls := messagesStub(t, reviewScript(t, bundleFile, nil))
		options := anthropicOptions(t, f, server)
		options.BundleOut = bundleFile
		// The map's share is 20% of 25000 = 5000: the first pass charges 3800
		// tokens, leaving the repair 1200; its response charges 2900.
		options.Budgets.MaxTokens = 25000
		result, err := generate.Run(context.Background(), options)
		if generate.CategoryOf(err) != generate.CategoryBudget || !strings.Contains(err.Error(), agent.GenerationBudgetExceededReason("tokens")) {
			t.Fatalf("err = %v", err)
		}
		got := calls()
		if len(got) != 3 || got[2].maxTokens != 1200 || result.Outcome.Tokens != 6700 {
			t.Errorf("calls %d, repair max_tokens %d, tokens %d", len(got), got[len(got)-1].maxTokens, result.Outcome.Tokens)
		}
		// What the run spent is still accounted, for its cost.
		if a := result.Outcome.Accounting; a == nil || len(a.Attempts) != 3 || a.Usage.Unreported {
			t.Errorf("accounting = %+v", a)
		}
	})
	t.Run("wall clock", func(t *testing.T) {
		f := newFixture(t)
		f.repo.Dirty(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}))
		t.Cleanup(server.Close)
		options := anthropicOptions(t, f, server)
		options.Budgets.WallClock = 300 * time.Millisecond
		_, err := generate.Run(context.Background(), options)
		if generate.CategoryOf(err) != generate.CategoryBudget || !strings.Contains(err.Error(), "wall_clock") {
			t.Fatalf("err = %v", err)
		}
	})
}

const smallRepairUsage = `{"input_tokens":10,"output_tokens":10}`

// A failure no retry can change is attempted once, though the run allows
// three provider attempts, and fails naming the provider's rejection.
func TestAnthropicRejectionsAreNotRetried(t *testing.T) {
	for status, answer := range map[string]string{
		"authentication_error":    `HTTP 401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`,
		"invalid_request":         `HTTP 400 {"type":"error","error":{"type":"invalid_request_error","message":"model: unknown"}}`,
		"refusal":                 messagesReply(0, "refusal", smallRepairUsage),
		"context_window_exceeded": messagesReply(0, "model_context_window_exceeded", smallRepairUsage),
	} {
		t.Run(status, func(t *testing.T) {
			f := newFixture(t)
			f.repo.Dirty(t)
			server, calls := messagesStub(t, func(int, messagesCall) string { return answer })
			options := anthropicOptions(t, f, server)
			options.Budgets.MaxProviderAttempts = 3
			result, err := generate.Run(context.Background(), options)
			if generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), agent.ProviderRejectedReason(status)) {
				t.Fatalf("err = %v", err)
			}
			if len(calls()) != 1 || result.Outcome.ProviderAttempts != 1 {
				t.Errorf("%d requests, %d provider attempts", len(calls()), result.Outcome.ProviderAttempts)
			}
		})
	}
}
