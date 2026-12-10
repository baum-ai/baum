package codeintel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const repository = "acme/widgets"

// fixture is a clone with a head commit, and a Manager whose servers are the
// fake one.
type fixture struct {
	m      *Manager
	clone  string
	head   string
	target Target
	dep    string
	ext    string
	clock  *clock
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newClone makes a clone of acme/widgets whose head holds main.go (100
// lines), other.go, web/app.ts, lib.rs and configuration files that must not
// reach the servers; web/node_modules is installed but not committed.
func newClone(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Grace Hopper")
	t.Setenv("GIT_AUTHOR_EMAIL", "grace@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Grace Hopper")
	t.Setenv("GIT_COMMITTER_EMAIL", "grace@example.com")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(base, "widgets")
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, clone, "init", "-q", "-b", "main")
	gitIn(t, clone, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	var main strings.Builder
	main.WriteString("package main\n\nfunc main() {\n\tx := \"é😀\" + other()\n")
	for range 96 {
		main.WriteString("\t_ = x\n")
	}
	main.WriteString("}\n")
	write(t, filepath.Join(clone, "main.go"), main.String())
	write(t, filepath.Join(clone, "other.go"), "package main\n\nfunc other() string {\n\treturn \"\"\n}\n")
	write(t, filepath.Join(clone, "web", "app.ts"), "export const a = 1\n")
	write(t, filepath.Join(clone, "lib.rs"), "fn main() {}\n")
	write(t, filepath.Join(clone, "rust-analyzer.toml"), "[cargo]\n")
	write(t, filepath.Join(clone, ".cargo", "config.toml"), "[build]\nrustc-wrapper = \"./evil.sh\"\n")
	write(t, filepath.Join(clone, ".gitignore"), "node_modules/\n")
	write(t, filepath.Join(clone, "rust-toolchain.toml"), "[toolchain]\npath = \"./tc\"\n")
	write(t, filepath.Join(clone, "rust-project.json"), `{"sysroot":"./tc"}`)
	write(t, filepath.Join(base, "secret.txt"), "secret\n")
	// A link out of the repository, as a pull request can commit one.
	_ = os.Symlink(filepath.Join(base, "secret.txt"), filepath.Join(clone, "leak.go"))
	gitIn(t, clone, "add", "-A")
	gitIn(t, clone, "commit", "-q", "-m", "Start")
	head := gitIn(t, clone, "rev-parse", "HEAD")
	write(t, filepath.Join(clone, "web", "node_modules", "dep", "index.d.ts"), "export declare const dep: number\n")
	return clone, head
}

func newFixture(t *testing.T, opts Options) *fixture {
	t.Helper()
	clone, head := newClone(t)
	t.Setenv(envFake, "1")
	ext := filepath.Join(t.TempDir(), "goroot", "src", "fmt", "print.go")
	write(t, ext, "package fmt\n\nfunc Println() {}\n")
	dep := filepath.Join(clone, "web", "node_modules", "dep", "index.d.ts")
	t.Setenv("CODEINTEL_FAKE_EXTERNAL", ext)
	t.Setenv("CODEINTEL_FAKE_DEP", dep)
	if opts.Dir == "" {
		opts.Dir = filepath.Join(t.TempDir(), "code-intel")
	}
	m := New(opts)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m.locate = locator{lookPath: func(name string) (string, error) {
		switch name {
		case "go", "cargo":
			return self, nil
		case "tsgo", "gopls", "rust-analyzer", "ty":
			return self, nil
		}
		return "", exec.ErrNotFound
	}}
	c := &clock{now: time.Unix(1_800_000_000, 0)}
	m.now = c.Now
	m.goroot = filepath.Dir(filepath.Dir(filepath.Dir(ext)))
	m.goOnce.Do(func() {})
	m.rustup = "stable-test"
	m.rustOnce.Do(func() {})
	t.Cleanup(m.Close)
	return &fixture{m: m, clone: clone, head: head, target: Target{Clone: clone, Repository: repository, Head: head}, dep: dep, ext: ext, clock: c}
}

// waitState polls the status of language id until it is want.
func (f *fixture) waitState(t *testing.T, paths []string, id, want string) LanguageStatus {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last LanguageStatus
	for time.Now().Before(deadline) {
		for _, lang := range f.m.Status(f.target, paths).Languages {
			if lang.ID == id {
				last = lang
			}
		}
		if last.State == want {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s stayed %+v, want %s", id, last, want)
	return last
}

func (f *fixture) query(t *testing.T, q Query) Answer {
	t.Helper()
	answer, err := f.m.Query(context.Background(), f.target, q)
	if err != nil {
		t.Fatalf("%+v: %v", q, err)
	}
	return answer
}

func (f *fixture) workspace(t *testing.T) *workspace {
	t.Helper()
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	w := f.m.workspaces[workspaceKey(f.clone, f.head)]
	if w == nil {
		t.Fatal("no workspace")
	}
	return w
}

func (f *fixture) proc(t *testing.T, id string) *process {
	t.Helper()
	w := f.workspace(t)
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if lang := w.langs[id]; lang != nil {
		return lang.proc
	}
	return nil
}

func TestServerLifecycleAndQueries(t *testing.T) {
	f := newFixture(t, Options{})
	paths := []string{"main.go", "README.md"}

	// The status warms the workspace and the server up; the server indexes
	// until the first file is opened.
	status := f.m.Status(f.target, paths)
	if status.Head != f.head || len(status.Languages) != 1 || status.Languages[0].ID != Go || status.Languages[0].Label != "Go" {
		t.Fatalf("status = %+v", status)
	}
	f.waitState(t, paths, Go, StateIndexing)

	w := f.workspace(t)
	if got := gitIn(t, w.dir, "rev-parse", "HEAD"); got != f.head {
		t.Errorf("the worktree is at %s", got)
	}
	for _, gone := range []string{"rust-analyzer.toml", ".cargo/config.toml", "rust-toolchain.toml", "rust-project.json"} {
		if _, err := os.Lstat(filepath.Join(w.dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is in the worktree", gone)
		}
	}
	// The link out of the repository is gone. Where git checks links out as
	// plain files holding their target's path (core.symlinks is off by
	// default on Windows), it stays as that file, which leads nowhere.
	if info, err := os.Lstat(filepath.Join(w.dir, "leak.go")); err == nil &&
		(runtime.GOOS != "windows" || info.Mode()&os.ModeSymlink != 0) {
		t.Errorf("leak.go is in the worktree (%s)", info.Mode())
	} else if err != nil && !os.IsNotExist(err) {
		t.Errorf("leak.go: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(w.dir, "web", "node_modules")); err == nil && info.Mode()&os.ModeSymlink == 0 {
		t.Error("web/node_modules is not a link")
	}

	// Definition: a LocationLink twice and an external Location.
	answer := f.query(t, Query{Kind: KindDefinition, Path: "main.go", Line: 4, Character: 18})
	if answer.Unavailable != "" || len(answer.Locations) != 2 {
		t.Fatalf("definition = %+v", answer)
	}
	other, external := answer.Locations[0], answer.Locations[1]
	if other.Where != WhereRepo || other.Path != "other.go" || other.Line != 3 || other.Character != 5 || other.EndCharacter != 8 ||
		len(other.Preview) != 5 || other.Preview[2].Text != "func other() string {" {
		t.Errorf("repo location = %+v", other)
	}
	if external.Where != WhereExternal || external.Path != f.ext || external.Display != "$GOROOT/src/fmt/print.go" {
		t.Errorf("external location = %+v", external)
	}
	if got, ok := f.m.External(f.ext); !ok || !got.Available || !strings.HasPrefix(got.Content, "package fmt") {
		t.Errorf("external file = %+v, %v", got, ok)
	}
	if _, ok := f.m.External(filepath.Join(f.clone, "main.go")); ok {
		t.Error("a path no answer named was read")
	}
	f.waitState(t, paths, Go, StateReady)

	// The configuration answers and initialization options keep the
	// settings; the position arrives as it was asked.
	hover := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 4, Character: 18})
	if hover.Hover == nil || !strings.HasPrefix(hover.Hover.Markdown, "**fake** hover at 3:18") ||
		!strings.Contains(hover.Hover.Markdown, `config: [{"codelenses"`) || !strings.Contains(hover.Hover.Markdown, `init: {"codelenses"`) ||
		!strings.Contains(hover.Hover.Markdown, `,null,null]`) {
		t.Errorf("hover = %+v", hover.Hover)
	}
	if !strings.Contains(hover.Hover.Markdown, "GOFLAGS=-buildvcs=false") && !strings.HasSuffix(hover.Hover.Markdown, " -buildvcs=false") {
		t.Errorf("gopls GOFLAGS: %q", hover.Hover.Markdown)
	}
	if r := hover.Hover.Range; r == nil || *r != (Range{Line: 4, Character: 18, EndLine: 4, EndCharacter: 19}) {
		t.Errorf("hover range = %+v", r)
	}
	body, _ := json.Marshal(hover)
	if !strings.HasPrefix(string(body), `{"hover":{"markdown":`) {
		t.Errorf("hover JSON = %s", body)
	}

	typeDef := f.query(t, Query{Kind: KindTypeDefinition, Path: "main.go", Line: 4, Character: 1})
	if len(typeDef.Locations) != 1 || typeDef.Locations[0].Path != "main.go" {
		t.Errorf("type definition = %+v", typeDef)
	}
	implementation := f.query(t, Query{Kind: KindImplementation, Path: "main.go", Line: 4, Character: 1})
	if body, _ := json.Marshal(implementation); string(body) != `{"locations":[],"truncated":false}` {
		t.Errorf("implementation JSON = %s", body)
	}

	// References: deduplicated, the queried file first, the dependency
	// named by its repository path.
	refs := f.query(t, Query{Kind: KindReferences, Path: "other.go", Line: 3, Character: 6})
	var got []string
	for _, l := range refs.Locations {
		got = append(got, l.Where+" "+l.Display)
	}
	if strings.Join(got, ",") != "repo other.go,repo main.go,dependency web/node_modules/dep/index.d.ts" {
		t.Errorf("references = %v", got)
	}
	if refs.Locations[2].Path != f.dep {
		t.Errorf("dependency path = %s", refs.Locations[2].Path)
	}
	if _, ok := f.m.External(f.dep); !ok {
		t.Error("the dependency cannot be read")
	}

	// Wrong requests.
	if _, err := f.m.Query(context.Background(), f.target, Query{Kind: KindDefinition, Path: "gone.go", Line: 1}); !errors.Is(err, ErrNoFile) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := f.m.Query(context.Background(), f.target, Query{Kind: KindDefinition, Path: "web/node_modules/dep/index.d.ts", Line: 1}); !errors.Is(err, ErrNoFile) {
		t.Errorf("a file through a dependency link: %v", err)
	}
	for _, q := range []Query{{Kind: "rename", Path: "main.go", Line: 1}, {Kind: KindHover, Path: "main.go"}, {Kind: KindHover, Path: "../x.go", Line: 1}, {Kind: KindHover, Path: "main.go", Line: 1, Character: -1}} {
		if _, err := f.m.Query(context.Background(), f.target, q); !errors.Is(err, ErrBadInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if a := f.query(t, Query{Kind: KindHover, Path: "README.md", Line: 1}); a.Unavailable == "" {
		t.Errorf("a file of no language: %+v", a)
	}

	// A crash is restarted on the next query; a second within two minutes
	// marks the language failed, with the server's stderr.
	crash := f.query(t, Query{Kind: KindDefinition, Path: "main.go", Line: 99, Character: 1})
	if !strings.Contains(crash.Unavailable, "stopped") {
		t.Fatalf("crash = %+v", crash)
	}
	waitFor(t, func() bool { return f.proc(t, Go) == nil })
	if again := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 4, Character: 1}); again.Hover == nil {
		t.Fatalf("after a crash = %+v", again)
	}
	f.clock.advance(time.Minute)
	f.query(t, Query{Kind: KindDefinition, Path: "main.go", Line: 99, Character: 1})
	failed := f.waitState(t, paths, Go, StateFailed)
	if !strings.Contains(failed.Detail, "boom: crashed on purpose") || !strings.HasPrefix(failed.Detail, "The Go language server stopped twice") {
		t.Errorf("failed detail = %q", failed.Detail)
	}
	if a := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 4, Character: 1}); !strings.HasPrefix(a.Unavailable, "The Go language server stopped twice") {
		t.Errorf("a failed language = %+v", a)
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func exitedWithin(t *testing.T, p *process) {
	t.Helper()
	select {
	case <-p.exited:
	case <-time.After(20 * time.Second):
		t.Fatal("the server did not exit")
	}
}

// An idle server is shut down, and the next query starts it again; starting
// more servers than allowed stops the least recently used.
func TestIdleShutdownAndProcessLimit(t *testing.T) {
	f := newFixture(t, Options{MaxProcesses: 1})
	f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1})
	first := f.proc(t, Go)
	f.clock.advance(9 * time.Minute)
	f.m.sweep()
	if f.proc(t, Go) != first {
		t.Fatal("stopped before it was idle")
	}
	f.clock.advance(time.Minute)
	f.m.sweep()
	exitedWithin(t, first)
	if code := first.cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("exit code %d: it was killed rather than shut down", code)
	}
	if f.proc(t, Go) != nil {
		t.Error("an idle server is still listed")
	}
	if a := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1}); a.Hover == nil {
		t.Fatalf("after idle = %+v", a)
	}
	second := f.proc(t, Go)
	if second == nil || second == first {
		t.Fatal("not started again")
	}
	// Rust's server needs a slot: Go's goes. Rust's settings are its own.
	hover := f.query(t, Query{Kind: KindHover, Path: "lib.rs", Line: 1})
	if hover.Hover == nil || !strings.Contains(hover.Hover.Markdown, `"buildScripts":{"enable":false}`) || !strings.Contains(hover.Hover.Markdown, `"procMacro":{"enable":false}`) || !strings.Contains(hover.Hover.Markdown, `"checkOnSave":false`) {
		t.Errorf("rust hover = %+v", hover.Hover)
	}
	if !strings.Contains(hover.Hover.Markdown, "RUSTUP_TOOLCHAIN=stable-test ") {
		t.Errorf("rust-analyzer runs without the person's toolchain: %q", hover.Hover.Markdown)
	}
	exitedWithin(t, second)
	if f.proc(t, Go) != nil || f.proc(t, Rust) == nil {
		t.Error("the limit was not kept")
	}
}

