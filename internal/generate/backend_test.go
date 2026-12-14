package generate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/anthropic"
	"github.com/baum-ai/baum/agent/claude"
	"github.com/baum-ai/baum/agent/codex"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/generate/generatetest"
)

func fakes(claude, codex *generatetest.Backend) generate.Backends {
	return generate.Backends{
		Claude: func(string) generate.CheckedBackend { return claude },
		Codex:  func(string) generate.CheckedBackend { return codex },
	}
}

func TestAutoPicksClaudeThenCodex(t *testing.T) {
	claude := &generatetest.Backend{BackendName: "claude", Version: "2.1.9"}
	codex := &generatetest.Backend{BackendName: "codex", Version: "0.200.0"}
	selected, err := generate.Select(context.Background(), config.BackendAuto, "", fakes(claude, codex), nil)
	if err != nil || selected.Backend.Name() != "claude" || selected.Version != "2.1.9" {
		t.Fatalf("both installed: %v %v", selected, err)
	}
	claude.CheckErr = errors.New("claude is too old")
	selected, err = generate.Select(context.Background(), config.BackendAuto, "", fakes(claude, codex), nil)
	if err != nil || selected.Backend.Name() != "codex" {
		t.Fatalf("claude failing: %v %v", selected, err)
	}
	codex.CheckErr = errors.New("sandbox cannot start")
	_, err = generate.Select(context.Background(), config.BackendAuto, "", fakes(claude, codex), nil)
	if generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), "too old") || !strings.Contains(err.Error(), "sandbox cannot start") {
		t.Fatalf("neither usable: %v", err)
	}
}

func TestExplicitBackendsAndTheUnavailableOnes(t *testing.T) {
	claude := &generatetest.Backend{BackendName: "claude"}
	codex := &generatetest.Backend{BackendName: "codex"}
	if selected, err := generate.Select(context.Background(), config.BackendCodex, "", fakes(claude, codex), nil); err != nil || selected.Backend.Name() != "codex" {
		t.Fatalf("codex: %v %v", selected, err)
	}
	claude.CheckErr = errors.New("not installed")
	if _, err := generate.Select(context.Background(), config.BackendClaude, "", fakes(claude, codex), nil); err == nil || generate.CategoryOf(err) != generate.CategoryBackend {
		t.Fatalf("claude explicit with a failing check should not fall back: %v", err)
	}
	backends := fakes(claude, codex)
	cursor := &generatetest.Backend{BackendName: "cursor-agent", Version: "2026.10.16"}
	var models []string
	backends.CursorAgent = func(model string) generate.CheckedBackend {
		models = append(models, model)
		return cursor
	}
	selected, err := generate.Select(context.Background(), config.BackendCursorAgent, "gpt-5", backends, nil)
	if err != nil || selected.Backend.Name() != "cursor-agent" || selected.Version != "2026.10.16" || selected.Model != "gpt-5" || models[0] != "gpt-5" {
		t.Fatalf("cursor-agent: %+v %v", selected, err)
	}
	cursor.CheckErr = errors.New("not signed in")
	if _, err := generate.Select(context.Background(), config.BackendCursorAgent, "", backends, nil); generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("cursor-agent explicit with a failing check: %v", err)
	}
}

