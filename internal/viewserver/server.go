// Package viewserver serves the embedded review viewer and one review document
// on a loopback address.
//
// The server only ever serves the embedded app and the single document it was
// given; request paths never reach the file system. It never fetches anything.
// The one thing it computes from this machine is GET /api/sessions, the
// sessions linked to the document's pull request, through the function a host
// supplies in Options.Sessions, GET /api/sessions/{id}, the redacted
// transcript of one of them, GET /api/patch, the patch of one file the
// document cites, through Options.Patch, and GET /api/commit and
// GET /api/commit-patch, one linked commit's message, changed files and file
// patches, through Options.Commit and Options.CommitPatch, GET /api/file,
// one file the document cites as it is at the head, through Options.File, and
// the code intelligence routes (intel.go): GET /api/intel/status and
// POST /api/intel/query through Options.IntelStatus and Options.IntelQuery,
// GET /api/intel/file, any file at the head, through Options.File, and
// GET /api/intel/external, a file outside the repository an answer named,
// through Options.IntelExternal.
// Host checking, security headers and routing are fixed here; a host such as
// the daemon's app server extends it through Mux and Use.
package viewserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/transcript"
	"github.com/baum-ai/baum/internal/viewer"
	"github.com/baum-ai/baum/review"
)

// MaxDocumentBytes is the largest document the server accepts, at start-up and
// when a watched file changes. Reviews are far smaller; the cap keeps a wrong
// file from filling memory.
const MaxDocumentBytes = 32 << 20

const (
	defaultPollInterval = 500 * time.Millisecond
	defaultPingInterval = 20 * time.Second
	shutdownGrace       = 3 * time.Second
)

// contentSecurityPolicy lets the page load only same-origin resources and
// blocks framing, plugins and form posts. The built app has no inline code.
const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'"

// Options configures a Server.
type Options struct {
	// Path is the document file. It is read at New; with Watch it is polled
	// for changes. Exactly one of Path and Document must be set.
	Path string
	// Document is a fixed document, such as the sample. It cannot be watched.
	Document []byte
	// Watch reloads the viewer when the file at Path changes.
	Watch bool
	// Validate returns the findings for a document. They are printed to Warn
	// each time a document is loaded; the document is served either way.
	Validate func(document []byte) []string
	// Warn receives warnings. It defaults to discarding them.
	Warn io.Writer
	// Assets is the app to serve, with index.html at its root. It defaults to
	// the embedded viewer.
	Assets fs.FS
	// Sample marks the document as the built-in sample, which belongs to no
	// clone: /api/sessions then answers that sessions are unavailable.
	Sample bool
	// Sessions links the sessions on this machine to the document's pull
	// request. It is called on the first request for /api/sessions, never at
	// start-up, and its available answers are kept for at most a minute, or until
	// invalidation or a change to the document's repository, head or base. Unset, /api/sessions is unavailable.
	Sessions SessionsFunc
	// Patch reads one file's patch of the document's pull request from this
	// machine, for GET /api/patch. It is called when a file's patch is first
	// asked for, never at start-up. Unset, every patch is unavailable.
	Patch PatchFunc
	// Commit and CommitPatch read one linked commit's message and changed
	// files, and one of those files' patch, for GET /api/commit and
	// GET /api/commit-patch. They are called on demand, only for a commit
	// GET /api/commits lists. Unset, every commit is unavailable.
	Commit      CommitFunc
	CommitPatch CommitPatchFunc
	// File reads one file at the document's head from this machine, for
	// GET /api/file, only for a path the document cites, and for
	// GET /api/intel/file, for any path. It is called on demand. Unset,
	// every file is unavailable.
	File FileFunc
	// Media reads one image or video the document cites, at its head or at
	// the commit its patches start from, for GET /api/media. It is called on
	// demand. Unset, there are none.
	Media MediaFunc
	// IntelStatus, IntelQuery and IntelExternal answer the code
	// intelligence routes: GET /api/intel/status, POST /api/intel/query and
	// GET /api/intel/external. Unset, and for the sample, code intelligence
	// is unavailable.
	IntelStatus   IntelStatusFunc
	IntelQuery    IntelQueryFunc
	IntelExternal IntelExternalFunc
	// CustomProperties reads the CSS custom properties of the style files at
	// the document's head, for GET /api/css-variables. It is called on
	// demand. Unset, there are none.
	CustomProperties CustomPropertiesFunc
	// Versions reads another saved version of the document's pull request,
	// for GET /api/patch?version=. Unset, only the served document's version
	// has patches.
	Versions VersionsFunc
	// Home is the user's home directory, written as ~ in the transcripts
	// GET /api/sessions/{id} serves. It defaults to os.UserHomeDir, else the
	// account's home directory.
	Home string
	// PollInterval is how often a watched file is checked; it defaults to
	// 500ms. PingInterval is how often an idle event stream sends a comment
	// line; it defaults to 20s.
	PollInterval time.Duration
	PingInterval time.Duration
}

