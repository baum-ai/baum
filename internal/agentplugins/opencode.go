package agentplugins

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/baum-ai/baum/plugins"
)

// OpenCode has no plugin marketplace: it loads every file in its plugins
// folder. baum installs its plugin as one file there, baum.js, and knows the
// file as its own by its first line (plugins.OpenCodeVersion). A file of that
// name baum did not write is never replaced or removed.
const openCodePluginFile = "baum.js"

// OpenCodePluginsDir is the folder OpenCode loads plugin files from: plugins
// in the folder OPENCODE_CONFIG_DIR names, which replaces OpenCode's global
// configuration folder, else in $XDG_CONFIG_HOME/opencode, else
// ~/.config/opencode (on every platform).
func OpenCodePluginsDir() (string, error) {
	if dir := os.Getenv("OPENCODE_CONFIG_DIR"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "plugins"), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "opencode", "plugins"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding OpenCode's configuration folder: %w", err)
	}
	return filepath.Join(home, ".config", "opencode", "plugins"), nil
}

func openCodePluginPath() (string, error) {
	dir, err := OpenCodePluginsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, openCodePluginFile), nil
}

// openCodeStatus reads the installed plugin file. OpenCode loads every file
// in the folder, so an installed plugin is enabled.
func openCodeStatus() (Status, error) {
	path, err := openCodePluginPath()
	if err != nil {
		return Status{}, err
	}
	file, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, fmt.Errorf("reading %s: %w", path, err)
	}
	version := plugins.OpenCodeVersion(file)
	if version == "" {
		return Status{}, fmt.Errorf("%s is not baum's plugin; move it away to install baum's", path)
	}
	return Status{Installed: true, Enabled: true, Version: version}, nil
}

// writeOpenCodePlugin writes the plugin this build ships, replacing an older
// one of baum's in one step so OpenCode never loads half a file.
func writeOpenCodePlugin() (Status, error) {
	if _, err := openCodeStatus(); err != nil {
		return Status{}, err
	}
	path, err := openCodePluginPath()
	if err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Status{}, fmt.Errorf("creating OpenCode's plugins folder: %w", err)
	}
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, plugins.OpenCode) {
		return openCodeStatus()
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".baum-*.js.tmp")
	if err != nil {
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if _, err := temp.Write(plugins.OpenCode); err != nil {
		_ = temp.Close()
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	if err := temp.Close(); err != nil {
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	return openCodeStatus()
}

func openCodeUpdate() (string, Status, error) {
	before, err := openCodeStatus()
	if err != nil {
		return "", before, err
	}
	if !before.Installed {
		return "", before, fmt.Errorf("%s is not installed in opencode; install it first", Plugin)
	}
	status, err := writeOpenCodePlugin()
	return before.Version, status, err
}

func openCodeUninstall() (Status, error) {
	status, err := openCodeStatus()
	if err != nil || !status.Installed {
		return status, err
	}
	path, err := openCodePluginPath()
	if err != nil {
		return status, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return status, fmt.Errorf("removing %s: %w", path, err)
	}
	return Status{}, nil
}
