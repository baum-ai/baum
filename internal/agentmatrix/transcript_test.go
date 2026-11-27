package agentmatrix

import (
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/transcriptcheck"
	"github.com/baum-ai/baum/sessions/vendors"
)

// The cheapest models of each provider, as decision capture picks them
// (decisionlog.DefaultDecisionModel); AGENT_MATRIX_CLAUDE_MODEL and
// AGENT_MATRIX_CODEX_MODEL override them. Claude Code's haiku alias follows
// the newest Haiku.
const (
	liveClaudeModel = "haiku"
	liveCodexModel  = "gpt-6-luna"
)

// checkTranscript runs one real session of the release, the scripted prompt
// of transcriptcheck on the cheapest model, and reads the transcript it
// leaves with baum's own readers: it fails when the transcript does not map,
// has a record of a type the reader does not know, or lacks a field the
// desktop app shows. It is the only check that calls a model, so it runs
// only in a live run (run.sh --live, which sets BAUM_MATRIX_LIVE), and is
// skipped without the agent's credential.
func (m *matrix) checkTranscript() {
	if os.Getenv("BAUM_MATRIX_LIVE") == "" {
		m.t.Skip("calls a model: run.sh --live runs it")
	}
	h := m.newHome()
	// newHome points Claude Code at an address that refuses connections, so
	// that no other check reaches a model; this one has to.
	env := h.env[:0:0]
	for _, kv := range h.env {
		if !strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") {
			env = append(env, kv)
		}
	}
	h.env = env
	work := filepath.Join(h.dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		m.t.Fatal(err)
	}

	var source vendors.Slug
	var store, secret string
	var find func(string, time.Time) ([]collector.Session, error)
	// failed records a command that failed, without the credential an agent
	// may quote in its error.
	failed := func(what string, err error, out string) {
		m.record("transcript", "fail", "%s: %v: %s", what, err, oneLine(strings.ReplaceAll(out, secret, "<credential>")))
	}
	switch m.agent {
	case "claude-code":
		source, store, find = vendors.ClaudeCode, filepath.Join(h.dir, ".claude"), transcriptcheck.ClaudeSessions
		key, token := os.Getenv("ANTHROPIC_API_KEY"), os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
		if key == "" && token == "" {
			m.record("transcript", "skip", "set ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN to run a session")
			return
		}
		if key != "" {
			secret, h.env = key, append(h.env, "ANTHROPIC_API_KEY="+key)
		} else {
			secret, h.env = token, append(h.env, "CLAUDE_CODE_OAUTH_TOKEN="+token)
		}
		model := cmp.Or(os.Getenv("AGENT_MATRIX_CLAUDE_MODEL"), liveClaudeModel)
		out, _, err := h.run(work, 5*time.Minute, "", m.bin, "-p", transcriptcheck.Prompt,
			"--model", model, "--allowedTools", "Bash(echo:*)", "--max-turns", "4")
		if err != nil {
			failed("the scripted session did not finish", err, out)
			return
		}
	default:
		source, store, find = vendors.Codex, filepath.Join(h.dir, ".codex"), transcriptcheck.CodexSessions
		secret = cmp.Or(os.Getenv("OPENAI_API_KEY"), os.Getenv("CODEX_API_KEY"))
		if secret == "" {
			m.record("transcript", "skip", "set OPENAI_API_KEY to run a session")
			return
		}
		if out, _, err := h.run(work, time.Minute, secret, m.bin, "login", "--with-api-key"); err != nil {
			failed("codex login --with-api-key", err, out)
			return
		}
		model := cmp.Or(os.Getenv("AGENT_MATRIX_CODEX_MODEL"), liveCodexModel)
		// The run is a fixed echo in a throwaway home, so it needs no write
		// access: Codex writes its own session files outside the sandbox. The
		// sandbox needs user namespaces that CI runners and containers often
		// refuse, so the echo may be refused, which the check accepts.
		out, _, err := h.run(work, 5*time.Minute, "", m.bin, "exec", "--skip-git-repo-check",
			"--sandbox", "read-only", "--model", model, transcriptcheck.Prompt)
		if err != nil {
			failed("the scripted session did not finish", err, out)
			return
		}
	}

	list, err := find(store, time.Time{})
	if err != nil {
		m.record("transcript", "fail", "listing the session: %v", err)
		return
	}
	if len(list) != 1 {
		m.record("transcript", "fail", "the scripted session left %d transcripts, want 1", len(list))
		return
	}
	result := transcriptcheck.Check(source, list, transcriptcheck.Options{Scripted: true, ToolMayBeRefused: m.agent != "claude-code"})
	var report bytes.Buffer
	_ = transcriptcheck.Write(&report, []transcriptcheck.Result{result})
	m.t.Log("\n" + report.String())
	var version string
	for v := range result.Versions {
		version = v
	}
	if result.Failed() {
		problems := make([]string, len(result.Problems))
		for i, p := range result.Problems {
			problems[i] = p.Text
		}
		m.record("transcript", "fail", "transcript written by %s: %s", version, strings.Join(problems, "; "))
		return
	}
	m.record("transcript", "pass", "transcript written by %s read and mapped with every required field; %d top-level fields skipped",
		version, len(result.UnreadFields))
}