// Review names the pull request a document reviews.
type Review struct {
	Repository  string
	PullRequest int
	Head, Base  string
	// MergeBase is the merge base the document records, when it does.
	MergeBase string
	// Version is the document's review version.
	Version int
}

// SessionsFunc links local sessions to a pull request. It may run twice at
// once when the document changes during a computation, and it should stop
// when ctx ends.
type SessionsFunc func(ctx context.Context, review Review) (locallink.Result, error)

// Server serves the viewer and a document. Create it with New, call Listen,
// then Serve.
type Server struct {
	opts   Options
	mux    *http.ServeMux
	chain  []func(http.Handler) http.Handler
	assets fs.FS

	mu       sync.RWMutex
	document []byte
	// etag names document, the served bytes, for If-None-Match.
	etag   string
	review Review
	hub    hub
	// paths are the paths of the document's cited hunks, versions the other
	// saved versions read for /api/patch, and patches its answers; all are
	// replaced with the document.
	paths      map[string]struct{}
	versions   map[int]*patchVersion
	patches    *patchCache
	patchSlots chan struct{}

	// commits are the answers of /api/commit and /api/commit-patch for it,
	// replaced with the document too. They share patchSlots.
	commits *patchCache

	// files are the paths GET /api/file may read (locallink.CitedFiles) and its
	// answers, replaced with the document too. They share patchSlots.
	files     map[string]struct{}
	fileReads *patchCache
	// intelReads share a GET /api/intel/file read while it runs and keep
	// nothing after: any file at the head may be asked for.
	intelReads *patchCache

	// customProperties is the answer of GET /api/css-variables, replaced with
	// the document too. It shares patchSlots.
	customProperties *patchCache

	// sessions is the answer for /api/sessions, computed on demand.
	sessionsMu       sync.Mutex
	sessions         *sessionsEntry
	sessionsClosed   bool
	sessionsRevision uint64
	compute          sync.WaitGroup
	// render writes transcripts, with the home directory as ~.
	render *transcript.Renderer
	// life ends when the server stops, and bounds sessions computations,
	// which outlive the request that started them.
	life       context.Context
	lifeCancel context.CancelFunc

	// baseline is the file as it was when the served document was read, so the
	// watcher compares against what is actually being served, and hash is the
	// file's content then. Only a document file has them.
	baseline fs.FileInfo
	hash     [sha256.Size]byte

	listener net.Listener
	allowed  map[string]bool
	done     chan struct{}
	stop     sync.Once
	serving  atomic.Bool
}