// TestAutoOrder is the documented order: claude, codex, then the Anthropic
// API. cursor-agent is never picked by auto, even when it is the only usable
// backend.
func TestAutoOrder(t *testing.T) {
	if fmt.Sprint(generate.AutoOrder) != "[claude codex anthropic]" {
		t.Fatalf("AutoOrder = %v", generate.AutoOrder)
	}
	failing := &generatetest.Backend{BackendName: "claude", CheckErr: errors.New("not installed")}
	backends := fakes(failing, &generatetest.Backend{BackendName: "codex", CheckErr: errors.New("sandbox cannot start")})
	backends.CursorAgent = func(string) generate.CheckedBackend { return &generatetest.Backend{BackendName: "cursor-agent"} }
	backends.Anthropic = func(string) generate.CheckedBackend { return &generatetest.Backend{BackendName: "anthropic"} }
	var skipped bytes.Buffer
	selected, err := generate.Select(context.Background(), config.BackendAuto, "opus", backends, &skipped)
	if err != nil || selected.Backend.Name() != "anthropic" || selected.Model != anthropic.DefaultModel {
		t.Fatalf("%+v %v", selected, err)
	}
	for _, want := range []string{"claude skipped: not installed", "codex skipped: sandbox cannot start", "anthropic uses its own default model"} {
		if !strings.Contains(skipped.String(), want) {
			t.Errorf("skipped output lacks %q:\n%s", want, skipped.String())
		}
	}
	if strings.Contains(skipped.String(), "cursor-agent") {
		t.Errorf("auto tried cursor-agent:\n%s", skipped.String())
	}
	backends.Anthropic = nil
	if _, err := generate.Select(context.Background(), config.BackendAuto, "", backends, nil); err == nil || strings.Contains(err.Error(), "cursor-agent") {
		t.Fatalf("auto with only cursor-agent usable: %v", err)
	}
}

func TestAnthropicBackend(t *testing.T) {
	failing := &generatetest.Backend{BackendName: "claude", CheckErr: errors.New("not installed")}
	t.Run("explicit, with its default model resolved", func(t *testing.T) {
		var built []string
		backends := fakes(failing, failing)
		backends.Anthropic = func(model string) generate.CheckedBackend {
			built = append(built, model)
			return &generatetest.Backend{BackendName: "anthropic"}
		}
		selected, err := generate.Select(context.Background(), config.BackendAnthropic, "", backends, nil)
		if err != nil || selected.Backend.Name() != "anthropic" || selected.Model != anthropic.DefaultModel || built[0] != anthropic.DefaultModel {
			t.Fatalf("%+v %v %v", selected, err, built)
		}
		if selected, err = generate.Select(context.Background(), config.BackendAnthropic, "claude-sonnet-5-5", backends, nil); err != nil || selected.Model != "claude-sonnet-5-5" {
			t.Fatalf("named model: %+v %v", selected, err)
		}
	})
	t.Run("without a key", func(t *testing.T) {
		_, err := generate.Select(context.Background(), config.BackendAnthropic, "", generate.DefaultBackendsFor(config.Config{}), nil)
		if generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY is not set") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("with a key", func(t *testing.T) {
		selected, err := generate.Select(context.Background(), config.BackendAnthropic, "", generate.DefaultBackendsFor(config.Config{AnthropicAPIKey: "sk-ant-test"}), nil)
		if err != nil || selected.Backend.Name() != "anthropic" || selected.Model != anthropic.DefaultModel {
			t.Fatalf("%+v %v", selected, err)
		}
		if strings.Contains(fmt.Sprintf("%+v", selected), "sk-ant-test") {
			t.Error("the selection prints the key")
		}
	})
	t.Run("auto falls back to it last, with its own default model", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		var skipped bytes.Buffer
		selected, err := generate.Select(context.Background(), config.BackendAuto, "opus", generate.DefaultBackendsFor(config.Config{AnthropicAPIKey: "sk-ant-test"}), &skipped)
		if err != nil || selected.Backend.Name() != "anthropic" || selected.Model != anthropic.DefaultModel {
			t.Fatalf("%+v %v", selected, err)
		}
		for _, want := range []string{"claude skipped: finding Claude Code", "codex skipped: finding Codex", `the model "opus" was meant for claude; anthropic uses its own default model`} {
			if !strings.Contains(skipped.String(), want) {
				t.Errorf("skipped output lacks %q:\n%s", want, skipped.String())
			}
		}
		if strings.Contains(skipped.String(), "sk-ant-test") {
			t.Error("the skipped output prints the key")
		}
	})
	t.Run("auto without a key names all three", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackendsFor(config.Config{}), nil)
		for _, want := range []string{"claude: finding Claude Code", "codex: finding Codex", "anthropic: ANTHROPIC_API_KEY is not set"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("err %v lacks %q", err, want)
			}
		}
	})
	t.Run("auto prefers the CLIs", func(t *testing.T) {
		backends := fakes(failing, &generatetest.Backend{BackendName: "codex"})
		backends.Anthropic = func(string) generate.CheckedBackend { return &generatetest.Backend{BackendName: "anthropic"} }
		if selected, err := generate.Select(context.Background(), config.BackendAuto, "", backends, nil); err != nil || selected.Backend.Name() != "codex" {
			t.Fatalf("%+v %v", selected, err)
		}
	})
}

