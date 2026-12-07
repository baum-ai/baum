package codeintel

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// EnvServers names a directory holding the language server binaries, which
// takes precedence over the bundled ones and PATH.
const EnvServers = "BAUM_LANGUAGE_SERVERS"

// Language ids, as the status route names them.
const (
	TypeScript = "typescript"
	Go         = "go"
	Rust       = "rust"
	Python     = "python"
)

// server is how one language's server is found and run.
type server struct {
	id, label string
	// binary is the executable's name, without .exe.
	binary string
	args   []string
	// languageIDs maps each file extension the server reads to the LSP
	// languageId of its documents.
	languageIDs map[string]string
	// needs is a command the server needs on PATH to load a workspace, and
	// needsReason the detail when it is missing.
	needs, needsReason string
	// env is added to the server's environment.
	env []string
	// settings answer initializationOptions and workspace/configuration
	// requests for section.
	section  string
	settings map[string]any
}

// rustSettings keep rust-analyzer from running anything the pull request
// controls: build scripts and procedural macros are code the pull request
// may change, and cargo check builds them.
var rustSettings = map[string]any{
	"cargo":       map[string]any{"buildScripts": map[string]any{"enable": false}, "autoreload": true},
	"procMacro":   map[string]any{"enable": false},
	"checkOnSave": false,
}

// goSettings turn off what would run commands beyond loading packages.
var goSettings = map[string]any{
	"codelenses": map[string]any{
		"generate": false, "gc_details": false, "regenerate_cgo": false, "run_govulncheck": false,
		"test": false, "tidy": false, "upgrade_dependency": false, "vendor": false,
	},
	"vulncheck": "Off",
}

var servers = []*server{
	{
		id: TypeScript, label: "TypeScript", binary: "tsgo", args: []string{"--lsp", "--stdio"},
		languageIDs: map[string]string{
			".ts": "typescript", ".mts": "typescript", ".cts": "typescript", ".tsx": "typescriptreact",
			".js": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".jsx": "javascriptreact",
		},
	},
	{
		id: Go, label: "Go", binary: "gopls", args: []string{"serve"},
		languageIDs: map[string]string{".go": "go"},
		needs:       "go", needsReason: "Go code intelligence needs the go command",
		env:     []string{"CGO_ENABLED=0"},
		section: "gopls", settings: goSettings,
	},
	{
		id: Rust, label: "Rust", binary: "rust-analyzer",
		languageIDs: map[string]string{".rs": "rust"},
		needs:       "cargo", needsReason: "Rust code intelligence needs the cargo command",
		section: "rust-analyzer", settings: rustSettings,
	},
	{
		id: Python, label: "Python", binary: "ty", args: []string{"server"},
		languageIDs: map[string]string{".py": "python", ".pyi": "python"},
	},
}

// serverFor is the server for a repository path, nil when no server reads
// files like it.
func serverFor(p string) *server {
	ext := strings.ToLower(path.Ext(p))
	for _, s := range servers {
		if _, ok := s.languageIDs[ext]; ok {
			return s
		}
	}
	return nil
}

func serverByID(id string) *server {
	for _, s := range servers {
		if s.id == id {
			return s
		}
	}
	return nil
}

// Languages are the languages of paths with a server, in the order of the
// server table, each once.
func Languages(paths []string) []string {
	seen := map[string]bool{}
	for _, p := range paths {
		if s := serverFor(p); s != nil {
			seen[s.id] = true
		}
	}
	var ids []string
	for _, s := range servers {
		if seen[s.id] {
			ids = append(ids, s.id)
		}
	}
	return ids
}

// locator finds server binaries and the commands they need.
type locator struct {
	// dirs are searched in order before PATH.
	dirs     []string
	lookPath func(string) (string, error)
}

// defaultLocator searches $BAUM_LANGUAGE_SERVERS, then the language-servers
// directory beside the directory of the running executable (the packaged
// desktop app's resources), then PATH.
func defaultLocator() locator {
	var dirs []string
	if dir := os.Getenv(EnvServers); dir != "" {
		dirs = append(dirs, dir)
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "..", "language-servers"))
	}
	return locator{dirs: dirs, lookPath: exec.LookPath}
}

// find is the real path of the server's binary, with links resolved, or ""
// when there is none. tsgo finds its lib*.d.ts files beside the executable,
// so it must never run through a link.
func (l locator) find(name string) string {
	found := l.lookup(name)
	if found == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(found); err == nil {
		return resolved
	}
	return found
}

func (l locator) lookup(name string) string {
	file := name
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	for _, dir := range l.dirs {
		candidate := filepath.Join(dir, file)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	if l.lookPath != nil {
		if found, err := l.lookPath(name); err == nil {
			return found
		}
	}
	return ""
}

// command is the binary to run for s, or a reason it cannot run.
func (l locator) command(s *server) (string, string) {
	binary := l.find(s.binary)
	if binary == "" {
		return "", s.label + " code intelligence needs " + s.binary + ", which this installation does not have"
	}
	if s.needs != "" && l.lookPath != nil {
		if _, err := l.lookPath(s.needs); err != nil {
			return "", s.needsReason
		}
	}
	return binary, ""
}
