package agenthookdefs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// pluginVersion is the version both plugin manifests and the Claude catalog
// carry. A hook change ships as a new version, which agents update to; 1.1.0
// added the record-only events (Claude Code's notifications and every tool
// call, Codex's permission requests), and 1.2.0 Claude Code's permission
// requests, which the desktop app answers. Version 1.2.1 fixes Codex runtime
// discovery by using its compatibility manifest.
const pluginVersion = "1.2.1"

// Read the shipped files, not generated fixtures: the OSS subtree is the
// marketplace root after publication and must carry everything it references.
func TestMarketplacePluginsMatchUserWideHooks(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, agent := range []string{"claude-code", "codex"} {
		t.Run(agent, func(t *testing.T) {
			settings, _ := LookupUserWide(agent)
			plugin := filepath.Join(root, "plugins", "baum-"+agent)
			manifestPath := filepath.Join(plugin, ".codex-plugin", "plugin.json")
			if agent == "claude-code" {
				manifestPath = filepath.Join(plugin, ".claude-plugin", "plugin.json")
			}
			var manifest map[string]any
			readPluginJSON(t, manifestPath, &manifest)
			if agent == "codex" {
				// Codex 0.166 installs a portable root manifest but omits its
				// hooks at runtime. Keep the working compatibility layout.
				if _, err := os.Stat(filepath.Join(plugin, "plugin.json")); !os.IsNotExist(err) {
					t.Fatal("a portable root manifest would hide the Codex hook plugin")
				}
			}
			if manifest["name"] != "baum" || manifest["version"] != pluginVersion || manifest["hooks"] != nil {
				t.Fatalf("manifest = %#v", manifest)
			}
			expected := map[string][]map[string]any{}
			for _, p := range settings.Placements {
				handler := map[string]any{"type": "command", "command": UserDispatcher(agent, p.Event)}
				if p.Timeout != 0 {
					handler["timeout"] = float64(p.Timeout)
				}
				if p.Async {
					handler["async"] = true
				}
				group := map[string]any{"hooks": []any{handler}}
				if p.Matcher != nil {
					group["matcher"] = *p.Matcher
				}
				expected[p.HookEvent] = append(expected[p.HookEvent], group)
			}
			var hooks struct {
				Hooks map[string][]map[string]any `json:"hooks"`
			}
			readPluginJSON(t, filepath.Join(plugin, "hooks", "hooks.json"), &hooks)
			if !reflect.DeepEqual(hooks.Hooks, expected) {
				t.Fatalf("plugin hooks differ from shared event/matcher/timeout/dispatcher contract: got %#v want %#v", hooks.Hooks, expected)
			}
		})
	}
	var claude struct {
		Name    string
		Owner   map[string]any
		Plugins []struct{ Name, Source, Version string }
	}
	readPluginJSON(t, filepath.Join(root, ".claude-plugin", "marketplace.json"), &claude)
	if claude.Name != "baum" || len(claude.Owner) == 0 || len(claude.Plugins) != 1 || claude.Plugins[0].Source != "./plugins/baum-claude-code" || claude.Plugins[0].Version != pluginVersion {
		t.Fatalf("Claude catalog = %#v", claude)
	}
	var codex struct {
		Name    string
		Plugins []struct {
			Name     string
			Source   struct{ Source, Path string }
			Policy   struct{ Installation, Authentication string }
			Category string
		}
	}
	readPluginJSON(t, filepath.Join(root, ".agents", "plugins", "marketplace.json"), &codex)
	if codex.Name != "baum" || len(codex.Plugins) != 1 {
		t.Fatalf("Codex catalog = %#v", codex)
	}
	p := codex.Plugins[0]
	if p.Name != "baum" || p.Source.Source != "local" || p.Source.Path != "./plugins/baum-codex" || p.Policy.Installation != "AVAILABLE" || p.Policy.Authentication != "ON_INSTALL" || p.Category != "Productivity" {
		t.Fatalf("Codex plugin = %#v", p)
	}
}

// The OpenCode plugin is JavaScript that runs the same dispatcher for the
// OpenCode events the definitions name.
func TestOpenCodePluginMatchesUserWideHooks(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "plugins", "baum-opencode", "baum.js"))
	if err != nil {
		t.Fatal(err)
	}
	var expression string
	for _, line := range strings.Split(string(source), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), `return "if command -v baum`) {
			expression = strings.TrimPrefix(strings.TrimSpace(line), "return ")
		}
	}
	if expression == "" {
		t.Fatal("the plugin has no dispatcher")
	}
	settings, ok := LookupUserWide("opencode")
	if !ok || len(settings.Placements) == 0 {
		t.Fatal("no OpenCode definitions")
	}
	for _, p := range settings.Placements {
		// The expression is "..." + event + "..." + event + "...".
		script, err := strconv.Unquote(strings.ReplaceAll(expression, `" + event + "`, p.Event))
		if err != nil {
			t.Fatalf("dispatcher expression %s: %v", expression, err)
		}
		if got := "sh -c '" + script + "'"; got != UserDispatcher("opencode", p.Event) {
			t.Errorf("plugin runs %s, want %s", got, UserDispatcher("opencode", p.Event))
		}
		for _, name := range []string{p.Event, p.HookEvent} {
			if !strings.Contains(string(source), `"`+name+`"`) {
				t.Errorf("the plugin never names %q", name)
			}
		}
	}
}

func TestAntigravityPluginMatchesUserWideHooks(t *testing.T) {
	plugin := filepath.Join("..", "..", "plugins", "baum-antigravity")
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	readPluginJSON(t, filepath.Join(plugin, "plugin.json"), &manifest)
	if manifest.Name != "baum" || manifest.Version == "" {
		t.Fatalf("manifest = %+v", manifest)
	}
	settings, ok := LookupUserWide("antigravity")
	if !ok || len(settings.Placements) == 0 {
		t.Fatal("no Antigravity definitions")
	}
	expected := map[string][]any{}
	for _, p := range settings.Placements {
		handler := map[string]any{"type": "command", "command": UserDispatcher("antigravity", p.Event)}
		if p.Timeout != 0 {
			handler["timeout"] = float64(p.Timeout)
		}
		if p.Matcher != nil {
			expected[p.HookEvent] = append(expected[p.HookEvent], map[string]any{
				"matcher": *p.Matcher,
				"hooks":   []any{handler},
			})
		} else {
			expected[p.HookEvent] = append(expected[p.HookEvent], handler)
		}
	}
	var hooks map[string]map[string][]any
	readPluginJSON(t, filepath.Join(plugin, "hooks.json"), &hooks)
	if !reflect.DeepEqual(hooks["baum"], expected) {
		t.Fatalf("Antigravity plugin hooks differ from contract: got %#v want %#v", hooks["baum"], expected)
	}
}

func readPluginJSON(t *testing.T, path string, target any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, target); err != nil {
		t.Fatal(err)
	}
}
