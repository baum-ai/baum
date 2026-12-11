// Package agentplugins installs baum's user-scoped marketplace plugins through
// the coding agents' native CLIs. The agent owns its registry and settings.
package agentplugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/baum-ai/baum/internal/proc"
)

const (
	Plugin        = "baum@baum"
	Marketplace   = "baum-ai/baum"
	StatusTimeout = 10 * time.Second
	ActionTimeout = 90 * time.Second
	// marketplaceName is the marketplace part of Plugin, as agents name it.
	marketplaceName = "baum"
)

// Agents are the coding agents baum has a plugin for. Claude Code and Codex
// install it through their native plugin CLIs; OpenCode and Antigravity load
// plugin files from their global plugins folders.
func Agents() []string { return []string{"claude-code", "codex", "opencode", "antigravity"} }

func Binary(agent string) string {
	switch agent {
	case "claude-code":
		return "claude"
	case "codex":
		return "codex"
	case "opencode":
		return "opencode"
	case "antigravity":
		return "agy"
	default:
		return ""
	}
}

// Binaries returns the CLI executables that indicate agent is installed on
// this machine (for example, either agy or antigravity for Antigravity).
func Binaries(agent string) []string {
	if agent == "antigravity" {
		return []string{"agy", "antigravity"}
	}
	if bin := Binary(agent); bin != "" {
		return []string{bin}
	}
	return nil
}

type Status struct {
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Version   string `json:"version,omitempty"`
	// Warning is something an install or update did not stop for, such as
	// an OpenCode whose version could not be read.
	Warning string `json:"warning,omitempty"`
}

type Client struct {
	run   func(context.Context, string, ...string) ([]byte, error)
	hooks func(context.Context, []string) ([]byte, error)
}

func New() *Client { return &Client{run: runCommand} }

func runCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	proc.Configure(cmd)
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if exit, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
	}
	return output, err
}

func (c *Client) command(ctx context.Context, agent string, args ...string) ([]byte, error) {
	binary := Binary(agent)
	if binary == "" {
		return nil, fmt.Errorf("unsupported coding agent %q", agent)
	}
	output, err := c.run(ctx, binary, args...)
	if err != nil {
		return nil, fmt.Errorf("%s plugin command failed: %w; install/update %s, or manage %s in its plugin UI", binary, err, binary, Plugin)
	}
	return output, nil
}

func (c *Client) Status(ctx context.Context, agent string) (Status, error) {
	if agent == "opencode" {
		return openCodeStatus()
	}
	if agent == "antigravity" {
		return antigravityStatus()
	}
	ctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	defer cancel()
	args := []string{"plugin", "list", "--json"}
	if agent == "codex" {
		// An unscoped Codex list fetches every remote marketplace, which can
		// take 30 seconds without a cache. Listing only baum's marketplace
		// stays local, so check that it is configured and scope the list to it.
		configured, err := c.codexMarketplaceConfigured(ctx)
		if err != nil || !configured {
			return Status{}, err
		}
		args = append(args, "--marketplace", marketplaceName)
	}
	output, err := c.command(ctx, agent, args...)
	if err != nil {
		return Status{}, err
	}
	return parseStatus(agent, output)
}

func (c *Client) codexMarketplaceConfigured(ctx context.Context) (bool, error) {
	output, err := c.command(ctx, "codex", "plugin", "marketplace", "list", "--json")
	if err != nil {
		return false, err
	}
	return parseCodexMarketplaces(output)
}

func parseCodexMarketplaces(output []byte) (bool, error) {
	var list struct {
		Marketplaces *[]struct{ Name string }
	}
	if err := json.Unmarshal(output, &list); err != nil || list.Marketplaces == nil {
		return false, fmt.Errorf("codex plugin marketplace list returned invalid JSON; update Codex")
	}
	for _, m := range *list.Marketplaces {
		if m.Name == marketplaceName {
			return true, nil
		}
	}
	return false, nil
}

