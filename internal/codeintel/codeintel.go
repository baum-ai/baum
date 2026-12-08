// Package codeintel answers go to definition, find references and hover for
// a review's head with real language servers: it checks the head out into a
// worktree of the clone, runs the server of each language there over stdio,
// and maps their answers to the review page's coordinates. See README.md.
package codeintel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/privatefs"
)

const (
	defaultIdleTimeout   = 10 * time.Minute
	defaultMaxProcesses  = 6
	defaultMaxWorkspaces = 3
	// keepUsed is how recently a workspace must have been used to be kept
	// when another review asks for one.
	keepUsed = 2 * time.Minute
	// retryFailed is how long a workspace that could not be prepared keeps
	// its reason before it is prepared again.
	retryFailed = 5 * time.Second
	// crashWindow is how soon a second crash marks a language failed.
	crashWindow = 2 * time.Minute
	// sweepInterval is how often idle servers are looked for.
	sweepInterval = time.Minute
)

// Timeouts of one query; tests shorten them.
var (
	shortTimeout      = 10 * time.Second
	referencesTimeout = 30 * time.Second
)

// Errors Query returns for a request it cannot answer.
var (
	// ErrBadInput is a query that is not well formed.
	ErrBadInput = errors.New("codeintel: bad query")
	// ErrNoFile is a path the review's head does not have as a file.
	ErrNoFile = errors.New("codeintel: no such file at the head")
)

var errTooLarge = errors.New("file too large")

const tooManyReviews = "Too many reviews are open for code intelligence; close one and try again"

// States a language reports.
const (
	StateInstalling  = "installing"
	StatePreparing   = "preparing"
	StateStarting    = "starting"
	StateIndexing    = "indexing"
	StateReady       = "ready"
	StateUnavailable = "unavailable"
	StateFailed      = "failed"
)

// Query kinds.
const (
	KindDefinition     = "definition"
	KindTypeDefinition = "typeDefinition"
	KindImplementation = "implementation"
	KindReferences     = "references"
	KindHover          = "hover"
)

var methods = map[string]string{
	KindDefinition:     "textDocument/definition",
	KindTypeDefinition: "textDocument/typeDefinition",
	KindImplementation: "textDocument/implementation",
	KindReferences:     "textDocument/references",
	KindHover:          "textDocument/hover",
}

// Options configure a Manager.
type Options struct {
	// Dir holds the workspaces; it is created, private. Whatever an earlier
	// Manager left there is removed.
	Dir string
	// ServersDir holds language servers downloaded by the app (e.g.
	// <state>/language-servers). It is searched after $BAUM_LANGUAGE_SERVERS
	// and bundled app resources, and before PATH. Unlike Dir, it persists
	// across restarts.
	ServersDir string
	// Log receives what goes wrong; nil discards it.
	Log *slog.Logger
	// IdleTimeout stops a server no query used for that long (10 minutes).
	// MaxProcesses and MaxWorkspaces bound the servers running and the
	// worktrees kept (6 and 3); the least recently used goes first.
	IdleTimeout   time.Duration
	MaxProcesses  int
	MaxWorkspaces int
}

// Target is the review a request is about: the clone holding it, the pull
// request's repository ("owner/name") and its head commit.
type Target struct {
	Clone      string
	Repository string
	Head       string
}

// Query asks about the symbol at a position of a file at the head. Line is
// 1-based; Character counts UTF-16 code units from the line's start.
type Query struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Character int    `json:"character"`
}

// Answer is a query's answer: Locations for the location kinds, Hover for
// hover, or Unavailable with a reason for people (Missing when the server
// binary or its required toolchain is absent so the UI can link to Settings).
type Answer struct {
	Kind        string
	Locations   []Location
	Truncated   bool
	Hover       *Hover
	Unavailable string
	Missing     bool
}

// MarshalJSON writes {"unavailable":...,"missing":true?}, {"hover":...|null} or
// {"locations":[...],"truncated":bool}.
func (a Answer) MarshalJSON() ([]byte, error) {
	switch {
	case a.Unavailable != "":
		return json.Marshal(struct {
			Unavailable string `json:"unavailable"`
			Missing     bool   `json:"missing,omitempty"`
		}{a.Unavailable, a.Missing})
	case a.Kind == KindHover:
		return json.Marshal(struct {
			Hover *Hover `json:"hover"`
		}{a.Hover})
	}
	locations := a.Locations
	if locations == nil {
		locations = []Location{}
	}
	return json.Marshal(struct {
		Locations []Location `json:"locations"`
		Truncated bool       `json:"truncated"`
	}{locations, a.Truncated})
}

