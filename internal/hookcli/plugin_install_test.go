//go:build !windows

package hookcli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/plugins"
)

func stubPluginAgent(t *testing.T, dir, agent string) string {
	t.Helper()
	binary := "claude"
	// Codex has no update command: it updates by adding the plugin again.
	update := "echo 1.2.0 > '%s'"
	empty := "[]"
	installed := `[{"id":"baum@baum","scope":"user","version":"1.0.0","enabled":true}]`
	if agent == "codex" {
		binary = "codex"
		update = "exit 2"
		empty = `{"installed":[],"available":[]}`
		installed = `{"installed":[{"pluginId":"baum@baum","installed":true,"enabled":true,"version":"1.0.0"}],"available":[]}`
	}
	state := filepath.Join(t.TempDir(), "installed")
	log := state + ".log"
	// An update records the newer version the list then reports.
	installed = strings.Replace(installed, "1.0.0", `'"$(if [ -s '`+state+`' ]; then cat '`+state+`'; else echo 1.0.0; fi)"'`, 1)
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\ncase \"$1 $2\" in\n'plugin marketplace') printf '%s\\n' '{\"marketplaces\":[{\"name\":\"baum\"}]}' ;;\n'plugin list') if [ -f '" + state + "' ]; then printf '%s\\n' '" + installed + "'; else printf '%s\\n' '" + empty + "'; fi ;;\n'plugin install') : > '" + state + "' ;;\n'plugin add') if [ -f '" + state + "' ]; then echo 1.2.0 > '" + state + "'; else : > '" + state + "'; fi ;;\n'plugin update') " + strings.ReplaceAll(update, "%s", state) + " ;;\n'plugin uninstall'|'plugin remove') rm -f '" + state + "' ;;\n*) exit 2 ;;\nesac\n"
	writeExecutable(t, filepath.Join(dir, binary), script)
	return log
}

func TestHooksCommandsUseNativeMarketplaceAndReportTrustSeparately(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+systemBinaryPath)
	log := stubPluginAgent(t, bin, "claude-code")
	writeAgentSettings(t, home, ".claude/settings.json", `{"custom":"keep"}`)
	if _, _, err := runCLI(t, "hooks", "install", "--user", "--agent", "claude-code", "--agent", "unknown"); err == nil {
		t.Fatal("accepted unknown agent")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("validation changed an earlier agent")
	}
	stdout, _, err := runCLI(t, "hooks", "install", "--user", "--agent", "claude-code")
	if err != nil || !strings.Contains(stdout, "Connected Claude Code") || strings.Contains(stdout, "/hooks") {
		t.Fatalf("install=%v %s", err, stdout)
	}
	if got := readHookTestFile(t, filepath.Join(home, ".claude", "settings.json")); got != `{"custom":"keep"}` {
		t.Fatalf("edited user hook settings: %s", got)
	}
	stdout, _, err = runCLI(t, "hooks", "status", "--user", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var body struct{ Agents []userHooksStatus }
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Agents[0].Installed || !body.Agents[0].Enabled || body.Agents[0].Plugin != "baum@baum" {
		t.Fatalf("status=%+v", body)
	}
	// The stub reports 1.0.0, older than the plugin this build shipped.
	if got := body.Agents[0]; got.Latest != plugins.Version("claude-code") || !got.UpdateAvailable {
		t.Fatalf("status=%+v, want an update to %s", got, plugins.Version("claude-code"))
	}
	if _, _, err := runCLI(t, "hooks", "uninstall", "--user", "--agent", "claude-code"); err != nil {
		t.Fatal(err)
	}
	calls := readHookTestFile(t, log)
	for _, want := range []string{"plugin marketplace add baum-ai/baum", "plugin install baum@baum --scope user", "plugin uninstall baum@baum --scope user"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in %s", want, calls)
		}
	}
}

