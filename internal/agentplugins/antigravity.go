package agentplugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/baum-ai/baum/plugins"
)

const (
	antigravityPluginName = "baum"
	antigravityManifest   = "plugin.json"
	antigravityHooksFile  = "hooks.json"
)

// AntigravityConfigDir is Antigravity's global configuration directory
// (~/.gemini/config), shared across Antigravity desktop, IDE and agy CLI.
func AntigravityConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding Antigravity's configuration folder: %w", err)
	}
	return filepath.Join(home, ".gemini", "config"), nil
}

// AntigravityPluginDir is where baum installs its Antigravity plugin
// (~/.gemini/config/plugins/baum).
func AntigravityPluginDir() (string, error) {
	dir, err := AntigravityConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "plugins", antigravityPluginName), nil
}

// antigravityStatus reads the installed plugin in ~/.gemini/config/plugins/baum
// and checks ~/.gemini/config/config.json to see whether the user disabled it.
func antigravityStatus() (Status, error) {
	dir, err := AntigravityPluginDir()
	if err != nil {
		return Status{}, err
	}
	manifestPath := filepath.Join(dir, antigravityManifest)
	data, err := os.ReadFile(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		// If the folder exists without plugin.json, check if it's non-empty so we
		// don't overwrite someone else's folder.
		if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) > 0 {
			return Status{}, fmt.Errorf("%s is not baum's plugin; move it away to install baum's", dir)
		}
		return Status{}, nil
	}
	if err != nil {
		return Status{}, fmt.Errorf("reading %s: %w", manifestPath, err)
	}
	version, ok := parseAntigravityManifest(data)
	if !ok {
		return Status{}, fmt.Errorf("%s is not baum's plugin; move it away to install baum's", dir)
	}
	enabled := antigravityPluginEnabled()
	return Status{Installed: true, Enabled: enabled, Version: version}, nil
}

func parseAntigravityManifest(data []byte) (string, bool) {
	var m struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}
	if json.Unmarshal(data, &m) != nil {
		return "", false
	}
	if m.Name != antigravityPluginName || !strings.Contains(strings.ToLower(m.Description), "baum") {
		return "", false
	}
	return m.Version, true
}

// antigravityPluginEnabled reports whether ~/.gemini/config/config.json leaves
// the baum plugin enabled (discovered plugins are enabled by default).
func antigravityPluginEnabled() bool {
	configDir, err := AntigravityConfigDir()
	if err != nil {
		return true
	}
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return true
	}
	var cfg struct {
		Plugins map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"plugins"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return true
	}
	if entry, ok := cfg.Plugins[antigravityPluginName]; ok && entry.Enabled != nil {
		return *entry.Enabled
	}
	return true
}

func writeAntigravityFile(path string, content []byte) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".baum-*.tmp")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// antigravityHooksContent returns the hooks.json to install. When baum has a
// stable executable location (see baumExecutable in opencode.go), its folder is
// appended to PATH inside each command so Antigravity desktop/IDE sessions
// launched from a GUI environment without ~/.local/bin on PATH still find baum.
func antigravityHooksContent() []byte {
	baum := baumExecutable()
	if baum == "" {
		return plugins.AntigravityHooks
	}
	dir := filepath.Dir(baum)
	if dir == "" || strings.ContainsAny(dir, "\r\n\x00") {
		return plugins.AntigravityHooks
	}
	// Escape for double quotes inside a single-quoted sh -c '...' command.
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
		`$`, `\$`,
		"`", "\\`",
		`'`, `'\''`,
	)
	prefix := `sh -c 'PATH="$PATH:` + replacer.Replace(dir) + `"; if command -v baum`
	// JSON-escape the replacement string (without surrounding quotes).
	encoded, err := json.Marshal(prefix)
	if err != nil {
		return plugins.AntigravityHooks
	}
	rawPrefix := string(encoded[1 : len(encoded)-1])
	return bytes.ReplaceAll(plugins.AntigravityHooks, []byte(`sh -c 'if command -v baum`), []byte(rawPrefix))
}

func antigravityInstall() (Status, error) {
	if _, err := antigravityStatus(); err != nil {
		return Status{}, err
	}
	dir, err := AntigravityPluginDir()
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Status{}, fmt.Errorf("creating Antigravity plugin folder: %w", err)
	}
	if err := writeAntigravityFile(filepath.Join(dir, antigravityHooksFile), antigravityHooksContent()); err != nil {
		return Status{}, err
	}
	if err := writeAntigravityFile(filepath.Join(dir, antigravityManifest), plugins.AntigravityManifest); err != nil {
		return Status{}, err
	}
	return antigravityStatus()
}

func antigravityUpdate() (string, Status, error) {
	before, err := antigravityStatus()
	if err != nil {
		return "", before, err
	}
	if !before.Installed {
		return "", before, fmt.Errorf("%s is not installed in antigravity; install it first", Plugin)
	}
	status, err := antigravityInstall()
	return before.Version, status, err
}

func antigravityUninstall() (Status, error) {
	status, err := antigravityStatus()
	if err != nil || !status.Installed {
		return status, err
	}
	dir, err := AntigravityPluginDir()
	if err != nil {
		return status, err
	}
	for _, name := range []string{antigravityHooksFile, antigravityManifest} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return status, fmt.Errorf("removing %s: %w", filepath.Join(dir, name), err)
		}
	}
	_ = os.Remove(dir)
	return Status{}, nil
}