// Status is the state of each language among a review's changed files.
type Status struct {
	Head      string           `json:"head"`
	Languages []LanguageStatus `json:"languages"`
}

// LanguageStatus is one language's state; Detail says why it is
// unavailable or failed. Missing is true when the server binary or its
// required toolchain is missing on this computer (so Settings can set it up).
type LanguageStatus struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// Manager runs the language servers of the reviews being read. Create it
// with New and Close it when the daemon stops.
type Manager struct {
	opts   Options
	log    *slog.Logger
	locate locator
	now    func() time.Time
	life   context.Context
	stop   context.CancelFunc
	allow  *allowlist

	goOnce     sync.Once
	goroot     string
	gomodcache string
	rustOnce   sync.Once
	rustup     string
	home       string

	mu         sync.Mutex
	workspaces map[string]*workspace
	installs   map[string]*installState
	installer  *serverInstaller
	closed     bool
	wg         sync.WaitGroup
	// cleaned is closed once an earlier Manager's leftovers are removed;
	// no workspace is checked out before.
	cleaned chan struct{}
}

// New returns a Manager. It starts nothing until asked.
func New(opts Options) *Manager {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}
	if opts.MaxProcesses <= 0 {
		opts.MaxProcesses = defaultMaxProcesses
	}
	if opts.MaxWorkspaces <= 0 {
		opts.MaxWorkspaces = defaultMaxWorkspaces
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	m := &Manager{opts: opts, log: log, locate: defaultLocator(opts.ServersDir), now: time.Now,
		allow: newAllowlist(), workspaces: map[string]*workspace{}, installs: map[string]*installState{},
		installer: defaultServerInstaller(), cleaned: make(chan struct{})}
	m.home, _ = os.UserHomeDir()
	m.life, m.stop = context.WithCancel(context.Background())
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		defer close(m.cleaned)
		cleanLeftovers(opts.Dir)
	}()
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.sweep()
			case <-m.life.Done():
				return
			}
		}
	}()
	return m
}

// Close kills every server and waits for them and for work in flight. The
// worktrees stay until the next Manager removes them.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	for _, w := range m.workspaces {
		for _, lang := range w.langs {
			if lang.proc != nil {
				lang.proc.kill()
			}
		}
	}
	m.mu.Unlock()
	m.stop()
	m.wg.Wait()
}

// Status reports each language among paths, the review's changed files, and
// warms them up: it starts preparing the workspace and, once it is ready,
// the servers.
func (m *Manager) Status(t Target, paths []string) Status {
	status := Status{Head: t.Head, Languages: []LanguageStatus{}}
	ids := Languages(paths)
	if len(ids) == 0 {
		return status
	}
	// Only a language whose server can run here needs the checkout.
	binaries := map[string]string{}
	missing := map[string]string{}
	installing := map[string]bool{}
	for _, id := range ids {
		if m.isInstalling(id) {
			installing[id] = true
			continue
		}
		binaries[id], missing[id] = m.locate.command(serverByID(id))
	}
	var w *workspace
	var reason string
	if slices.ContainsFunc(ids, func(id string) bool { return !installing[id] && missing[id] == "" }) {
		w, reason = m.workspace(t)
	}
	for _, id := range ids {
		s := serverByID(id)
		entry := LanguageStatus{ID: s.id, Label: s.label}
		switch {
		case installing[id]:
			entry.State = StateInstalling
		case missing[id] != "":
			entry.State, entry.Detail, entry.Missing = StateUnavailable, missing[id], true
		default:
			entry.State, entry.Detail = m.languageState(w, reason, s, binaries[id])
		}
		status.Languages = append(status.Languages, entry)
	}
	return status
}

