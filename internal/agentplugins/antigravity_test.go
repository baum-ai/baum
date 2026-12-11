package agentplugins

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/baum-ai/baum/plugins"
)

func TestAntigravityInstallStatusUpdateUninstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	client := New()
	ctx := context.Background()

	status, err := client.Status(ctx, "antigravity")
	if err != nil || status.Installed {
		t.Fatalf("initial status = %+v, err = %v", status, err)
	}

	status, err = client.Install(ctx, "antigravity")
	if err != nil {
		t.Fatal(err)
	}
	wantVersion := plugins.Version("antigravity")
	if !status.Installed || !status.Enabled || status.Version != wantVersion {
		t.Fatalf("installed status = %+v, want version %q", status, wantVersion)
	}

	// Disabling in ~/.gemini/config/config.json is reflected in Status.
	cfgPath := filepath.Join(home, ".gemini", "config", "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"plugins":{"baum":{"enabled":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err = client.Status(ctx, "antigravity")
	if err != nil || !status.Installed || status.Enabled {
		t.Fatalf("disabled status = %+v, err = %v", status, err)
	}
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}

	before, status, err := client.Update(ctx, "antigravity")
	if err != nil || before != wantVersion || !status.Installed || !status.Enabled {
		t.Fatalf("update = (%q, %+v, %v)", before, status, err)
	}

	status, err = client.Uninstall(ctx, "antigravity")
	if err != nil || status.Installed {
		t.Fatalf("uninstall = (%+v, %v)", status, err)
	}
}

func TestAntigravityRefusesForeignPlugin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	dir := filepath.Join(home, ".gemini", "config", "plugins", "baum")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"other","description":"unrelated"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	client := New()
	if _, err := client.Install(context.Background(), "antigravity"); err == nil || !strings.Contains(err.Error(), "not baum's plugin") {
		t.Fatalf("expected foreign plugin refusal, got %v", err)
	}
}

func TestAntigravityInstalledHooksFallbackPathAndEmptyJSON(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh -c hook test is Unix-only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Point baumExecutable at a path containing spaces to exercise shell quoting.
	fakeDir := filepath.Join(t.TempDir(), "My Apps", "bin")
	orig := baumExecutable
	baumExecutable = func() string { return filepath.Join(fakeDir, "baum") }
	t.Cleanup(func() { baumExecutable = orig })

	if _, err := New().Install(context.Background(), "antigravity"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "plugins", "baum", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]map[string][]struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(raw, &hooks); err != nil {
		t.Fatalf("installed hooks.json is not valid JSON: %v\n%s", err, raw)
	}
	cmdStr := hooks["baum"]["SessionStart"][0].Command
	if !strings.Contains(cmdStr, fakeDir) {
		t.Fatalf("installed hook missing PATH fallback %q: %s", fakeDir, cmdStr)
	}
	// Running the installed hook with an empty PATH (no baum binary) must still
	// exit 0 and print {} so Antigravity's JSON hook contract is satisfied.
	cmd := exec.Command("sh", "-c", cmdStr)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hook command failed without baum: %v (%s)", err, out)
	}
	if strings.TrimSpace(string(out)) != "{}" {
		t.Fatalf("hook stdout without baum = %q, want {}", string(out))
	}
}
