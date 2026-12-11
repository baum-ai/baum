// Package transcriptcheck reads agent transcripts with baum's own readers and
// mappers, as the desktop app reads them, and reports what they could not
// read: a transcript that fails to decode or map, a record of a type the
// reader does not know, and, for the scripted session the agent matrix runs,
// a field baum depends on that came out empty. It is how a change to the
// transcript format of Claude Code, Codex, Cursor or OpenCode is noticed before people
// run into it. See the sessions README.
package transcriptcheck

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/baum-ai/baum/sessions"
	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/session"
	"github.com/baum-ai/baum/sessions/traceprocessing"
	"github.com/baum-ai/baum/sessions/vendors"
)

// Marker is what the scripted session's shell command prints, and Prompt the
// scripted session's only prompt: one tool call and a one-word reply, so a
// run costs a few thousand tokens of the cheapest model.
const (
	Marker = "baum-transcript-check"
	Prompt = "Run the shell command `echo " + Marker + "` once. Then reply with only the word done."
)

// Options selects what is checked beyond the reading itself.
type Options struct {
	// Scripted checks every session as a run of Prompt, whose graph must have
	// each row and field the desktop app shows. Without it only reading is
	// checked, since an ordinary session may lack any of them.
	Scripted bool

	// ToolMayBeRefused accepts a shell tool call whose result is an error, as
	// the call a sandbox that cannot start refuses: the transcript still
	// records the call and its result. Any other result must print Marker.
	ToolMayBeRefused bool
}

// Result is the check of one source's sessions. It holds no transcript
// content and no paths: record types, field names, versions and counts.
type Result struct {
	Source   vendors.Slug   `json:"source"`
	Sessions int            `json:"sessions"`
	Versions map[string]int `json:"versions"`
	// Problems fail the check, each with the sessions it was found in.
	Problems []Problem `json:"problems,omitempty"`
	// UnreadFields are the top-level fields of transcript records the reader
	// does not decode, with the number of records carrying each. A new one
	// is worth a look but is not a failure: most are fields baum has no use
	// for.
	UnreadFields map[string]int `json:"unread_fields,omitempty"`
}

// Problem is one thing the readers could not do, found in Sessions sessions
// written by the harness Versions.
type Problem struct {
	Text     string   `json:"text"`
	Sessions int      `json:"sessions"`
	Versions []string `json:"versions"`
}

// Failed reports whether any session had a problem.
func (r Result) Failed() bool { return len(r.Problems) > 0 }

// unknownPrefixes are the discard reasons each mapper gives a record of a
// type its reader does not know. Such a record is left out rather than
// failing the session, so without this check nobody would notice it.
var unknownPrefixes = map[vendors.Slug]string{
	vendors.ClaudeCode:  "unrecognised type/",
	vendors.Codex:       "unknown/",
	vendors.Antigravity: "unknown/",
}

// knownOpenCodeContext are the OpenCode message types that carry no model
// call and that the mapper leaves out on purpose (opencodesession names them:
// notices, idle markers, compaction summaries, shell commands the person ran,
// agent and model switches). Any other type it discards as context/<type> is
// new to baum.
var knownOpenCodeContext = map[string]bool{
	"system": true, "idle": true, "compaction": true, "shell": true,
	"agent": true, "model": true, "fork_notice": true,
}

// Check reads and maps each session of one source with the readers the
// desktop app uses (sessions.Inspect) and reports what went wrong.
func Check(source vendors.Slug, list []collector.Session, opts Options) Result {
	result := Result{Source: source, Sessions: len(list), Versions: map[string]int{}, UnreadFields: map[string]int{}}
	type found struct {
		sessions int
		versions map[string]bool
	}
	problems := map[string]*found{}
	for _, s := range list {
		version, texts := checkSession(s, opts, result.UnreadFields)
		if version == "" {
			version = "unknown"
		}
		result.Versions[version]++
		for _, text := range slices.Compact(slices.Sorted(slices.Values(texts))) {
			p := problems[text]
			if p == nil {
				p = &found{versions: map[string]bool{}}
				problems[text] = p
			}
			p.sessions++
			p.versions[version] = true
		}
	}
	for text, p := range problems {
		result.Problems = append(result.Problems, Problem{Text: text, Sessions: p.sessions, Versions: slices.Sorted(maps.Keys(p.versions))})
	}
	slices.SortFunc(result.Problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), strings.Compare(a.Text, b.Text))
	})
	if len(result.UnreadFields) == 0 {
		result.UnreadFields = nil
	}
	return result
}