func (m *Manager) languageState(w *workspace, reason string, s *server, binary string) (string, string) {
	switch {
	case reason != "":
		return StateUnavailable, reason
	case !w.prepared():
		return StatePreparing, ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if w.reason != "" {
		return StateUnavailable, w.reason
	}
	if m.closed || w.evicted {
		return StateUnavailable, "code intelligence has stopped"
	}
	lang := w.lang(s.id)
	if lang.failed != "" {
		return StateFailed, lang.failed
	}
	p := lang.proc
	if p == nil {
		if lang.starting == nil {
			// Warm it up without waiting for it.
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				_, _ = m.process(w, s, binary)
			}()
		}
		return StateStarting, ""
	}
	switch {
	case !p.ready():
		return StateStarting, ""
	case p.indexing():
		return StateIndexing, ""
	}
	return StateReady, ""
}

func (w *workspace) lang(id string) *language {
	lang := w.langs[id]
	if lang == nil {
		lang = &language{}
		w.langs[id] = lang
	}
	return lang
}

// workspace finds or creates the workspace of t, or says why there can be
// none.
func (m *Manager) workspace(t Target) (*workspace, string) {
	if t.Clone == "" || !headPattern.MatchString(t.Head) {
		return nil, "the review does not name its head commit"
	}
	key := workspaceKey(t.Clone, t.Head)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, "code intelligence has stopped"
	}
	now := m.now()
	for k, w := range m.workspaces {
		// A workspace that could not be prepared (a head the clone lacked,
		// say) is prepared again once retryFailed has passed, so a fetch
		// fixes it; until then its reason stands, so status polls do not
		// run git each time.
		if w.failed() && now.Sub(w.failedAt) >= retryFailed {
			delete(m.workspaces, k)
			w.evicted = true
		}
	}
	if w := m.workspaces[key]; w != nil {
		w.lastUsed = now
		return w, ""
	}
	if m.countLocked() >= m.opts.MaxWorkspaces {
		oldest := m.oldestLocked()
		if oldest != nil && m.now().Sub(oldest.lastUsed) < keepUsed {
			return nil, tooManyReviews
		}
		m.evictLocked(oldest)
	}
	if err := privatefs.MkdirAll(m.opts.Dir); err != nil {
		m.log.Warn("code intelligence cannot create its directory", "dir", m.opts.Dir, "err", err)
		return nil, "code intelligence cannot create its directory"
	}
	// Each workspace gets a directory of its own, so one being removed
	// never races one being added for the same review.
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	w := &workspace{key: key, dir: filepath.Join(m.opts.Dir, key+"-"+hex.EncodeToString(suffix)), clone: t.Clone, head: t.Head,
		ready: make(chan struct{}), lastUsed: m.now(), langs: map[string]*language{}}
	m.workspaces[key] = w
	m.wg.Add(1)
	go m.prepare(w, t.Repository)
	return w, ""
}

// countLocked is the number of workspaces that count towards
// MaxWorkspaces: all but those whose preparation failed, which hold no
// checkout. The caller holds m.mu.
func (m *Manager) countLocked() int {
	n := 0
	for _, w := range m.workspaces {
		if !w.failed() {
			n++
		}
	}
	return n
}

// oldestLocked is the least recently used workspace with a checkout. The
// caller holds m.mu.
func (m *Manager) oldestLocked() *workspace {
	var oldest *workspace
	for _, w := range m.workspaces {
		if w.failed() {
			continue
		}
		if oldest == nil || w.lastUsed.Before(oldest.lastUsed) {
			oldest = w
		}
	}
	return oldest
}

// evictLocked removes a workspace, stopping its servers. The caller holds
// m.mu.
func (m *Manager) evictLocked(oldest *workspace) {
	if oldest == nil {
		return
	}
	delete(m.workspaces, oldest.key)
	oldest.evicted = true
	for _, lang := range oldest.langs {
		if lang.proc != nil {
			lang.proc.stop()
		}
	}
	if oldest.prepared() {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.waitStopped(oldest)
			m.removeWorkspace(oldest)
		}()
	}
	// One still preparing removes itself when it is done.
}

// waitStopped waits for a workspace's servers to exit, at most stopGrace
// and a little more.
func (m *Manager) waitStopped(w *workspace) {
	m.mu.Lock()
	var exited []chan struct{}
	for _, lang := range w.langs {
		if lang.proc != nil {
			exited = append(exited, lang.proc.exited)
		}
	}
	m.mu.Unlock()
	deadline := time.After(stopGrace + time.Second)
	for _, ch := range exited {
		select {
		case <-ch:
		case <-deadline:
			return
		}
	}
}