// fakeBinary puts a script named name on PATH, and nothing else.
func fakeBinary(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake shell binaries")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestDefaultBackendsWithBinariesOnPath(t *testing.T) {
	t.Run("none installed", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackends(), nil)
		if generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), "finding Claude Code") || !strings.Contains(err.Error(), "finding Codex") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("claude found", func(t *testing.T) {
		fakeBinary(t, "claude", `echo "2.1.296 (Claude Code)"`)
		selected, err := generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackends(), nil)
		if err != nil || selected.Backend.Name() != "claude" || selected.Version != "2.1.296" {
			t.Fatalf("%v %v", selected, err)
		}
	})
	t.Run("claude too old falls back to codex failing its checks", func(t *testing.T) {
		fakeBinary(t, "claude", `echo "1.0.0"`)
		_, err := generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackends(), nil)
		if generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), "older than") {
			t.Fatalf("err = %v", err)
		}
	})
}

// The desktop engine runs on a person’s machine. Its generation and daemon
// entry points must never select isolated/container or unsandboxed profiles.
func TestGenerateOnlyBuildsLocalProfiles(t *testing.T) {
	files := []string{"backend.go", "generate.go", filepath.Join("..", "cli", "daemon.go")}
	for _, name := range files {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "Isolated" || n.Sel.Name == "Container" {
					t.Errorf("%s names the %s profile", name, n.Sel.Name)
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					if value, _ := strconv.Unquote(n.Value); strings.Contains(value, "danger-full-"+"access") {
						t.Errorf("%s names the unsandboxed mode", name)
					}
				}
			}
			return true
		})
	}
	source, _ := os.ReadFile("backend.go")
	for _, want := range []string{"claude.User", "codex.Local", "cursor.Backend"} {
		if !strings.Contains(string(source), want) {
			t.Errorf("DefaultBackends does not build %s", want)
		}
	}
}

func TestAutoAppliesTheModelToClaudeOnly(t *testing.T) {
	var models []string
	backends := generate.Backends{
		Claude: func(model string) generate.CheckedBackend {
			models = append(models, "claude:"+model)
			return &generatetest.Backend{BackendName: "claude", CheckErr: errors.New("not installed")}
		},
		Codex: func(model string) generate.CheckedBackend {
			models = append(models, "codex:"+model)
			return &generatetest.Backend{BackendName: "codex"}
		},
	}
	var skipped bytes.Buffer
	selected, err := generate.Select(context.Background(), config.BackendAuto, "opus", backends, &skipped)
	if err != nil || selected.Backend.Name() != "codex" || selected.Model != "" {
		t.Fatalf("%+v %v", selected, err)
	}
	if strings.Join(models, ",") != "claude:opus,codex:" {
		t.Errorf("models = %v", models)
	}
	for _, want := range []string{"claude skipped: not installed", `"opus"`, "codex uses its own default model"} {
		if !strings.Contains(skipped.String(), want) {
			t.Errorf("skipped output lacks %q:\n%s", want, skipped.String())
		}
	}
}