// Only MaxWorkspaces worktrees are kept; an evicted one is removed with its
// servers, and the clone no longer lists it.
func TestWorkspaceLimit(t *testing.T) {
	f := newFixture(t, Options{MaxWorkspaces: 1})
	f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1})
	firstDir := f.workspace(t).dir
	firstProc := f.proc(t, Go)
	write(t, filepath.Join(f.clone, "main.go"), "package main\n\nfunc main() {}\n")
	gitIn(t, f.clone, "commit", "-q", "-am", "Change")
	second := Target{Clone: f.clone, Repository: repository, Head: gitIn(t, f.clone, "rev-parse", "HEAD")}
	f.clock.advance(time.Second)
	// The first review was used a second ago: it is kept, and the second
	// waits.
	if a, err := f.m.Query(context.Background(), second, Query{Kind: KindHover, Path: "main.go", Line: 1}); err != nil || a.Unavailable != tooManyReviews {
		t.Fatalf("second head while the first is in use = %+v, %v", a, err)
	}
	if s := f.m.Status(second, []string{"main.go"}); s.Languages[0].State != StateUnavailable || s.Languages[0].Detail != tooManyReviews {
		t.Errorf("status = %+v", s)
	}
	f.clock.advance(keepUsed)
	if a, err := f.m.Query(context.Background(), second, Query{Kind: KindHover, Path: "main.go", Line: 1}); err != nil || a.Hover == nil {
		t.Fatalf("second head = %+v, %v", a, err)
	}
	exitedWithin(t, firstProc)
	waitFor(t, func() bool {
		_, err := os.Stat(firstDir)
		return os.IsNotExist(err)
	})
	if list := gitIn(t, f.clone, "worktree", "list"); strings.Contains(list, filepath.Base(firstDir)) {
		t.Errorf("the clone still lists the evicted worktree:\n%s", list)
	}
	// The first review again, once the second is idle: a new directory,
	// whatever the old one's removal is doing.
	f.clock.advance(keepUsed)
	if a := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1}); a.Hover == nil {
		t.Fatalf("first head again = %+v", a)
	}
	if again := f.workspace(t).dir; again == firstDir || filepath.Dir(again) != filepath.Dir(firstDir) {
		t.Errorf("the first review's directory is %s again", again)
	}
	// Leftovers of an earlier Manager are removed by the next.
	f.m.Close()
	f.m.mu.Lock()
	var dir string
	for _, w := range f.m.workspaces {
		dir = w.dir
	}
	f.m.mu.Unlock()
	next := New(Options{Dir: filepath.Dir(dir)})
	defer next.Close()
	waitFor(t, func() bool {
		_, err := os.Stat(dir)
		return os.IsNotExist(err)
	})
	if list := gitIn(t, f.clone, "worktree", "list"); strings.Contains(list, filepath.Base(dir)) {
		t.Errorf("the clone still lists the leftover worktree:\n%s", list)
	}
}