// makeRoomLocked stops the least recently used servers until another may
// start within MaxProcesses; servers still starting count but cannot be
// stopped. The caller holds m.mu.
func (m *Manager) makeRoomLocked() {
	for {
		var oldest *process
		running := 0
		for _, other := range m.workspaces {
			for _, lang := range other.langs {
				if lang.starting != nil {
					running++
				}
				p := lang.proc
				if p == nil {
					continue
				}
				running++
				if oldest == nil || p.used().Before(oldest.used()) {
					oldest = p
				}
			}
		}
		if running < m.opts.MaxProcesses || oldest == nil {
			return
		}
		oldest.stop()
		oldest.ws.langs[oldest.srv.id].proc = nil
	}
}

func (p *process) used() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastUsed
}

func (p *process) touch(now time.Time) {
	p.mu.Lock()
	p.lastUsed = now
	p.mu.Unlock()
}

// sweep stops the servers idle for IdleTimeout.
func (m *Manager) sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	now := m.now()
	for _, w := range m.workspaces {
		for _, lang := range w.langs {
			if p := lang.proc; p != nil && now.Sub(p.used()) >= m.opts.IdleTimeout {
				p.stop()
				lang.proc = nil
			}
		}
	}
}

// Query answers q about t's head. It waits, within the query's timeout, for
// the workspace and the server to be ready. A query that cannot be answered
// here (no server for the language, a workspace that cannot be prepared, a
// server that failed) is an Answer with Unavailable; ErrBadInput and
// ErrNoFile are for requests that are wrong.
func (m *Manager) Query(ctx context.Context, t Target, q Query) (Answer, error) {
	method, ok := methods[q.Kind]
	if !ok || !repoPath(q.Path) || q.Line < 1 || q.Character < 0 {
		return Answer{}, ErrBadInput
	}
	timeout := shortTimeout
	if q.Kind == KindReferences {
		timeout = referencesTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unavailable := func(reason string) (Answer, error) { return Answer{Kind: q.Kind, Unavailable: reason}, nil }
	s := serverFor(q.Path)
	if s == nil {
		return unavailable("There is no code intelligence for this kind of file")
	}
	if m.isInstalling(s.id) {
		return unavailable("The " + s.label + " language server is installing")
	}
	binary, missing := m.locate.command(s)
	if missing != "" {
		return Answer{Kind: q.Kind, Unavailable: missing, Missing: true}, nil
	}
	w, reason := m.workspace(t)
	if reason != "" {
		return unavailable(reason)
	}
	select {
	case <-w.ready:
	case <-ctx.Done():
		return m.timedOut(ctx, "The review's files are still being prepared")
	}
	m.mu.Lock()
	reason, top, deps := w.reason, w.cloneTop, w.deps
	m.mu.Unlock()
	if reason != "" {
		return unavailable(reason)
	}
	abs, text, err := headFile(w.dir, q.Path)
	if err != nil {
		return Answer{}, err
	}

	p, reason := m.process(w, s, binary)
	if reason != "" {
		return unavailable(reason)
	}
	select {
	case <-p.initialized:
		if p.initErr != nil {
			return unavailable("The " + s.label + " language server did not start")
		}
	case <-ctx.Done():
		return m.timedOut(ctx, "The "+s.label+" language server is still starting")
	}
	if err := p.open(ctx, q.Path, abs, text); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// A server that does not read the file in time is stuck.
			m.log.Info("a language server stopped reading its input", "server", s.binary)
			p.kill()
		}
		if ctx.Err() != nil {
			return m.timedOut(ctx, "The "+s.label+" language server took too long to answer")
		}
		return unavailable("The " + s.label + " language server stopped")
	}
	lines := strings.Split(text, "\n")
	character := q.Character
	if q.Line-1 < len(lines) {
		character = toEncoding(strings.TrimSuffix(lines[q.Line-1], "\r"), q.Character, p.encoding)
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": pathURI(abs)},
		"position":     map[string]any{"line": q.Line - 1, "character": character},
	}
	if q.Kind == KindReferences {
		params["context"] = map[string]any{"includeDeclaration": true}
	}
	var raw json.RawMessage
	err = p.conn.Call(ctx, method, params, &raw)
	p.touch(m.now())
	switch {
	case errors.Is(err, errClosed):
		return unavailable("The " + s.label + " language server stopped; try again")
	case ctx.Err() != nil:
		return m.timedOut(ctx, "The "+s.label+" language server took too long to answer")
	case err != nil:
		var rerr *rpcError
		if errors.As(err, &rerr) {
			// A server that cannot answer here (no symbol, a request it
			// does not support) answers nothing.
			if q.Kind == KindHover {
				return Answer{Kind: q.Kind}, nil
			}
			return Answer{Kind: q.Kind, Locations: []Location{}}, nil
		}
		return Answer{}, err
	}
	m.goEnv()
	root, _ := filepath.EvalSymlinks(w.dir)
	mp := mapper{places: newPlaces(w.dir, top, m.home, m.goroot), worktree: w.dir, root: root,
		trusted: m.trusted(top, deps), encoding: p.encoding, lines: fileLines{}}
	if q.Kind == KindHover {
		for i, line := range lines {
			lines[i] = strings.TrimSuffix(line, "\r")
		}
		return Answer{Kind: q.Kind, Hover: mp.hover(raw, lines)}, nil
	}
	locations, truncated := mp.locations(raw, q.Path)
	for _, loc := range locations {
		if loc.Where != WhereRepo && loc.readable {
			m.allow.add(loc.Path, m.now())
		}
	}
	return Answer{Kind: q.Kind, Locations: locations, Truncated: truncated}, nil
}

