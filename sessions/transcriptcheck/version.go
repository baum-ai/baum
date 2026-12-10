package transcriptcheck

import (
	"bufio"
	"encoding/json"
	"os"

	"github.com/baum-ai/baum/sessions/codextranscript"
	"github.com/baum-ai/baum/sessions/collector"
	"github.com/baum-ai/baum/sessions/opencodetranscript"
	"github.com/baum-ai/baum/sessions/vendors"
)

// versionOf is the harness version that wrote a session that did not map,
// read leniently from its main transcript so the report can still say which
// release broke: the last `version` of a Claude Code transcript, or the
// `cli_version` of a Codex rollout's first record, or the version of the
// OpenCode that wrote an OpenCode session's top-level session row. Empty when it cannot tell.
func versionOf(s collector.Session) string {
	if s.Source == vendors.OpenCode {
		return openCodeVersion(s)
	}
	if len(s.Files) == 0 || s.Files[0].Path == "" {
		return ""
	}
	path := s.Files[0].Path
	switch s.Source {
	case vendors.Codex:
		f, err := codextranscript.OpenRollout(path)
		if err != nil {
			return ""
		}
		defer func() { _ = f.Close() }()
		line, err := codextranscript.DecodeFirst(f)
		if err != nil || line.SessionMeta == nil {
			return ""
		}
		return line.SessionMeta.CLIVersion
	case vendors.ClaudeCode:
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64<<10), 64<<20)
		var version string
		for scanner.Scan() {
			var line struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(scanner.Bytes(), &line) == nil && line.Version != "" {
				version = line.Version
			}
		}
		return version
	}
	return ""
}

// openCodeVersion is the version recorded on the top-level session row of an
// OpenCode session's tree payload.
func openCodeVersion(s collector.Session) string {
	if len(s.Files) == 0 || s.Files[0].Data == nil {
		return ""
	}
	tree, err := opencodetranscript.DecodeTreePayload(s.Files[0].Data)
	if err != nil {
		return ""
	}
	return tree.Root().Version
}