// New loads the document and returns a server that is not yet listening.
func New(opts Options) (*Server, error) {
	if (opts.Path == "") == (opts.Document == nil) {
		return nil, errors.New("viewserver: set exactly one of Path and Document")
	}
	if opts.Watch && opts.Path == "" {
		return nil, errors.New("viewserver: only a document file can be watched")
	}
	if opts.Warn == nil {
		opts.Warn = io.Discard
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	if opts.PingInterval <= 0 {
		opts.PingInterval = defaultPingInterval
	}
	s := &Server{opts: opts, assets: opts.Assets, done: make(chan struct{})}
	s.render = transcript.NewRenderer(opts.Home)
	s.life, s.lifeCancel = context.WithCancel(context.Background())
	if s.assets == nil {
		s.assets = viewer.Assets()
	}
	s.hub.subscribers = map[chan struct{}]struct{}{}

	document := opts.Document
	// The served bytes replace the given ones, which are not kept.
	s.opts.Document = nil
	if opts.Path != "" {
		// Stat first: a save after this point differs from the baseline.
		s.baseline, _ = os.Stat(opts.Path)
		loaded, err := LoadDocument(opts.Path)
		if err != nil {
			return nil, err
		}
		document = loaded
		s.hash = sha256.Sum256(document)
	} else if !isJSON(document) {
		return nil, errors.New("viewserver: the document is not valid JSON")
	}
	s.review, s.paths = parseDocument(document)
	s.files = locallink.CitedFiles(document)
	s.document = Served(document)
	s.etag = entityTag(s.document)
	s.patches = &patchCache{jobs: map[string]*patchJob{}}
	s.commits = &patchCache{jobs: map[string]*patchJob{}}
	s.fileReads = &patchCache{jobs: map[string]*patchJob{}}
	s.intelReads = &patchCache{jobs: map[string]*patchJob{}}
	s.customProperties = &patchCache{jobs: map[string]*patchJob{}}
	s.patchSlots = make(chan struct{}, maxConcurrentPatches)

	s.mux = http.NewServeMux()
	s.mux.HandleFunc("GET /api/document", s.handleDocument)
	s.mux.HandleFunc("GET /api/health", handleHealth)
	s.mux.HandleFunc("GET /api/events", s.handleEvents)
	s.mux.HandleFunc("GET /api/sessions", s.handleSessions)
	s.mux.HandleFunc("GET /api/commits", s.handleCommits)
	s.mux.HandleFunc("GET /api/sessions/{id}", s.handleTranscript)
	s.mux.HandleFunc("GET /api/patch", s.handlePatch)
	s.mux.HandleFunc("GET /api/commit", s.handleCommit)
	s.mux.HandleFunc("GET /api/commit-patch", s.handleCommitPatch)
	s.mux.HandleFunc("GET /api/file", s.handleFile)
	s.mux.HandleFunc("GET /api/media", s.handleMedia)
	s.mux.HandleFunc("GET /api/intel/status", s.handleIntelStatus)
	s.mux.HandleFunc("POST /api/intel/query", s.handleIntelQuery)
	s.mux.HandleFunc("GET /api/intel/file", s.handleIntelFile)
	s.mux.HandleFunc("GET /api/intel/external", s.handleIntelExternal)
	s.mux.HandleFunc("GET /api/css-variables", s.handleCustomProperties)
	s.mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	s.mux.HandleFunc("GET /", s.handleAsset)
	return s, nil
}

// Mux returns the router, so a host can add routes before Serve. Its routes sit
// behind the host check and the security headers.
func (s *Server) Mux() *http.ServeMux { return s.mux }

// Use adds middleware that wraps the router, inside the host check, for
// example authentication. The first one added is the outermost. Add it before
// Serve: the chain is fixed when Serve starts, so a later call panics rather
// than being silently ignored.
func (s *Server) Use(middleware func(http.Handler) http.Handler) {
	if s.serving.Load() {
		panic("viewserver: Use after Serve")
	}
	s.chain = append(s.chain, middleware)
}

// Listen binds 127.0.0.1 on port, or on a free port when port is 0, and returns
// the viewer's URL. Once it has the port, it prints the findings for the
// initial document.
func (s *Server) Listen(port int) (string, error) {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	s.listener = listener
	actual := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	s.allowed = map[string]bool{"127.0.0.1:" + actual: true, "localhost:" + actual: true}
	s.warnFindings(s.current())
	return "http://127.0.0.1:" + actual + "/", nil
}

// Serve serves until ctx is cancelled, then shuts down gracefully: event
// streams end at once and requests in flight get a short grace period. It
// returns nil after a clean shutdown, and only once the shutdown and the file
// watcher have finished.
func (s *Server) Serve(ctx context.Context) error {
	if s.listener == nil {
		return errors.New("viewserver: Serve before Listen")
	}
	s.serving.Store(true)
	var handler http.Handler = s.mux
	for i := len(s.chain) - 1; i >= 0; i-- {
		handler = s.chain[i](handler)
	}
	srv := &http.Server{
		Handler:           s.secure(handler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Serve also stops its helpers when srv.Serve fails on its own.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var helpers sync.WaitGroup
	if s.opts.Watch {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			s.watch(ctx)
		}()
	}
	helpers.Add(1)
	go func() {
		defer helpers.Done()
		<-ctx.Done()
		s.stop.Do(func() {
			close(s.done)
			s.lifeCancel()
		})
		shutdown, release := context.WithTimeout(context.Background(), shutdownGrace)
		defer release()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
		}
	}()
	err := srv.Serve(s.listener)
	cancel()
	helpers.Wait()
	s.finishSessions()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// secure rejects requests whose Host is not the bound loopback address, which
// stops DNS rebinding, and adds the security headers to every response. No CORS
// headers are ever sent.
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if !s.allowed[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) current() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.document
}

// entityTag is the strong ETag of served bytes.
func entityTag(document []byte) string {
	sum := sha256.Sum256(document)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// handleDocument serves the document with its ETag. no-cache lets a client
// keep it but revalidate every time: a request naming the current ETag in
// If-None-Match is a 304 without the body, and a changed document never is.
func (s *Server) handleDocument(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	document, etag := s.document, s.etag
	s.mu.RUnlock()
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(document))
}

// CachedBytes estimates the memory the server holds for its document: the
// served bytes and the finished answers its patch, commit and file caches
// keep. A host bounding several servers can use it as their size.
func (s *Server) CachedBytes() int64 {
	s.mu.RLock()
	n := int64(len(s.document))
	caches := []*patchCache{s.patches, s.commits, s.fileReads, s.customProperties}
	s.mu.RUnlock()
	for _, cache := range caches {
		n += cache.bytes()
	}
	return n
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
}

// handleEvents is always a valid event stream, so the app's EventSource stays
// connected without --watch; it then only carries pings.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	changed, cancel := s.hub.subscribe()
	defer cancel()
	ping := time.NewTicker(s.opts.PingInterval)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-changed:
			_, _ = io.WriteString(w, "event: document\ndata: {}\n\n")
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
		}
		flusher.Flush()
	}
}