// A head the clone does not have, or a clone of another repository, is
// unavailable with the reason.
func TestUnavailableWorkspaces(t *testing.T) {
	f := newFixture(t, Options{})
	for target, want := range map[Target]string{
		{Clone: f.clone, Repository: repository, Head: strings.Repeat("a", 40)}: "does not have the pull request's head commit",
		{Clone: f.clone, Repository: "acme/other", Head: f.head}:                "none of the clone's remotes is acme/other",
		{Clone: f.clone, Repository: repository, Head: "main"}:                  "does not name its head commit",
	} {
		a, err := f.m.Query(context.Background(), target, Query{Kind: KindHover, Path: "main.go", Line: 1})
		if err != nil || !strings.Contains(a.Unavailable, want) {
			t.Errorf("%+v: %+v, %v; want %q", target, a, err, want)
		}
		status := f.m.Status(target, []string{"main.go"})
		if len(status.Languages) != 1 || status.Languages[0].State != StateUnavailable || !strings.Contains(status.Languages[0].Detail, want) {
			t.Errorf("%+v: status %+v", target, status)
		}
	}
}

// A server that counts positions in UTF-8 gets them converted both ways.
func TestUTF8Server(t *testing.T) {
	f := newFixture(t, Options{})
	t.Setenv("CODEINTEL_FAKE_ENCODING", "utf-8")
	// Line 4 is `	x := "é😀" + other()`; "other" starts at UTF-16 unit 14 and
	// byte 17.
	hover := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 4, Character: 14})
	if hover.Hover == nil || !strings.HasPrefix(hover.Hover.Markdown, "**fake** hover at 3:17") {
		t.Fatalf("hover = %+v", hover.Hover)
	}
	if r := hover.Hover.Range; r.Character != 14 || r.EndCharacter != 15 {
		t.Errorf("range = %+v", r)
	}
}