func parseStatus(agent string, output []byte) (Status, error) {
	var status Status
	switch agent {
	case "claude-code":
		var plugins []struct {
			ID, Scope, Version string
			Enabled            bool
		}
		if err := json.Unmarshal(output, &plugins); err != nil || plugins == nil {
			return status, fmt.Errorf("claude plugin list returned an invalid JSON list; update Claude Code")
		}
		for _, p := range plugins {
			if p.ID == Plugin && p.Scope == "user" {
				return Status{Installed: true, Enabled: p.Enabled, Version: p.Version}, nil
			}
		}
	case "codex":
		var plugins struct {
			Installed *[]struct {
				PluginID           string `json:"pluginId"`
				Installed, Enabled bool
				Version            string
			}
		}
		if err := json.Unmarshal(output, &plugins); err != nil || plugins.Installed == nil {
			return status, fmt.Errorf("codex plugin list returned invalid installed-plugin JSON; update Codex")
		}
		for _, p := range *plugins.Installed {
			if p.PluginID == Plugin && p.Installed {
				return Status{Installed: true, Enabled: p.Enabled, Version: p.Version}, nil
			}
		}
	default:
		return status, fmt.Errorf("unsupported coding agent %q", agent)
	}
	return status, nil
}

func (c *Client) Install(ctx context.Context, agent string) (Status, error) {
	if agent == "opencode" {
		return c.openCodeInstall(ctx)
	}
	if agent == "antigravity" {
		return antigravityInstall()
	}
	ctx, cancel := context.WithTimeout(ctx, ActionTimeout)
	defer cancel()
	if _, err := c.command(ctx, agent, "plugin", "marketplace", "add", Marketplace); err != nil {
		return Status{}, err
	}
	args := []string{"plugin", "add", Plugin, "--json"}
	if agent == "claude-code" {
		args = []string{"plugin", "install", Plugin, "--scope", "user"}
	}
	if _, err := c.command(ctx, agent, args...); err != nil {
		return Status{}, err
	}
	return c.verifyInstalled(ctx, agent)
}

// Update refreshes baum's marketplace and brings the installed plugin to its
// latest version. Installing again does not: both agents keep the installed
// version. It returns the version before the update and the status after.
func (c *Client) Update(ctx context.Context, agent string) (string, Status, error) {
	if agent == "opencode" {
		return c.openCodeUpdate(ctx)
	}
	if agent == "antigravity" {
		return antigravityUpdate()
	}
	ctx, cancel := context.WithTimeout(ctx, ActionTimeout)
	defer cancel()
	before, err := c.Status(ctx, agent)
	if err != nil {
		return "", before, err
	}
	if !before.Installed {
		return "", before, fmt.Errorf("%s is not installed in %s; install it first", Plugin, Binary(agent))
	}
	if !before.Enabled {
		return "", before, fmt.Errorf("%s is disabled in %s; enable it before updating", Plugin, Binary(agent))
	}
	refresh := []string{"plugin", "marketplace", "upgrade", marketplaceName}
	// Codex has no update command: adding the plugin again installs the
	// refreshed marketplace's version.
	update := []string{"plugin", "add", Plugin, "--json"}
	if agent == "claude-code" {
		refresh = []string{"plugin", "marketplace", "update", marketplaceName}
		update = []string{"plugin", "update", Plugin, "--scope", "user"}
	}
	for _, args := range [][]string{refresh, update} {
		if _, err := c.command(ctx, agent, args...); err != nil {
			return before.Version, Status{}, err
		}
	}
	status, err := c.verifyInstalled(ctx, agent)
	return before.Version, status, err
}

func (c *Client) verifyInstalled(ctx context.Context, agent string) (Status, error) {
	status, err := c.Status(ctx, agent)
	if err != nil {
		return status, err
	}
	if !status.Installed {
		return status, fmt.Errorf("%s did not report %s installed; inspect its plugin UI", Binary(agent), Plugin)
	}
	if !status.Enabled {
		return status, fmt.Errorf("%s is installed but disabled in %s; enable it and review hook trust in the agent", Plugin, Binary(agent))
	}
	return status, nil
}

func (c *Client) Uninstall(ctx context.Context, agent string) (Status, error) {
	if agent == "opencode" {
		return openCodeUninstall()
	}
	if agent == "antigravity" {
		return antigravityUninstall()
	}
	ctx, cancel := context.WithTimeout(ctx, ActionTimeout)
	defer cancel()
	status, err := c.Status(ctx, agent)
	if err != nil || !status.Installed {
		return status, err
	}
	args := []string{"plugin", "remove", Plugin, "--json"}
	if agent == "claude-code" {
		args = []string{"plugin", "uninstall", Plugin, "--scope", "user"}
	}
	if _, err := c.command(ctx, agent, args...); err != nil {
		return status, err
	}
	status, err = c.Status(ctx, agent)
	if err == nil && status.Installed {
		err = fmt.Errorf("%s still reports %s installed; inspect its plugin UI", Binary(agent), Plugin)
	}
	return status, err
}