// timedOut is the answer for a query whose time ran out, or the caller's
// error when the caller went away.
func (m *Manager) timedOut(ctx context.Context, reason string) (Answer, error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return Answer{}, ctx.Err()
	}
	return Answer{Unavailable: reason}, nil
}

// process is the running server of s in w, started when there is none. The
// start (reading the person's toolchain, running the binary) happens outside
// m.mu, with the language marked starting so no other request starts it too.
func (m *Manager) process(w *workspace, s *server, binary string) (*process, string) {
	for {
		m.mu.Lock()
		if m.closed || w.evicted {
			m.mu.Unlock()
			return nil, "code intelligence has stopped"
		}
		lang := w.lang(s.id)
		if lang.failed != "" {
			m.mu.Unlock()
			return nil, lang.failed
		}
		if p := lang.proc; p != nil {
			p.touch(m.now())
			m.mu.Unlock()
			return p, ""
		}
		if wait := lang.starting; wait != nil {
			m.mu.Unlock()
			<-wait
			continue
		}
		m.makeRoomLocked()
		starting := make(chan struct{})
		lang.starting = starting
		// Close waits for the start, and the processes' own goroutines
		// are added while this count is held.
		m.wg.Add(1)
		m.mu.Unlock()

		p, err := m.startProcess(w, s, binary, m.serverEnv(s))

		m.mu.Lock()
		lang.starting = nil
		close(starting)
		if err == nil && (m.closed || w.evicted) {
			p.kill()
			p, err = nil, errors.New("code intelligence has stopped")
		}
		if err == nil {
			lang.proc = p
		} else if !m.closed && !w.evicted {
			lang.failed = "The " + s.label + " language server could not start: " + err.Error()
		}
		m.mu.Unlock()
		m.wg.Done()
		if err != nil {
			m.log.Warn("a language server could not start", "server", binary, "err", err)
			return nil, "The " + s.label + " language server could not start"
		}
		return p, ""
	}
}

// headFile reads a repository file from the worktree, refusing anything that
// is not a regular file inside it.
func headFile(worktree, rel string) (string, string, error) {
	abs := filepath.Join(worktree, filepath.FromSlash(rel))
	root, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		return "", "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", ErrNoFile
	}
	if _, inside := within(root, resolved); !inside {
		return "", "", ErrNoFile
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", ErrNoFile
	}
	data, err := readCapped(resolved, maxReadBytes)
	if errors.Is(err, errTooLarge) {
		return "", "", ErrNoFile
	}
	if err != nil {
		return "", "", err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", "", ErrNoFile
	}
	return abs, strings.ToValidUTF8(string(data), "�"), nil
}

// goEnv reads GOROOT and GOMODCACHE once, to show the standard library's
// paths as such and to read the files of both.
func (m *Manager) goEnv() {
	m.goOnce.Do(func() {
		if m.goroot != "" {
			return
		}
		m.goroot, m.gomodcache = os.Getenv("GOROOT"), os.Getenv("GOMODCACHE")
		goCmd, err := exec.LookPath("go")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(m.life, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, goCmd, "env", "GOROOT", "GOMODCACHE")
		// Outside any module, and with the installed toolchain only.
		cmd.Dir = os.TempDir()
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
		if out, err := cmd.Output(); err == nil {
			if lines := strings.Split(strings.TrimSpace(string(out)), "\n"); len(lines) == 2 {
				m.goroot, m.gomodcache = strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
			}
		}
	})
}

