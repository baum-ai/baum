// Command transcriptcheck reads Claude Code, Codex, Cursor and OpenCode sessions with
// baum's own readers and reports what they could not read: transcripts that
// do not decode or map, records of unknown types and, with -scripted, fields
// the scripted session of the agent matrix must have. It prints counts,
// versions, record types and field names, never transcript content or paths,
// and exits 1 when it found a problem. See sessions/README.md.
//
//	go run ./cmd/transcriptcheck -claude ~/.claude -codex ~/.codex -since 336h
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/transcriptcheck"
	"github.com/baum-ai/baum/sessions/vendors"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet("transcriptcheck", flag.ContinueOnError)
	claude := flags.String("claude", "", "a Claude Code transcript, project directory, projects directory or ~/.claude")
	codex := flags.String("codex", "", "a Codex rollout or Codex home (~/.codex)")
	cursor := flags.String("cursor", "", "a Cursor store (state.vscdb)")
	opencode := flags.String("opencode", "", "an OpenCode store (opencode.db) or OpenCode's data directory")
	antigravity := flags.String("antigravity", "", "an Antigravity app data directory (~/.gemini/antigravity, ~/.gemini/antigravity-cli) or ~/.gemini")
	since := flags.Duration("since", 0, "only sessions modified within this long (0: all)")
	scripted := flags.Bool("scripted", false, "check each session as a run of the agent matrix's scripted prompt")
	asJSON := flags.Bool("json", false, "print the results as JSON")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *claude == "" && *codex == "" && *cursor == "" && *opencode == "" && *antigravity == "" {
		fmt.Fprintln(os.Stderr, "transcriptcheck: name at least one of -claude, -codex, -cursor, -opencode and -antigravity")
		return 2
	}
	var after time.Time
	if *since > 0 {
		after = time.Now().Add(-*since)
	}
	opts := transcriptcheck.Options{Scripted: *scripted}

	var results []transcriptcheck.Result
	for _, source := range []struct {
		slug vendors.Slug
		path string
		find func(string, time.Time) ([]collector.Session, error)
	}{
		{vendors.ClaudeCode, *claude, transcriptcheck.ClaudeSessions},
		{vendors.Codex, *codex, transcriptcheck.CodexSessions},
		{vendors.Cursor, *cursor, transcriptcheck.CursorSessions},
		{vendors.OpenCode, *opencode, transcriptcheck.OpenCodeSessions},
		{vendors.Antigravity, *antigravity, transcriptcheck.AntigravitySessions},
	} {
		if source.path == "" {
			continue
		}
		list, err := source.find(source.path, after)
		if err != nil {
			fmt.Fprintf(os.Stderr, "transcriptcheck: listing %s sessions: %v\n", source.slug, err)
			return 2
		}
		results = append(results, transcriptcheck.Check(source.slug, list, opts))
	}

	if *asJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(results)
	} else {
		_ = transcriptcheck.Write(os.Stdout, results)
	}
	if transcriptcheck.Failed(results) {
		return 1
	}
	return 0
}