// The wrappers a host puts around a backend (a backend_paths entry, the
// pass timeout) keep its answer to whether stage calls may run at once.
func TestWrappersForwardConcurrentCalls(t *testing.T) {
	paths := map[config.Backend]string{config.BackendClaude: "/opt/claude", config.BackendCodex: "/opt/codex", config.BackendCursorAgent: "/opt/cursor-agent"}
	for _, cfg := range []config.Config{{}, {BackendPaths: paths}} {
		backends := generate.DefaultBackendsFor(cfg)
		for name, want := range map[string]bool{"claude": true, "codex": true, "cursor-agent": false} {
			var backend agent.Backend
			switch name {
			case "claude":
				backend = backends.Claude("")
			case "codex":
				backend = backends.Codex("")
			default:
				backend = backends.CursorAgent("")
			}
			if got := generate.ConcurrentCalls(generate.BoundPasses(backend, time.Minute)); got != want {
				t.Errorf("%s (paths %v): concurrent calls %v", name, cfg.BackendPaths != nil, got)
			}
		}
	}
}

func TestBackendPathsReplaceThePATHLookup(t *testing.T) {
	t.Run("explicit path found without PATH", func(t *testing.T) {
		fakeBinary(t, "other", `true`) // PATH holds no claude
		custom := filepath.Join(t.TempDir(), "claude-custom")
		if err := os.WriteFile(custom, []byte("#!/bin/sh\necho \"2.3.4 (Claude Code)\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := config.Config{BackendPaths: map[config.Backend]string{config.BackendClaude: custom}}
		selected, err := generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackendsFor(cfg), nil)
		if err != nil || selected.Backend.Name() != "claude" || selected.Version != "2.3.4" {
			t.Fatalf("%v %v", selected, err)
		}
	})
	t.Run("missing explicit path does not fall back to PATH", func(t *testing.T) {
		fakeBinary(t, "claude", `echo "2.1.296 (Claude Code)"`)
		missing := filepath.Join(t.TempDir(), "missing-claude")
		cfg := config.Config{BackendPaths: map[config.Backend]string{config.BackendClaude: missing}}
		var skipped strings.Builder
		_, err := generate.Select(context.Background(), config.BackendClaude, "", generate.DefaultBackendsFor(cfg), &skipped)
		var pathErr *generate.ExplicitPathError
		if !errors.As(err, &pathErr) || generate.CategoryOf(err) != generate.CategoryBackend {
			t.Fatalf("err = %v, want an ExplicitPathError of the backend category", err)
		}
		for _, want := range []string{"backend_paths.claude", missing} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not mention %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "install it") {
			t.Errorf("error %q suggests installing a tool that is installed", err)
		}

		// auto skips claude with the same reason and, with no codex, fails naming it.
		_, err = generate.Select(context.Background(), config.BackendAuto, "", generate.DefaultBackendsFor(cfg), &skipped)
		if err == nil || !strings.Contains(skipped.String(), "backend_paths.claude") || !strings.Contains(err.Error(), "backend_paths.claude") {
			t.Fatalf("auto: err = %v, skipped = %q", err, skipped.String())
		}
	})
	t.Run("an explicit codex path that is a directory", func(t *testing.T) {
		cfg := config.Config{BackendPaths: map[config.Backend]string{config.BackendCodex: t.TempDir()}}
		_, err := generate.Select(context.Background(), config.BackendCodex, "", generate.DefaultBackendsFor(cfg), nil)
		if err == nil || !strings.Contains(err.Error(), "backend_paths.codex") {
			t.Fatalf("err = %v", err)
		}
	})
}

// The chosen reasoning effort reaches every harness that takes one.
func TestDefaultBackendsCarryTheEffort(t *testing.T) {
	backends := generate.DefaultBackendsFor(config.Config{Effort: "high"})
	if c := backends.Claude("m").(*claude.Backend); c.Effort != "high" {
		t.Errorf("claude effort %q", c.Effort)
	}
	if c := backends.Codex("m").(*codex.Backend); c.Effort != "high" {
		t.Errorf("codex effort %q", c.Effort)
	}
	if a := backends.Anthropic("m").(*anthropic.Backend); a.Effort != "high" {
		t.Errorf("anthropic effort %q", a.Effort)
	}
}

