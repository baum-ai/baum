package agentplugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/baum-ai/baum/plugins"
)

func TestOpenCodePluginsDirFollowsOpenCodesConfigFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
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
	baum := filepath.Join(t.TempDir(), "bin", "baum")
	old := baumExecutable
	baumExecutable = func() string { return baum }
	t.Cleanup(func() { baumExecutable = old })
	// OpenCode has no plugin CLI: only its version is asked.
	client := &Client{run: func(_ context.Context, binary string, args ...string) ([]byte, error) {
		if binary != "opencode" || len(args) != 1 || args[0] != "--version" {
			t.Fatalf("ran %s %v", binary, args)
		}
		return []byte("opencode v2.5.0\n"), nil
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
	// The plugin names the baum to fall back to; the rest is as shipped.
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(baum) // a Windows path's backslashes are escaped
	if line := "\nconst BAUM = " + string(quoted) + "\n"; !bytes.Contains(file, []byte(line)) ||
		!bytes.Equal(bytes.Replace(file, []byte(line), []byte("\nconst BAUM = \"\"\n"), 1), plugins.OpenCode) {
		t.Fatalf("installed file differs:\n%s", file)
	}
	// Windows reports any writable file as 0666.
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o644) {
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

func TestOpenCodeOlderThanThePluginLoaderIsRefused(t *testing.T) {
	t.Setenv("OPENCODE_CONFIG_DIR", t.TempDir())
	ctx := context.Background()
	path, _ := openCodePluginPath()
	for _, tc := range []struct {
		name, output string
		fails        error
		refused      bool
		warning      bool
	}{
		{"older", "opencode v2.4.6\n", nil, true, false},
		{"one", "1.14.2\n", nil, true, false},
		{"minimum", "opencode v2.5.0\n", nil, false, false},
		{"newer", "opencode v2.10.0\n", nil, false, false},
		{"unreadable", "opencode dev\n", nil, false, true},
		{"failed", "", errors.New("exit status 1"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(path)
			client := &Client{run: func(context.Context, string, ...string) ([]byte, error) {
				return []byte(tc.output), tc.fails
			}}
			got, err := client.Install(ctx, "opencode")
			if tc.refused {
				if err == nil || !strings.Contains(err.Error(), "older than 2.5.0") {
					t.Fatalf("install: %+v %v", got, err)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("wrote the plugin for an OpenCode too old to load it")
				}
				return
			}
			if err != nil || !got.Installed || (got.Warning != "") != tc.warning {
				t.Fatalf("install: %+v %v", got, err)
			}
		})
	}
	// An installed plugin is not updated for an OpenCode too old for it.
	client := &Client{run: func(context.Context, string, ...string) ([]byte, error) { return []byte("2.4.0"), nil }}
	if _, _, err := client.Update(ctx, "opencode"); err == nil || !strings.Contains(err.Error(), "older than") {
		t.Fatalf("update: %v", err)
	}
}
