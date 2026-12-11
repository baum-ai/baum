package sessions

import (
	"errors"
	"fmt"

	"github.com/baum-ai/baum/sessions/antigravitysession"
	"github.com/baum-ai/baum/sessions/antigravitytranscript"
	"github.com/baum-ai/baum/sessions/claudesession"
	"github.com/baum-ai/baum/sessions/claudetranscript"
	"github.com/baum-ai/baum/sessions/codexsession"
	"github.com/baum-ai/baum/sessions/codextranscript"
	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/collector/model"
	"github.com/baum-ai/baum/sessions/cursorsession"
	"github.com/baum-ai/baum/sessions/cursortranscript"
	"github.com/baum-ai/baum/sessions/opencodesession"
	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/session"
	"github.com/baum-ai/baum/sessions/vendors"
)

// Inspection is what Map makes of a session, with the mapper's whole report:
// how every transcript line or record was accounted for, and the shape of the
// transcript. Exactly one of the reports is set, for the session's source.
type Inspection struct {
	Graph       *session.Graph
	Notes       []string
	Claude      *claudesession.Report
	Codex       *codexsession.Report
	Cursor      *cursorsession.Report
	OpenCode    *opencodesession.Report
	Antigravity *antigravitysession.Report
}

// Inspect reads and maps s as Map does, and fails as Map does, but decodes
// every file whole, surveys the transcript's shape and caches nothing. The
// transcript schema check (transcriptcheck) reads sessions through it.
func Inspect(s collector.Session) (Inspection, error) {
	return inspectWith(s, nil, true)
}

// inspectWith reads and maps the session's files, through t when it is set;
// survey asks Claude's mapper for the transcript's shape, which Map does not
// read.
func inspectWith(s collector.Session, t *tailCache, survey bool) (Inspection, error) {
	switch s.Source {
	case vendors.ClaudeCode:
		var tree *claudetranscript.Tree
		var err error
		if t != nil {
			tree, err = claudetranscript.DecodeLocalFilesWith(model.Files(s.Files), t.claude)
		} else {
			tree, err = claudetranscript.DecodeLocalFiles(model.Files(s.Files))
		}
		if err != nil {
			return Inspection{}, fmt.Errorf("reading Claude Code transcripts: %w", err)
		}
		graph, report, err := claudesession.BuildWith(tree, claudesession.BuildOptions{Survey: survey})
		if err != nil {
			return Inspection{}, fmt.Errorf("mapping Claude Code session: %w", err)
		}
		if !report.Lines.Balanced() {
			return Inspection{}, fmt.Errorf("%w: %d of %d transcript lines", ErrUnbalanced, report.Lines.Accounted(), report.Lines.Total)
		}
		return Inspection{Graph: graph, Notes: report.Notes, Claude: report}, nil
	case vendors.Codex:
		var tree *codextranscript.Tree
		var err error
		if t != nil {
			tree, err = codextranscript.DecodeFilesWith(model.Files(s.Files), t.codex)
		} else {
			tree, err = codextranscript.DecodeLocalFiles(model.Files(s.Files))
		}
		if err != nil {
			return Inspection{}, fmt.Errorf("reading Codex rollouts: %w", err)
		}
		graph, report, err := codexsession.Build(tree)
		if err != nil {
			return Inspection{}, fmt.Errorf("mapping Codex session: %w", err)
		}
		switch {
		case !report.Records.Balanced():
			return Inspection{}, fmt.Errorf("%w: %d of %d rollout records", ErrUnbalanced, report.Records.Accounted(), report.Records.Total)
		case report.UnsupportedTurns > 0:
			return Inspection{}, fmt.Errorf("%w: %d unsupported turns", ErrUnbalanced, report.UnsupportedTurns)
		}
		return Inspection{Graph: graph, Notes: report.Notes, Codex: report}, nil
	case vendors.Cursor:
		if len(s.Files) == 0 || s.Files[0].Data == nil {
			return Inspection{}, errors.New("the Cursor session carries no composer tree")
		}
		tree, err := cursortranscript.DecodeTreePayload(s.Files[0].Data)
		if err != nil {
			return Inspection{}, fmt.Errorf("reading Cursor tree: %w", err)
		}
		graph, report, err := cursorsession.Build(tree)
		if err != nil {
			return Inspection{}, fmt.Errorf("mapping Cursor session: %w", err)
		}
		if !report.Bubbles.Balanced() {
			return Inspection{}, fmt.Errorf("%w: %d of %d Cursor bubbles", ErrUnbalanced, report.Bubbles.Accounted(), report.Bubbles.Total)
		}
		return Inspection{Graph: graph, Notes: report.Notes, Cursor: report}, nil
	case vendors.OpenCode:
		if len(s.Files) == 0 || s.Files[0].Data == nil {
			return Inspection{}, errors.New("the OpenCode session carries no session tree")
		}
		tree, err := opencodetranscript.DecodeTreePayload(s.Files[0].Data)
		if err != nil {
			return Inspection{}, fmt.Errorf("reading OpenCode tree: %w", err)
		}
		graph, report, err := opencodesession.Build(tree)
		if err != nil {
			return Inspection{}, fmt.Errorf("mapping OpenCode session: %w", err)
		}
		if !report.Messages.Balanced() {
			return Inspection{}, fmt.Errorf("%w: %d of %d OpenCode messages", ErrUnbalanced, report.Messages.Accounted(), report.Messages.Total)
		}
		return Inspection{Graph: graph, Notes: report.Notes, OpenCode: report}, nil
	case vendors.Antigravity:
		if len(s.Files) == 0 || s.Files[0].Data == nil {
			return Inspection{}, errors.New("the Antigravity session carries no session tree")
		}
		tree, err := antigravitytranscript.DecodeTreePayload(s.Files[0].Data)
		if err != nil {
			return Inspection{}, fmt.Errorf("reading Antigravity tree: %w", err)
		}
		graph, report, err := antigravitysession.Build(tree)
		if err != nil {
			return Inspection{}, fmt.Errorf("mapping Antigravity session: %w", err)
		}
		if !report.Steps.Balanced() {
			return Inspection{}, fmt.Errorf("%w: %d of %d Antigravity steps", ErrUnbalanced, report.Steps.Accounted(), report.Steps.Total)
		}
		return Inspection{Graph: graph, Notes: report.Notes, Antigravity: report}, nil
	default:
		return Inspection{}, fmt.Errorf("no mapper for %q sessions", s.Source)
	}
}