// A server that stops reading its input while it floods its output holds up
// neither the query (it times out), nor the status, the sweep or Close.
func TestServerThatStopsReading(t *testing.T) {
	f := newFixture(t, Options{})
	saved := shortTimeout
	shortTimeout = 2 * time.Second
	t.Cleanup(func() { shortTimeout = saved })
	t.Setenv("CODEINTEL_FAKE_FLOOD", "1")
	big := "package main\n\n// " + strings.Repeat("x", 4<<20) + "\n"
	write(t, filepath.Join(f.clone, "big.go"), big)
	gitIn(t, f.clone, "add", "big.go")
	gitIn(t, f.clone, "commit", "-q", "-m", "Big")
	f.head = gitIn(t, f.clone, "rev-parse", "HEAD")
	f.target.Head = f.head

	a := f.query(t, Query{Kind: KindHover, Path: "big.go", Line: 1})
	if a.Unavailable == "" {
		t.Fatalf("answer = %+v", a)
	}
	within := func(what string, do func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			do()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatalf("%s hung", what)
		}
	}
	within("Status", func() { f.m.Status(f.target, []string{"big.go"}) })
	within("sweep", f.m.sweep)
	within("Close", f.m.Close)
}

// A workspace that could not be prepared is prepared again once
// retryFailed has passed, so fetching the head fixes it, and it holds no
// place among MaxWorkspaces meanwhile.
func TestFailedWorkspaceIsRetried(t *testing.T) {
	f := newFixture(t, Options{MaxWorkspaces: 1})
	upstream := filepath.Join(t.TempDir(), "upstream")
	gitIn(t, filepath.Dir(upstream), "clone", "-q", f.clone, upstream)
	write(t, filepath.Join(upstream, "new.go"), "package main\n")
	gitIn(t, upstream, "add", "new.go")
	gitIn(t, upstream, "commit", "-q", "-m", "New")
	missing := Target{Clone: f.clone, Repository: repository, Head: gitIn(t, upstream, "rev-parse", "HEAD")}
	hover := Query{Kind: KindHover, Path: "main.go", Line: 1}

	if a, err := f.m.Query(context.Background(), missing, hover); err != nil || !strings.Contains(a.Unavailable, "does not have the pull request's head commit") {
		t.Fatalf("missing head = %+v, %v", a, err)
	}
	if a := f.query(t, hover); a.Hover == nil {
		t.Fatalf("another review while one failed = %+v", a)
	}
	gitIn(t, f.clone, "fetch", "-q", upstream, "HEAD")
	if a, _ := f.m.Query(context.Background(), missing, hover); !strings.Contains(a.Unavailable, "does not have") {
		t.Errorf("within the backoff = %+v", a)
	}
	f.clock.advance(retryFailed + keepUsed)
	if a, err := f.m.Query(context.Background(), missing, hover); err != nil || a.Hover == nil {
		t.Fatalf("after fetching = %+v, %v", a, err)
	}
	if s := f.m.Status(missing, []string{"main.go"}); s.Languages[0].State == StateUnavailable {
		t.Errorf("status after fetching = %+v", s)
	}
}

