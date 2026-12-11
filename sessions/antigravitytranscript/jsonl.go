package antigravitytranscript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Known step types recorded in Antigravity's transcript_full.jsonl / transcript.jsonl.
const (
	TypeUserInput       = "USER_INPUT"
	TypePlannerResponse = "PLANNER_RESPONSE"
	TypeGeneric         = "GENERIC"
	TypeSystemMessage   = "SYSTEM_MESSAGE"
	TypeErrorMessage    = "ERROR_MESSAGE"
)

// Known step statuses.
const (
	StatusDone    = "DONE"
	StatusError   = "ERROR"
	StatusRunning = "RUNNING"
)

// ToolCall is one tool invocation inside a PLANNER_RESPONSE step.
type ToolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Step is one JSONL line from an Antigravity transcript.
type Step struct {
	StepIndex       int               `json:"step_index"`
	Source          string            `json:"source,omitempty"`
	Type            string            `json:"type"`
	Status          string            `json:"status,omitempty"`
	CreatedAt       string            `json:"created_at,omitempty"`
	Content         string            `json:"content,omitempty"`
	Thinking        string            `json:"thinking,omitempty"`
	Model           string            `json:"model,omitempty"`
	InputTokens     *int64            `json:"input_tokens,omitempty"`
	CacheReadTokens *int64            `json:"cache_read_tokens,omitempty"`
	OutputTokens    *int64            `json:"output_tokens,omitempty"`
	ToolCalls       []ToolCall        `json:"tool_calls,omitempty"`
	Error           string            `json:"error,omitempty"`
	TruncatedFields []string          `json:"truncated_fields,omitempty"`
	Media           []json.RawMessage `json:"media,omitempty"`
	// ExtraKeys records top-level JSON keys this reader does not decode,
	// for transcriptcheck.
	ExtraKeys []string `json:"extra_keys,omitempty"`
}

// knownStepKeys are the top-level JSON keys decoded into Step.
var knownStepKeys = map[string]bool{
	"step_index":        true,
	"source":            true,
	"type":              true,
	"status":            true,
	"created_at":        true,
	"content":           true,
	"thinking":          true,
	"model":             true,
	"input_tokens":      true,
	"cache_read_tokens": true,
	"output_tokens":     true,
	"tool_calls":        true,
	"error":             true,
	"truncated_fields":  true,
	"media":             true,
}

// DecodeFile reads every JSONL step from path. A torn final line (without a
// trailing newline, as written while a session runs) is ignored rather than
// failing the read.
func DecodeFile(path string) ([]Step, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Decode(f)
}

// Decode reads JSONL steps from r.
func Decode(r io.Reader) ([]Step, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var steps []Step
	lineNum := 0
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("reading transcript line %d: %w", lineNum+1, err)
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			lineNum++
			step, decErr := DecodeLine(trimmed)
			if decErr != nil {
				// A final line without a newline may be mid-write while the
				// agent is actively appending.
				if err == io.EOF && !bytes.HasSuffix(line, []byte("\n")) {
					break
				}
				return nil, fmt.Errorf("decoding transcript line %d: %w", lineNum, decErr)
			}
			steps = append(steps, step)
		}
		if err == io.EOF {
			break
		}
	}
	return steps, nil
}

// DecodeLine decodes a single JSONL line into a Step.
func DecodeLine(line []byte) (Step, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return Step{}, err
	}
	var step Step
	if err := json.Unmarshal(line, &step); err != nil {
		return Step{}, err
	}
	for k := range raw {
		if !knownStepKeys[k] {
			step.ExtraKeys = append(step.ExtraKeys, k)
		}
	}
	return step, nil
}

// ParseTimestamp parses a step's created_at timestamp, returning nil when
// empty or unreadable.
func (s Step) ParseTimestamp() *time.Time {
	if t := parseTimeString(s.CreatedAt); !t.IsZero() {
		return &t
	}
	return nil
}

// CleanUserRequest extracts the prompt inside <USER_REQUEST>...</USER_REQUEST>
// when Antigravity wrapped the user's input in metadata tags, falling back to
// the trimmed content otherwise.
func CleanUserRequest(content string) string {
	const openTag = "<USER_REQUEST>"
	const closeTag = "</USER_REQUEST>"
	if _, after, ok := strings.Cut(content, openTag); ok {
		if inner, _, ok := strings.Cut(after, closeTag); ok {
			return strings.TrimSpace(inner)
		}
		return strings.TrimSpace(after)
	}
	return strings.TrimSpace(content)
}

var (
	createdAtLine   = regexp.MustCompile(`(?m)^Created At:\s*(\S+)`)
	completedAtLine = regexp.MustCompile(`(?m)^Completed At:\s*(\S+)`)
	commandExitLine = regexp.MustCompile(`(?m)^Command exited with code (-?\d+)\.`)
	subagentIDRe    = regexp.MustCompile(`"conversationId"\s*:\s*"([A-Za-z0-9_-]+)"`)
)

// ParseToolResultTimes reads the leading "Created At:" and "Completed At:"
// timestamps Antigravity writes at the top of GENERIC tool output.
func ParseToolResultTimes(content string) (createdAt, completedAt *time.Time) {
	head := content
	if len(head) > 512 {
		head = head[:512]
	}
	if m := createdAtLine.FindStringSubmatch(head); len(m) == 2 {
		if t := parseTimeString(m[1]); !t.IsZero() {
			createdAt = &t
		}
	}
	if m := completedAtLine.FindStringSubmatch(head); len(m) == 2 {
		if t := parseTimeString(m[1]); !t.IsZero() {
			completedAt = &t
		}
	}
	return createdAt, completedAt
}

// ParseCommandExitCode reads "Command exited with code N." from a run_command
// result.
func ParseCommandExitCode(content string) (int, bool) {
	head := content
	if len(head) > 1024 {
		head = head[:1024]
	}
	m := commandExitLine.FindStringSubmatch(head)
	if len(m) != 2 {
		return 0, false
	}
	code, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return code, true
}

// ExtractSubagentID extracts the child conversationId returned by an
// invoke_subagent tool result.
func ExtractSubagentID(content string) string {
	m := subagentIDRe.FindStringSubmatch(content)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}
