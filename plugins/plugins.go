// Package plugins carries the agent plugins this source tree publishes, so a
// baum build knows which plugin version it shipped with: the manifests of the
// Claude Code and Codex marketplace plugins, and the OpenCode plugin itself,
// which baum installs as a file.
package plugins

import (
	_ "embed"
	"encoding/json"
	"regexp"
)

//go:embed baum-claude-code/.claude-plugin/plugin.json
var claudeCode []byte

//go:embed baum-codex/.codex-plugin/plugin.json
var codex []byte

// OpenCode is baum's OpenCode plugin, the file `baum hooks install --user`
// writes into OpenCode's plugins folder.
//
//go:embed baum-opencode/baum.js
var OpenCode []byte

// AntigravityManifest and AntigravityHooks are baum's Antigravity plugin
// files, written into ~/.gemini/config/plugins/baum by
// `baum hooks install --user --agent antigravity`.
//
//go:embed baum-antigravity/plugin.json
var AntigravityManifest []byte

//go:embed baum-antigravity/hooks.json
var AntigravityHooks []byte

// openCodeVersion is the first line of an OpenCode plugin file baum wrote.
var openCodeVersion = regexp.MustCompile(`\A// baum-opencode-plugin (\d+\.\d+\.\d+)\r?\n`)

// OpenCodeVersion is the version of an OpenCode plugin file, from its first
// line, or "" when it is not one baum wrote.
func OpenCodeVersion(file []byte) string {
	if m := openCodeVersion.FindSubmatch(file); m != nil {
		return string(m[1])
	}
	return ""
}

// Version is the plugin version this build shipped for agent ("claude-code",
// "codex", "opencode" or "antigravity"), or "" for any other agent. The marketplace has at
// least this version; it may have a newer one.
func Version(agent string) string {
	if agent == "opencode" {
		return OpenCodeVersion(OpenCode)
	}
	manifest := map[string][]byte{"claude-code": claudeCode, "codex": codex, "antigravity": AntigravityManifest}[agent]
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(manifest, &m) != nil {
		return ""
	}
	return m.Version
}