func TestHooksUpdateBringsInstalledPluginsToTheLatestVersion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// The default home, which the messages do not name.
	t.Setenv("CODEX_HOME", "")
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+systemBinaryPath)
	log := stubPluginAgent(t, bin, "claude-code")
	codexLog := stubPluginAgent(t, bin, "codex")
	if _, _, err := runCLI(t, "hooks", "update", "--user"); err == nil || !strings.Contains(err.Error(), "hooks install --user") {
		t.Fatalf("update without a plugin=%v", err)
	}
	if _, _, err := runCLI(t, "hooks", "install", "--user", "--agent", "claude-code"); err != nil {
		t.Fatal(err)
	}
	// Without --agent only the agent with the plugin updates; Codex has none.
	stdout, _, err := runCLI(t, "hooks", "update", "--user")
	if err != nil || strings.TrimSpace(stdout) != "Updated baum@baum for Claude Code from 1.0.0 to 1.2.0. Restart running Claude Code sessions to use the new hooks." {
		t.Fatalf("update=%v %q", err, stdout)
	}
	stdout, _, err = runCLI(t, "hooks", "update", "--user", "--agent", "claude-code")
	if err != nil || !strings.Contains(stdout, "already the latest version (1.2.0)") {
		t.Fatalf("second update=%v %q", err, stdout)
	}
	if _, _, err := runCLI(t, "hooks", "update", "--user", "--agent", "codex"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("updated a Codex without the plugin: %v", err)
	}
	if _, _, err := runCLI(t, "hooks", "install", "--user", "--agent", "codex"); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runCLI(t, "hooks", "update", "--user", "--agent", "codex")
	if err != nil || !strings.Contains(stdout, "Updated baum@baum for Codex from 1.0.0 to 1.2.0") || !strings.Contains(stdout, "/hooks in Codex") {
		t.Fatalf("codex update=%v %q", err, stdout)
	}
	for log, wants := range map[string][]string{
		log:      {"plugin marketplace update baum", "plugin update baum@baum --scope user"},
		codexLog: {"plugin marketplace upgrade baum", "plugin add baum@baum --json"},
	} {
		calls := readHookTestFile(t, log)
		for _, want := range wants {
			if !strings.Contains(calls, want) {
				t.Fatalf("missing %q in %s", want, calls)
			}
		}
	}
}

func TestOpenCodeConnectionWritesBaumsPluginFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	config := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", config)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+systemBinaryPath)
	writeExecutable(t, filepath.Join(bin, "opencode"), "#!/bin/sh\necho 2.5.0\n")
	stdout, _, err := runCLI(t, "hooks", "install", "--user", "--agent", "opencode")
	if err != nil || !strings.Contains(stdout, "Connected OpenCode (baum plugin "+plugins.Version("opencode")+"). New OpenCode sessions will appear in baum.") {
		t.Fatalf("install=%v %q", err, stdout)
	}
	path := filepath.Join(config, "plugins", "baum.js")
	if got := readHookTestFile(t, path); plugins.OpenCodeVersion([]byte(got)) != plugins.Version("opencode") || !strings.Contains(got, "\nconst BAUM = \"/") {
		t.Fatal("installed plugin is not the shipped one with baum's path")
	}
	// An OpenCode too old for the plugin's loader is refused.
	writeExecutable(t, filepath.Join(bin, "opencode"), "#!/bin/sh\necho 2.4.6\n")
	if _, stderr, err := runCLI(t, "hooks", "update", "--user", "--agent", "opencode"); err == nil || !strings.Contains(stderr, "older than 2.5.0") {
		t.Fatalf("update of an old OpenCode=%v %q", err, stderr)
	}
	writeExecutable(t, filepath.Join(bin, "opencode"), "#!/bin/sh\necho 2.5.0\n")
	stdout, _, err = runCLI(t, "hooks", "status", "--user")
	if err != nil || !strings.Contains(stdout, "OpenCode: baum@baum installed, enabled\n") {
		t.Fatalf("status=%v %q", err, stdout)
	}
	stdout, _, err = runCLI(t, "hooks", "update", "--user", "--agent", "opencode")
	if err != nil || !strings.Contains(stdout, "already the latest version") {
		t.Fatalf("update=%v %q", err, stdout)
	}
	if _, _, err := runCLI(t, "hooks", "uninstall", "--user", "--agent", "opencode"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plugin left behind: %v", err)
	}
}