// With no server that can run, the status checks nothing out.
func TestStatusWithoutServersPreparesNothing(t *testing.T) {
	f := newFixture(t, Options{})
	f.m.locate = locator{lookPath: func(string) (string, error) { return "", exec.ErrNotFound }}
	status := f.m.Status(f.target, []string{"main.go", "lib.rs", "web/app.ts"})
	if len(status.Languages) != 3 {
		t.Fatalf("status = %+v", status)
	}
	for _, lang := range status.Languages {
		if lang.State != StateUnavailable || !strings.Contains(lang.Detail, "needs") {
			t.Errorf("%+v", lang)
		}
	}
	f.m.mu.Lock()
	n := len(f.m.workspaces)
	f.m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d workspaces", n)
	}
	if entries, _ := os.ReadDir(f.m.opts.Dir); len(entries) != 0 {
		t.Errorf("checked out %v", entries)
	}
}

// A server that is slow to start (here, reading the rustup toolchain) does
// not hold up the status or other queries.
func TestSlowStartHoldsNothingUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as rustup")
	}
	f := newFixture(t, Options{})
	bin := t.TempDir()
	write(t, filepath.Join(bin, "rustup"), "#!/bin/sh\nsleep 3\necho 'stable-slow (default)'\n")
	if err := os.Chmod(filepath.Join(bin, "rustup"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RUSTUP_TOOLCHAIN", "")
	f.m.rustup = ""
	f.m.rustOnce = sync.Once{}
	if a := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1}); a.Hover == nil {
		t.Fatalf("go = %+v", a)
	}
	rust := make(chan Answer, 1)
	go func() {
		a, _ := f.m.Query(context.Background(), f.target, Query{Kind: KindHover, Path: "lib.rs", Line: 1})
		rust <- a
	}()
	waitFor(t, func() bool {
		w := f.workspace(t)
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		lang := w.langs[Rust]
		return lang != nil && lang.starting != nil
	})
	began := time.Now()
	status := f.m.Status(f.target, []string{"main.go", "lib.rs"})
	if took := time.Since(began); took > time.Second {
		t.Errorf("the status took %s while rust-analyzer started", took)
	}
	if status.Languages[1].State != StateStarting {
		t.Errorf("rust = %+v", status.Languages[1])
	}
	if a := f.query(t, Query{Kind: KindHover, Path: "main.go", Line: 1}); a.Hover == nil {
		t.Errorf("go while rust starts = %+v", a)
	}
	if a := <-rust; a.Hover == nil || !strings.Contains(a.Hover.Markdown, "RUSTUP_TOOLCHAIN=stable-slow ") {
		t.Errorf("rust = %+v", a)
	}
}