// checkSession returns the harness version that wrote s and its problems,
// and adds the fields its records carry that the reader skips to unread.
func checkSession(s collector.Session, opts Options, unread map[string]int) (string, []string) {
	if len(s.Files) == 0 {
		if len(s.Warnings) > 0 {
			return "", []string{redact(s.Warnings[0], s)}
		}
		return "", []string{"the session has no transcript"}
	}
	// A warning is something discovery could not do, such as finding a
	// Codex session's child rollouts; it fails the check even when what
	// was found reads.
	var warnings []string
	for _, w := range s.Warnings {
		warnings = append(warnings, redact(w, s))
	}
	inspection, err := sessions.Inspect(s)
	if err != nil {
		return versionOf(s), append(warnings, "does not map: "+redact(err.Error(), s))
	}

	var version string
	var discarded map[string]int
	switch {
	case inspection.Claude != nil:
		version = latest(inspection.Claude.Transcript.Versions)
		discarded = inspection.Claude.Lines.Discarded
		addCounts(unread, inspection.Claude.Transcript.UnreadKeys)
	case inspection.Codex != nil:
		version = latest(inspection.Codex.Transcript.CLIVersions)
		discarded = inspection.Codex.Records.Discarded
		addCounts(unread, inspection.Codex.Transcript.UnreadKeys)
	case inspection.Cursor != nil:
		discarded = inspection.Cursor.Bubbles.Discarded
	case inspection.OpenCode != nil:
		version = openCodeVersion(s)
		discarded = inspection.OpenCode.Messages.Discarded
	case inspection.Antigravity != nil:
		discarded = inspection.Antigravity.Steps.Discarded
		addCounts(unread, inspection.Antigravity.UnreadKeys)
	}

	problems := warnings
	if prefix, ok := unknownPrefixes[s.Source]; ok {
		for _, reason := range traceprocessing.SortedDiscardReasons(discarded) {
			if strings.HasPrefix(reason, prefix) {
				problems = append(problems, "a record of unknown type was left out: "+reason)
			}
		}
	}
	if s.Source == vendors.OpenCode {
		for _, reason := range traceprocessing.SortedDiscardReasons(discarded) {
			if kind, ok := strings.CutPrefix(reason, "context/"); ok && !knownOpenCodeContext[kind] {
				problems = append(problems, "a message of unknown type was left out: "+reason)
			}
		}
	}
	if err := session.Validate(inspection.Graph); err != nil {
		problems = append(problems, "the mapped session is not valid: "+redact(err.Error(), s))
	}
	if opts.Scripted {
		problems = append(problems, scriptedProblems(inspection.Graph, opts)...)
	}
	return version, problems
}

func latest(v traceprocessing.Versions) string {
	if v.Max == "unknown" {
		return ""
	}
	return v.Max
}

func addCounts(into, from map[string]int) {
	for key, n := range from {
		into[key] += n
	}
}

// redact takes the session's paths and the home directory out of an error,
// so a report names no project.
func redact(text string, s collector.Session) string {
	var paths []string
	for _, f := range s.Files {
		if f.Path != "" {
			paths = append(paths, f.Path, filepath.Dir(f.Path))
		}
	}
	if s.Path != "" {
		paths = append(paths, s.Path)
	}
	// Longest first, so a file is replaced before its directory.
	slices.SortFunc(paths, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, p := range paths {
		text = strings.ReplaceAll(text, p, "<transcript>")
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		text = strings.ReplaceAll(text, home, "~")
	}
	return text
}