func TestConfigDirectoryWithoutCLIIsNotDetectedAsInstallable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, "hooks", "install", "--user"); err == nil || !strings.Contains(err.Error(), "CLI on PATH") {
		t.Fatalf("error=%v", err)
	}
	statuses := userHooksStatuses(t.Context())
	for _, s := range statuses {
		if s.Detected || s.Installed {
			t.Fatalf("status=%+v", s)
		}
	}
}

func TestCodexConnectionAndUpdateConfigureTerminalFocus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+systemBinaryPath)
	stubPluginAgent(t, bin, "codex")
	path := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	const original = "# keep\n[tui]\nterminal_title = ['model']\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "update"} {
		// Update must repair users who connected before focus was configured,
		// even when the native plugin is already at its latest version.
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCLI(t, "hooks", action, "--user", "--agent", "codex")
		if err != nil || !strings.Contains(stdout, "Configured Codex terminal focus") || !strings.Contains(stdout, "Restart") {
			t.Fatalf("%s=%v %s", action, err, stdout)
		}
		got := readHookTestFile(t, path)
		if !strings.Contains(got, "thread-id") || !strings.Contains(got, "model") || !strings.HasPrefix(got, "# keep\n") {
			t.Fatalf("config=%s", got)
		}
	}
	before := readHookTestFile(t, path)
	if _, _, err := runCLI(t, "hooks", "uninstall", "--user", "--agent", "codex"); err != nil {
		t.Fatal(err)
	}
	if got := readHookTestFile(t, path); got != before {
		t.Fatalf("uninstall changed terminal preferences: %s", got)
	}
}

func TestOlderVersionOffersUpdatesOnlyForReadableOlderVersions(t *testing.T) {
	for _, c := range []struct {
		installed, latest string
		want              bool
	}{
		{"1.2.0", "1.2.1", true},
		{"v1.2.0", "1.10.0", true},
		{"1.2.1", "1.2.1", false},
		{"1.3.0", "1.2.1", false},
		{"", "1.2.1", false},
		{"1.2.0", "", false},
		{"local", "1.2.1", false},
	} {
		if got := olderVersion(c.installed, c.latest); got != c.want {
			t.Errorf("olderVersion(%q, %q) = %v, want %v", c.installed, c.latest, got, c.want)
		}
	}
}

// An API key in the environment baum gives agents signs their runs in, so
// the agent is not reported signed out.
func TestAnAgentKeyInTheAgentEnvironmentSignsItIn(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	stubPluginAgent(t, bin, "claude-code")
	stubPluginAgent(t, bin, "codex")
	signedIn, names := agentSignedIn, agentEnvNames
	t.Cleanup(func() { agentSignedIn, agentEnvNames = signedIn, names })
	agentSignedIn = func(context.Context, string, string) (bool, bool) { return false, true }
	agentEnvNames = func(context.Context) []string { return []string{"GIT_CONFIG_GLOBAL", "ANTHROPIC_API_KEY"} }
	got := map[string]bool{}
	for _, s := range userHooksStatuses(t.Context()) {
		if s.Detected && s.SignedIn != nil {
			got[s.Agent] = *s.SignedIn
		}
	}
	if !got["claude-code"] || got["codex"] {
		t.Fatalf("signed in: %v", got)
	}
	// An empty key, or a reference that expands to nothing, is not set.
	if names := setNames([]string{"ANTHROPIC_API_KEY=", "OPENAI_API_KEY=sk-x", "GIT_CONFIG_GLOBAL=/g"}); !slices.Equal(names, []string{"OPENAI_API_KEY", "GIT_CONFIG_GLOBAL"}) {
		t.Fatalf("set names %v", names)
	}
}
