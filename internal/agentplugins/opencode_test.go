package agentplugins

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/plugins"
)

func TestOpenCodePluginsDirFollowsOpenCodesConfigFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	for _, tc := range []struct{ config, xdg, want string }{
		{"", "", filepath.Join(home, ".config", "opencode", "plugins")},
		{"", filepath.Join(home, "xdg"), filepath.Join(home, "xdg", "opencode", "plugins")},
		{filepath.Join(home, "oc"), filepath.Join(home, "xdg"), filepath.Join(home, "oc", "plugins")},
		// A relative folder is not one OpenCode would resolve the same way.
		{"relative", "also-relative", filepath.Join(home, ".config", "opencode", "plugins")},
	} {
		t.Setenv("OPENCODE_CONFIG_DIR", tc.config)
		t.Setenv("XDG_CONFIG_HOME", tc.xdg)
		if got, err := OpenCodePluginsDir(); err != nil || got != tc.want {
			t.Errorf("config=%q xdg=%q: %q %v, want %q", tc.config, tc.xdg, got, err, tc.want)
		}
	}
}

func TestOpenCodePluginIsOneFileBaumOwns(t *testing.T) {
	t.Setenv("OPENCODE_CONFIG_DIR", t.TempDir())
	ctx := context.Background()
	// OpenCode has no plugin CLI: nothing may be run.
	client := &Client{run: func(_ context.Context, binary string, args ...string) ([]byte, error) {
		t.Fatalf("ran %s %v", binary, args)
		return nil, nil
	}}
	dir, _ := OpenCodePluginsDir()
	path := filepath.Join(dir, "baum.js")
	if got, err := client.Status(ctx, "opencode"); err != nil || got != (Status{}) {
		t.Fatalf("status before install: %+v %v", got, err)
	}
	if _, _, err := client.Update(ctx, "opencode"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("updated a missing plugin: %v", err)
	}
	want := Status{Installed: true, Enabled: true, Version: plugins.Version("opencode")}
	if got, err := client.Install(ctx, "opencode"); err != nil || got != want {
		t.Fatalf("install: %+v %v", got, err)
	}
	if file, err := os.ReadFile(path); err != nil || !bytes.Equal(file, plugins.OpenCode) {
		t.Fatalf("installed file differs: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("mode: %v %v", info, err)
	}
	// An older plugin of baum's is replaced by this build's.
	if err := os.WriteFile(path, []byte("// baum-opencode-plugin 0.9.0\nexport default {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, got, err := client.Update(ctx, "opencode")
	if err != nil || before != "0.9.0" || got != want {
		t.Fatalf("update: %q %+v %v", before, got, err)
	}
	if got, err := client.Uninstall(ctx, "opencode"); err != nil || got != (Status{}) {
		t.Fatalf("uninstall: %+v %v", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plugin left behind: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("temporary files left: %v", entries)
	}

	// Someone else's baum.js is never replaced or removed.
	const foreign = "export default { id: \"mine\" }\n"
	if err := os.WriteFile(path, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Status(ctx, "opencode"); err == nil || !strings.Contains(err.Error(), "not baum's plugin") {
		t.Fatalf("status of a foreign file: %v", err)
	}
	if _, err := client.Install(ctx, "opencode"); err == nil {
		t.Fatal("installed over a foreign file")
	}
	if _, err := client.Uninstall(ctx, "opencode"); err == nil {
		t.Fatal("removed a foreign file")
	}
	if file, _ := os.ReadFile(path); string(file) != foreign {
		t.Fatalf("foreign file changed: %q", file)
	}
}
