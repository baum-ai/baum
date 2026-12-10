package agentplugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/baum-ai/baum/plugins"
)

// OpenCode has no plugin marketplace: it loads every file in its plugins
// folder. baum installs its plugin as one file there, baum.js, and knows the
// file as its own by its first line (plugins.OpenCodeVersion). A file of that
// name baum did not write is never replaced or removed.
const openCodePluginFile = "baum.js"

// OpenCodeMinimum is the oldest OpenCode whose plugin loader runs baum's
// plugin (a default export with `setup`, OpenCode 2's plugin API).
const OpenCodeMinimum = "2.5.0"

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

var openCodeVersionPattern = regexp.MustCompile(`\d+\.\d+\.\d+`)

// openCodeSupported refuses an OpenCode older than OpenCodeMinimum, whose
// loader would not run the plugin. A version that cannot be read is not
// refused: it is returned as a warning.
func (c *Client) openCodeSupported(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	defer cancel()
	output, err := c.run(ctx, Binary("opencode"), "--version")
	version := openCodeVersionPattern.FindString(string(output))
	if err != nil || version == "" {
		return "could not read OpenCode's version; baum's plugin needs OpenCode " + OpenCodeMinimum + " or newer", nil
	}
	if semver.Compare("v"+version, "v"+OpenCodeMinimum) < 0 {
		return "", fmt.Errorf("OpenCode %s is older than %s, which baum's plugin needs; update OpenCode, then retry", version, OpenCodeMinimum)
	}
	return "", nil
}

// baumExecutable is the baum the plugin falls back to when the OpenCode
// server's PATH has none (a background service started by launchd or
// systemd): the baum on PATH now, else this one, unless it runs from a
// temporary mount (an AppImage's) that will not be there later.
var baumExecutable = func() string {
	if path, err := exec.LookPath("baum"); err == nil {
		if abs, err := filepath.Abs(path); err == nil {
			return abs
		}
	}
	self, err := os.Executable()
	if err != nil || strings.Contains(self, string(filepath.Separator)+".mount_") {
		return ""
	}
	return self
}

// openCodePluginFileContent is the plugin this build ships, with the path of
// the baum to fall back to filled in.
func openCodePluginFileContent() []byte {
	baum := baumExecutable()
	if baum == "" {
		return plugins.OpenCode
	}
	quoted, err := json.Marshal(baum)
	if err != nil {
		return plugins.OpenCode
	}
	return bytes.Replace(plugins.OpenCode, []byte("\nconst BAUM = \"\"\n"), []byte("\nconst BAUM = "+string(quoted)+"\n"), 1)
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
	content := openCodePluginFileContent()
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return openCodeStatus()
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".baum-*.js.tmp")
	if err != nil {
		return Status{}, fmt.Errorf("writing OpenCode's plugin: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if _, err := temp.Write(content); err != nil {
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

func (c *Client) openCodeInstall(ctx context.Context) (Status, error) {
	warning, err := c.openCodeSupported(ctx)
	if err != nil {
		return Status{}, err
	}
	status, err := writeOpenCodePlugin()
	status.Warning = warning
	return status, err
}

func (c *Client) openCodeUpdate(ctx context.Context) (string, Status, error) {
	before, err := openCodeStatus()
	if err != nil {
		return "", before, err
	}
	if !before.Installed {
		return "", before, fmt.Errorf("%s is not installed in opencode; install it first", Plugin)
	}
	warning, err := c.openCodeSupported(ctx)
	if err != nil {
		return before.Version, before, err
	}
	status, err := writeOpenCodePlugin()
	status.Warning = warning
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