// rustToolchain is the person's own rustup toolchain, read once: their
// RUSTUP_TOOLCHAIN, else rustup's default. rust-analyzer runs with it, so a
// rust-toolchain file cannot pick a toolchain (and its programs) for it. It
// is "" without rustup.
func (m *Manager) rustToolchain() string {
	m.rustOnce.Do(func() {
		if m.rustup != "" {
			return
		}
		if v := os.Getenv("RUSTUP_TOOLCHAIN"); v != "" {
			m.rustup = v
			return
		}
		rustup, err := exec.LookPath("rustup")
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(m.life, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, rustup, "default")
		cmd.Dir = os.TempDir()
		cmd.Env = append(os.Environ(), "RUSTUP_AUTO_INSTALL=0")
		if out, err := cmd.Output(); err == nil {
			m.rustup = parseToolchain(string(out))
		}
	})
	return m.rustup
}

var toolchainPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// parseToolchain reads the toolchain name rustup default prints, such as
// "stable-aarch64-apple-darwin (default)".
func parseToolchain(out string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 || !toolchainPattern.MatchString(fields[0]) {
		return ""
	}
	return fields[0]
}

// serverEnv is the environment a server runs with: the daemon's, the
// server's own settings, and for gopls no VCS stamping (GOFLAGS keeps the
// person's flags), for rust-analyzer the person's own toolchain.
func (m *Manager) serverEnv(s *server) []string {
	env := append(os.Environ(), s.env...)
	switch s.id {
	case Go:
		env = append(env, "GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -buildvcs=false"))
	case Rust:
		if toolchain := m.rustToolchain(); toolchain != "" {
			env = append(env, "RUSTUP_TOOLCHAIN="+toolchain)
		}
	}
	return env
}

// trusted are the directories outside the repository whose files a
// location may be read from, links resolved: the workspace's linked
// dependencies, Go's GOROOT and module cache, cargo's registry and git
// checkouts, rustup's toolchains and tsgo's own directory (its lib files).
func (m *Manager) trusted(top string, deps []string) []string {
	m.goEnv()
	cargo := os.Getenv("CARGO_HOME")
	if cargo == "" && m.home != "" {
		cargo = filepath.Join(m.home, ".cargo")
	}
	rustup := os.Getenv("RUSTUP_HOME")
	if rustup == "" && m.home != "" {
		rustup = filepath.Join(m.home, ".rustup")
	}
	var dirs []string
	for _, dep := range deps {
		dirs = append(dirs, filepath.Join(top, filepath.FromSlash(dep)))
	}
	dirs = append(dirs, m.goroot, m.gomodcache)
	if cargo != "" {
		dirs = append(dirs, filepath.Join(cargo, "registry"), filepath.Join(cargo, "git"))
	}
	if rustup != "" {
		dirs = append(dirs, filepath.Join(rustup, "toolchains"))
	}
	if tsgo := m.locate.find("tsgo"); tsgo != "" {
		dirs = append(dirs, filepath.Dir(tsgo))
	}
	var resolved []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			resolved = append(resolved, r)
		}
	}
	return resolved
}

// External reads a file outside the repository that a query returned as a
// dependency or external location within the last hour. ok is false for any
// other path.
func (m *Manager) External(p string) (locallink.FileResult, bool) {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || !m.allow.allowed(p, m.now()) {
		return locallink.FileResult{}, false
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return locallink.FileResult{Code: locallink.CodeNotAFile}, true
	}
	data, err := readCapped(p, locallink.MaxFileBytes+1)
	if err != nil && !errors.Is(err, errTooLarge) {
		return locallink.FileResult{Code: locallink.CodeError}, true
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return locallink.FileResult{Code: locallink.CodeNoText}, true
	}
	truncated := len(data) > locallink.MaxFileBytes
	if truncated {
		data = data[:locallink.MaxFileBytes]
	}
	return locallink.FileResult{Available: true, Content: strings.ToValidUTF8(string(data), ""), Truncated: truncated}, true
}