// handleAsset serves an embedded file, or index.html for a path that names no
// file, so the app's own routes work as deep links. The request path is only
// ever looked up in the embedded file system.
func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if info, err := fs.Stat(s.assets, name); err != nil || info.IsDir() {
		// A missing hashed asset is an error, not an app route.
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	content, err := fs.ReadFile(s.assets, name)
	if err != nil {
		if name == "index.html" {
			// A binary built from a checkout without the built app.
			viewer.NotBuilt(w)
			return
		}
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	if name == "index.html" {
		h.Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(name, "assets/") {
		// Vite names everything under assets/ by content hash.
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	h.Set("Content-Length", strconv.Itoa(len(content)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, bytes.NewReader(content))
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	}
	if kind := mime.TypeByExtension(path.Ext(name)); kind != "" {
		return kind
	}
	return "application/octet-stream"
}

// Served is the document as it is served: without the tiles of its sections
// and risks, which a document stored by an earlier release may hold
// (review.DropStoredTiles), and with each indexed hunk without a github_url,
// as a locally stored document holds none, given the one its generation would
// have recorded (review.DeriveHunkURLs). A document that cannot be read that
// way is served as given.
func Served(document []byte) []byte {
	if dropped, err := review.DropStoredTiles(document); err == nil {
		document = dropped
	}
	if derived, err := review.DeriveHunkURLs(document); err == nil {
		document = derived
	}
	return document
}

// setDocument swaps the served bytes and tells every open event stream.
func (s *Server) setDocument(document []byte) {
	review, paths := parseDocument(document)
	files := locallink.CitedFiles(document)
	document = Served(document)
	etag := entityTag(document)
	s.mu.Lock()
	s.document = document
	s.etag = etag
	s.review = review
	s.paths = paths
	s.versions = nil
	s.patches = &patchCache{jobs: map[string]*patchJob{}}
	s.commits = &patchCache{jobs: map[string]*patchJob{}}
	s.files = files
	s.fileReads = &patchCache{jobs: map[string]*patchJob{}}
	s.intelReads = &patchCache{jobs: map[string]*patchJob{}}
	s.customProperties = &patchCache{jobs: map[string]*patchJob{}}
	s.mu.Unlock()
	s.hub.broadcast()
}

func (s *Server) warnFindings(document []byte) {
	if s.opts.Validate == nil {
		return
	}
	findings := s.opts.Validate(document)
	if len(findings) == 0 {
		return
	}
	_, _ = fmt.Fprintf(s.opts.Warn, "warning: the document has %d finding(s); serving it anyway\n", len(findings))
	for _, finding := range findings {
		_, _ = fmt.Fprintln(s.opts.Warn, finding)
	}
}

// hub fans a "document changed" signal out to the open event streams. A
// subscriber that has not yet seen the last signal is not signalled twice, so a
// slow stream never blocks the watcher.
type hub struct {
	mu          sync.Mutex
	subscribers map[chan struct{}]struct{}
}

func (h *hub) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.subscribers[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subscribers, ch)
		h.mu.Unlock()
	}
}

func (h *hub) broadcast() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Close cancels computations when a host serves Mux without Listen/Serve.
// Call it only after requests using that mux have finished.
func (s *Server) Close() {
	s.lifeCancel()
	s.stop.Do(func() { close(s.done) })
	s.finishSessions()
}