func TestSelectDesktopRunsClaudeAndCodexOnly(t *testing.T) {
	claude := &generatetest.Backend{BackendName: "claude", CheckErr: errors.New("not installed")}
	codex := &generatetest.Backend{BackendName: "codex", CheckErr: errors.New("not installed")}
	backends := fakes(claude, codex)
	backends.Anthropic = func(string) generate.CheckedBackend { return &generatetest.Backend{BackendName: "anthropic"} }
	backends.CursorAgent = func(string) generate.CheckedBackend { return &generatetest.Backend{BackendName: "cursor-agent"} }
	ctx := context.Background()
	// auto never falls back to the Anthropic API; it names what it tried.
	_, err := generate.SelectDesktop(ctx, config.BackendAuto, "", backends, nil)
	if generate.CategoryOf(err) != generate.CategoryBackend || err == nil || strings.Contains(err.Error(), "anthropic") {
		t.Fatalf("auto without claude or codex: %v", err)
	}
	codex.CheckErr = nil
	if selected, err := generate.SelectDesktop(ctx, config.BackendAuto, "", backends, nil); err != nil || selected.Backend.Name() != "codex" {
		t.Fatalf("auto: %v %v", selected, err)
	}
	// A requested cursor-agent or anthropic is refused, not replaced.
	for _, backend := range []config.Backend{config.BackendCursorAgent, config.BackendAnthropic} {
		_, err := generate.SelectDesktop(ctx, backend, "", backends, nil)
		if !errors.Is(err, generate.ErrBackendNotOffered) || generate.CategoryOf(err) != generate.CategoryBackend || !strings.Contains(err.Error(), string(backend)) {
			t.Errorf("%s: %v", backend, err)
		}
		// The command line still runs it.
		if selected, err := generate.Select(ctx, backend, "", backends, nil); err != nil || selected.Backend.Name() != string(backend) {
			t.Errorf("Select %s: %v %v", backend, selected, err)
		}
	}
	if _, err := generate.SelectDesktop(ctx, "nope", "", backends, nil); err == nil || errors.Is(err, generate.ErrBackendNotOffered) {
		t.Errorf("an unknown backend: %v", err)
	}
}

// An agent asked for that cannot run is named, and one not installed is said
// so in words, for the app to show where the person clicked.
func TestSelectDesktopNamesTheUnavailableAgent(t *testing.T) {
	codex := &generatetest.Backend{BackendName: "codex", CheckErr: fmt.Errorf("finding Codex: %w; install it", &exec.Error{Name: "codex", Err: exec.ErrNotFound})}
	backends := fakes(&generatetest.Backend{BackendName: "claude"}, codex)
	_, err := generate.SelectDesktop(context.Background(), config.BackendCodex, "", backends, nil)
	var unavailable *generate.UnavailableError
	if !errors.As(err, &unavailable) || unavailable.Backend != config.BackendCodex || generate.CategoryOf(err) != generate.CategoryBackend {
		t.Fatalf("err = %v", err)
	}
	if got := unavailable.Message(); got != "Codex isn't installed on this computer. Install it, or choose another agent in Settings." {
		t.Errorf("message %q", got)
	}
	codex.CheckErr = errors.New("codex 0.1 is older than 0.2, which baum needs; upgrade Codex")
	_, err = generate.SelectDesktop(context.Background(), config.BackendCodex, "", backends, nil)
	if !errors.As(err, &unavailable) || unavailable.Message() != "Codex can't run: codex 0.1 is older than 0.2, which baum needs; upgrade Codex." {
		t.Errorf("err = %v", err)
	}
}
