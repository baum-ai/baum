package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baum-ai/baum/internal/filelock"
	"github.com/baum-ai/baum/internal/privatefs"
	"github.com/baum-ai/baum/internal/uiserver"
)

// Defaults of Options.
const (
	DefaultShutdownTimeout = 20 * time.Second
	// DefaultLockTimeout outlasts a predecessor's shutdown, so a successor
	// started during a restart waits for it rather than giving up.
	DefaultLockTimeout = DefaultShutdownTimeout + 15*time.Second
	// methodTimeout bounds one control request's handler.
	methodTimeout = 30 * time.Second
	// restartPoll is how often a daemon asked to restart checks for idleness.
	restartPoll = time.Second
	// stopGrace bounds what stopping waits for after App.Shutdown: the
	// background work and the control requests still being answered. One
	// that ignores its context (a stalled read, say) is left behind, so a
	// stop always ends inside the client's DefaultStopTimeout.
	stopGrace = 10 * time.Second
)

// idleTimeout closes a control connection that sends nothing, and bounds
// writing an answer; tests shorten it.
var idleTimeout = 30 * time.Second

// ErrRunning is returned by Run when another daemon owns the lock.
var ErrRunning = errors.New("another baum daemon is already running")

// Method handles one control request kind. Its params are the request's
// Params; its result is encoded as the response's Result. An *Error it
// returns is answered with its code; any other error with CodeFailed.
type Method func(ctx context.Context, params json.RawMessage) (any, error)

// App is what the daemon serves and runs. Every field may be nil.
type App struct {
	// API serves /api/ routes on the app transport, behind its
	// authentication, Host and Origin checks.
	API http.Handler
	// Assets serves the browser application under the session namespace.
	Assets http.Handler
	// Sample serves the API of the sample project the tour shows when there
	// is no local data yet, under /s/<namespace>/sample/.
	Sample http.Handler
	// MCP serves /api/mcp, the MCP server agents reach with their own tokens.
	MCP uiserver.MCP
	// Run does background work until its context ends.
	Run func(ctx context.Context)
	// Shutdown stops work that must be recorded when it is cut short (the
	// generation queue records running jobs as interrupted). It is given
	// Options.ShutdownTimeout.
	Shutdown func(ctx context.Context) error
	// Close releases resources once nothing is served.
	Close func()
	// Drain stops accepting paid work and reports true when none is queued
	// or running, atomically with accepting work, so nothing confirmed can
	// slip in between; when work is pending it changes nothing and reports
	// false. Without it the daemon is always idle.
	Drain func() bool
	// DrainRunning is Drain for a restart into a newer version, which
	// waits only for running work: it starts no queued work, and reports
	// true once none runs, stopping accepting paid work in the same step.
	// Queued work stays for the new daemon. While it reports false, it
	// keeps holding queued work until Resume. Without it a restart waits for
	// Drain.
	DrainRunning func() bool
	// Resume accepts paid work again after a Drain or DrainRunning that led
	// nowhere, and starts queued work again.
	Resume func()
	// Methods registers further control requests the application serves,
	// beside Options.Methods; they require the client's protocol to match.
	Methods map[string]Method
	// Waits registers further control requests that may wait for as long as
	// their client stays connected, beside Options.Waits.
	Waits map[string]Method
}

// Options configure Run.
type Options struct {
	Paths   Paths
	Version string
	// Port is the app transport's loopback port; zero picks a free one.
	Port int
	// Prepare runs once this process owns the daemon lock, before Start. The
	// command line resolves the login shell environment here.
	Prepare func(ctx context.Context) error
	// Start builds the application once this process owns the daemon lock.
	// The server is not listening yet; Publish may be called at any time.
	Start func(ctx context.Context, server *uiserver.Server) (App, error)
	// Methods registers further control requests; they require the client's
	// protocol to match.
	Methods map[string]Method
	// Waits registers control requests that may wait for as long as their
	// client stays connected, such as a hook holding its agent until the app
	// answers: neither the method timeout nor the idle timeout applies, and
	// the method's context ends when the client disconnects (or sends
	// anything more) or the daemon stops. The connection closes after the
	// answer. They require the client's protocol to match; clients send them
	// with Client.Wait.
	Waits map[string]Method
	// Respawn starts the daemon executable a newer client named, detached,
	// to take over once this daemon exits (see StopParams). The daemon gives
	// it only an executable it trusts (see executablePolicy), with symbolic
	// links resolved, checked when it is requested and again just before.
	// Without it such requests stop the daemon only when it is idle, and are
	// refused while it is not.
	Respawn func(executable string, status Status) error
	// OpenLogger opens the log once the lock is held, so a daemon that loses
	// the race never rotates the winner's log. It replaces Logger.
	OpenLogger func() (*slog.Logger, func(), error)
	// ShutdownTimeout bounds App.Shutdown; zero is DefaultShutdownTimeout.
	ShutdownTimeout time.Duration
	// LockTimeout is how long to wait for a previous daemon to release the
	// lock; zero is DefaultLockTimeout.
	LockTimeout time.Duration
	Logger      *slog.Logger
	// trust replaces trustedExecutable in tests.
	trust func(path string) (string, error)
	// socketCheck replaces socketCheckInterval in tests.
	socketCheck time.Duration
	// executable replaces os.Executable, and replacedCheck
	// replacedCheckInterval, in tests.
	executable    string
	replacedCheck time.Duration
	// stopGrace replaces stopGrace in tests.
	stopGrace time.Duration
}

// Run is the daemon. It returns ErrRunning when another daemon holds the
// lock, and otherwise serves until ctx ends or a client asks it to stop.
func Run(ctx context.Context, opts Options) error {
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	shutdownTimeout := opts.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = DefaultShutdownTimeout
	}
	lockTimeout := opts.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}
	paths := opts.Paths
	if err := privatefs.MkdirAll(paths.State); err != nil {
		return err
	}
	if err := privatefs.MkdirAll(filepath.Dir(paths.Socket)); err != nil {
		return err
	}
	lock, err := acquire(ctx, paths, lockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if opts.OpenLogger != nil {
		opened, closeLog, err := opts.OpenLogger()
		if err != nil {
			return err
		}
		defer closeLog()
		log = opened
	}
	// Holding the lock proves an earlier daemon's files are stale.
	for _, stale := range []string{paths.CredentialFile(), paths.statusFile(), paths.Socket} {
		if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	status := Status{Protocol: Protocol, Version: opts.Version, PID: os.Getpid(), StartedAt: time.Now().UTC(), Socket: paths.Socket, State: paths.State}
	log.Info("daemon starting", "version", status.Version, "protocol", Protocol, "pid", status.PID)
	if opts.Prepare != nil {
		if err := opts.Prepare(ctx); err != nil {
			return err
		}
	}
	var api, assets, sample swapHandler
	var mcp swapMCP
	server, err := uiserver.New(uiserver.Options{API: &api, App: &assets, Sample: &sample, MCP: &mcp})
	if err != nil {
		return err
	}
	var app App
	if opts.Start != nil {
		if app, err = opts.Start(ctx, server); err != nil {
			return err
		}
	}
	if app.Close != nil {
		defer app.Close()
	}
	shutdownApp := func() {
		if app.Shutdown == nil {
			return
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := app.Shutdown(shutdownCtx); err != nil {
			log.Warn("work did not stop in time; running jobs are recorded as interrupted on the next start", "timeout", shutdownTimeout)
		}
	}
	api.set(app.API)
	assets.set(app.Assets)
	sample.set(app.Sample)
	mcp.set(app.MCP)
	if _, err = server.Listen(opts.Port); err != nil {
		shutdownApp()
		return err
	}
	status.App = server.Origin()
	if err = writePrivate(paths.CredentialFile(), Credential{URL: server.LaunchURL()}); err != nil {
		shutdownApp()
		return err
	}
	defer func() { _ = os.Remove(paths.CredentialFile()) }()
	if err = writePrivate(paths.statusFile(), status); err != nil {
		shutdownApp()
		return err
	}
	defer func() { _ = os.Remove(paths.statusFile()) }()
	listener, err := newControlListener(paths.Socket)
	if err != nil {
		shutdownApp()
		return err
	}
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	methods := map[string]Method{}
	maps.Copy(methods, opts.Methods)
	maps.Copy(methods, app.Methods)
	waits := map[string]Method{}
	maps.Copy(waits, opts.Waits)
	maps.Copy(waits, app.Waits)
	trust := opts.trust
	if trust == nil {
		trust = trustedExecutable
	}
	control := &controller{status: status, stop: stop, methods: methods, waits: waits, log: log, conns: map[net.Conn]struct{}{}, drain: app.Drain, drainRunning: app.DrainRunning, resume: app.Resume, respawn: opts.Respawn, trust: trust}
	if opts.Respawn != nil {
		executable := opts.executable
		if executable == "" {
			executable, _ = os.Executable()
		}
		interval := opts.replacedCheck
		if interval <= 0 {
			interval = replacedCheckInterval
		}
		control.executable = newExecutableWatch(executable, interval)
	}
	self.Store(control)
	defer self.Store(nil)
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	control.ctx = runCtx
	var running sync.WaitGroup
	if app.Run != nil {
		running.Go(func() { app.Run(runCtx) })
	}
	httpCtx, cancelHTTP := context.WithCancel(context.Background())
	defer cancelHTTP()
	httpDone := make(chan error, 1)
	go func() { httpDone <- server.Serve(httpCtx) }()
	controlDone := make(chan struct{})
	go func() { defer close(controlDone); control.serve(listener) }()
	// It served: a client that started it may start the next one at once.
	_ = os.Remove(paths.startedFile())
	// How long it took from holding the lock to serving, Prepare included.
	log.Info("daemon ready", "app", status.App, "socket", paths.Socket, "startup", time.Since(status.StartedAt).Round(time.Millisecond))
	running.Go(func() { control.restartWhenIdle(runCtx) })
	socketCheck := opts.socketCheck
	if socketCheck <= 0 {
		socketCheck = socketCheckInterval
	}
	running.Go(func() {
		listener.watch(runCtx, socketCheck, log, func() { _ = os.Remove(paths.startedFile()) })
	})

	var serveErr error
	select {
	case <-stopCtx.Done():
	case serveErr = <-httpDone:
		log.Error("app transport failed", "error", serveErr)
	}
	control.setStopping()
	log.Info("daemon stopping")
	shutdownApp()
	cancelRun()
	grace := opts.stopGrace
	if grace <= 0 {
		grace = stopGrace
	}
	deadline := time.Now().Add(grace)
	ran := make(chan struct{})
	go func() { running.Wait(); close(ran) }()
	if !waitUntil(ran, deadline) {
		log.Warn("background work did not stop in time; the daemon stops without it", "timeout", grace)
	}
	cancelHTTP()
	if serveErr == nil {
		serveErr = <-httpDone
	}
	_ = listener.Close()
	if !waitUntil(controlDone, deadline) {
		log.Warn("control requests did not end in time; the daemon stops without them", "timeout", grace)
	}
	log.Info("daemon stopped")
	return serveErr
}

// waitUntil waits for done until deadline, and reports whether it came.
func waitUntil(done <-chan struct{}, deadline time.Time) bool {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// acquire takes the daemon lock. A daemon that answers and is not stopping
// owns it: ErrRunning at once. One that is stopping (its jobs may take up to
// its shutdown timeout) or starting is waited for, up to timeout.
func acquire(ctx context.Context, paths Paths, timeout time.Duration) (*filelock.Lock, error) {
	deadline := time.Now().Add(timeout)
	probe := &Client{Paths: paths}
	for {
		lock, err := tryLock(ctx, paths.LockFile())
		if !errors.Is(err, errLocked) {
			return lock, err
		}
		if status, err := probe.Hello(ctx); err == nil && !status.Stopping {
			return nil, ErrRunning
		}
		if !time.Now().Before(deadline) {
			return nil, ErrRunning
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// listenControl listens on the control socket, readable and writable only by
// the user. Its directory is already private; on Windows that directory's
// current-user DACL is what protects the socket.
func listenControl(path string) (net.Listener, error) {
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(path, 0o600); err != nil {
			_ = l.Close()
			return nil, err
		}
	}
	return l, nil
}

// swapHandler serves the handler set before the server starts, or 404.
type swapHandler struct{ h atomic.Pointer[http.Handler] }

func (s *swapHandler) set(h http.Handler) {
	if h != nil {
		s.h.Store(&h)
	}
}
func (s *swapHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := s.h.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

// swapMCP serves the MCP server set before the server starts; until then
// it authenticates no token.
type swapMCP struct{ m atomic.Pointer[uiserver.MCP] }

func (s *swapMCP) set(m uiserver.MCP) {
	if m != nil {
		s.m.Store(&m)
	}
}
func (s *swapMCP) Authenticate(token string) bool {
	m := s.m.Load()
	return m != nil && (*m).Authenticate(token)
}
func (s *swapMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m := s.m.Load(); m != nil {
		(*m).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

type controller struct {
	ctx     context.Context
	mu      sync.Mutex
	status  Status
	stop    func()
	methods map[string]Method
	waits   map[string]Method
	log     *slog.Logger
	conns   map[net.Conn]struct{}
	drain   func() bool
	// drainRunning, when set, is what a restart waits for (App.DrainRunning).
	drainRunning func() bool
	resume       func()
	respawn      func(string, Status) error
	trust        func(string) (string, error)
	// restartInto is the trusted executable of the newest client that asked
	// the daemon to restart as its version, and restartVersion that version.
	restartInto, restartVersion string
	// restartWake wakes restartWhenIdle when a client asks for a restart, so
	// it need not poll every restartPoll while none is pending.
	restartWake chan struct{}
	// executable, when set, restarts the daemon from its own path once that
	// file is replaced.
	executable *executableWatch
	wg         sync.WaitGroup
}

// setStopping marks the daemon stopping when it stops for another reason
// than a stop request (its context ended or the app transport failed). A stop
// request and the idle restart mark it themselves, under the lock that
// decides to stop and before answering, so no hello answered in between
// reports a daemon that is about to disappear as usable.
func (c *controller) setStopping() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status.Stopping = true
}
func (c *controller) current() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// drained stops accepting paid work if none is pending. Callers may hold
// c.mu: the application's drain never calls back into the controller.
func (c *controller) drained() bool { return c.drain == nil || c.drain() }

// drainedRunning holds queued work and stops accepting paid work once none
// runs (App.DrainRunning), or is drained without it. Callers may hold c.mu.
func (c *controller) drainedRunning() bool {
	if c.drainRunning == nil {
		return c.drained()
	}
	return c.drainRunning()
}

// undrain accepts paid work again, and starts queued work again.
func (c *controller) undrain() {
	if c.resume != nil {
		c.resume()
	}
}

// restartWhenIdle starts the requested executable and stops once no job is
// running. Meanwhile no queued job starts; the queued jobs stay journaled and
// the new daemon runs them.
func (c *controller) restartWhenIdle(ctx context.Context) {
	timer := time.NewTimer(c.restartWait())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-c.wake():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		timer.Reset(c.restartWait())
		c.restartIfReplaced()
		// DrainRunning refuses new jobs in the same step that finds none
		// running, so a job confirmed now gets a "restarting, retry" answer
		// instead of being interrupted, and one confirmed earlier waits
		// queued for the new daemon. The daemon is marked stopping under the
		// same lock, so no hello sees it idle and usable in between.
		c.mu.Lock()
		executable := c.restartInto
		if executable == "" || !c.drainedRunning() {
			c.mu.Unlock()
			continue
		}
		c.status.Stopping = true
		status := c.status
		c.mu.Unlock()
		// Check again: the file may have changed since it was requested.
		resolved, err := c.trust(executable)
		if err != nil {
			c.log.Warn("restart executable refused; keeping this version", "reason", err.Error())
		} else {
			c.log.Info("idle; restarting as the newer version")
			if err = c.respawn(resolved, status); err != nil {
				c.log.Error("could not start the newer version; keeping this one", "error", err)
			}
		}
		if err != nil {
			c.mu.Lock()
			c.restartInto, c.restartVersion, c.status.RestartPending, c.status.Stopping = "", "", false, false
			c.mu.Unlock()
			c.undrain()
			continue
		}
		c.stop()
		return
	}
}

// restartIfReplaced asks for a restart from the daemon's own path once its
// executable was replaced there, unless a newer client already asked for one.
// The replacement must pass the same trust check as a client's executable.
// wake is the channel a restart request signals restartWhenIdle on.
func (c *controller) wake() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.restartWake == nil {
		c.restartWake = make(chan struct{}, 1)
	}
	return c.restartWake
}

// restartWait is how long restartWhenIdle sleeps: restartPoll while a
// restart waits for the jobs to finish, else until the executable is next
// due to be checked (a request wakes it sooner).
func (c *controller) restartWait() time.Duration {
	c.mu.Lock()
	pending := c.restartInto != ""
	c.mu.Unlock()
	if pending {
		return restartPoll
	}
	if c.executable != nil {
		return c.executable.interval
	}
	return replacedCheckInterval
}

func (c *controller) restartIfReplaced() {
	if !c.executable.replaced(time.Now()) {
		return
	}
	executable, err := c.trust(c.executable.path)
	if err != nil {
		c.log.Warn("executable replaced, but the replacement is refused; keeping this version", "reason", err.Error())
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.restartInto == "" {
		c.restartInto, c.restartVersion = executable, c.status.Version
		c.status.RestartPending = true
		c.log.Info("executable replaced; restart requested once idle")
	}
}

// self is the controller of the daemon this process runs, if any.
var self atomic.Pointer[controller]

// Self returns the status of the daemon running in this process. Code that
// runs inside the daemon (its own diagnostics) uses it rather than probing the
// socket or the lock.
func Self() (Status, bool) {
	c := self.Load()
	if c == nil {
		return Status{}, false
	}
	return c.current(), true
}

func (c *controller) serve(l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			break
		}
		c.mu.Lock()
		c.conns[conn] = struct{}{}
		c.mu.Unlock()
		c.wg.Go(func() {
			c.handle(conn)
			c.mu.Lock()
			delete(c.conns, conn)
			c.mu.Unlock()
		})
	}
	c.mu.Lock()
	for conn := range c.conns {
		_ = conn.Close()
	}
	c.mu.Unlock()
	c.wg.Wait()
}

func (c *controller) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	for {
		_ = conn.SetDeadline(time.Now().Add(idleTimeout))
		line, err := readLine(r)
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				_ = writeResponse(conn, Response{Error: &Error{Code: CodeBadRequest, Message: "request too long"}})
			}
			return
		}
		if method, params, ok := c.waiting(line); ok {
			c.wait(conn, r, method, params)
			return
		}
		response, stop := c.dispatch(line)
		// The read's deadline may have passed while the method ran.
		_ = conn.SetWriteDeadline(time.Now().Add(idleTimeout))
		err = writeResponse(conn, response)
		if response.written != nil {
			response.written(err)
		}
		if err != nil {
			return
		}
		if stop {
			c.log.Info("stop requested")
			c.stop()
		}
	}
}

func (c *controller) dispatch(line []byte) (Response, bool) {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "request is not valid JSON"}}, false
	}
	status := c.current()
	switch req.Method {
	case "hello":
		return Response{OK: true, Status: &status}, false
	case "stop":
		var params StopParams
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) != nil {
			return Response{Error: &Error{Code: CodeBadRequest, Message: "invalid stop parameters"}}, false
		}
		// A plain stop, or one asked to wait for idle that finds the daemon
		// idle, marks it stopping under the same lock as the idle check and
		// before answering, so no hello in between reports it usable.
		c.mu.Lock()
		if !params.WhenIdle || c.drained() {
			c.status.Stopping = true
			status = c.status
			c.mu.Unlock()
			return Response{OK: true, Status: &status}, true
		}
		c.mu.Unlock()
		// Only a newer client may name what the daemon restarts into,
		// and only an executable the daemon trusts: a process that can
		// reach the socket may be sandboxed, unable to run what it can
		// write. Anything else leaves the daemon as it is.
		if c.respawn == nil || params.Executable == "" || !Older(status.Version, req.Client) {
			return Response{OK: true, Status: &status}, false
		}
		executable, err := c.trust(params.Executable)
		if err != nil {
			c.log.Warn("restart executable refused", "client", req.Client, "reason", err.Error())
			return Response{OK: true, Status: &status}, false
		}
		c.mu.Lock()
		// Racing clients of different versions: the newest wins.
		if c.restartInto == "" || Older(c.restartVersion, req.Client) {
			c.restartInto, c.restartVersion = executable, req.Client
			c.log.Info("restart requested once idle", "client", req.Client)
		}
		c.status.RestartPending = true
		status = c.status
		c.mu.Unlock()
		select {
		case c.wake() <- struct{}{}:
		default:
		}
		return Response{OK: true, Status: &status}, false
	}
	if req.Protocol != Protocol {
		return Response{Status: &status, Error: &Error{Code: CodeProtocolMismatch, Message: "the daemon speaks a different control protocol"}}, false
	}
	if req.Method == "ping" {
		return Response{OK: true}, false
	}
	method := c.methods[req.Method]
	if method == nil {
		return Response{Error: &Error{Code: CodeUnknownMethod, Message: "unknown method"}}, false
	}
	ctx, cancel := context.WithTimeout(c.ctx, methodTimeout)
	defer cancel()
	return call(ctx, method, req.Params), false
}

// waiting returns the waiting method (Options.Waits) a request line names,
// when the client speaks the daemon's protocol; anything else is dispatched.
func (c *controller) waiting(line []byte) (Method, json.RawMessage, bool) {
	var req Request
	if json.Unmarshal(line, &req) != nil || req.Protocol != Protocol {
		return nil, nil, false
	}
	method := c.waits[req.Method]
	return method, req.Params, method != nil
}

// wait runs a waiting method with no deadline and answers it. The client
// sends nothing more, so anything read from it, its end included, cancels
// the method.
func (c *controller) wait(conn net.Conn, r *bufio.Reader, method Method, params json.RawMessage) {
	_ = conn.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	go func() {
		_, _ = r.ReadByte()
		cancel()
	}()
	response := call(ctx, method, params)
	_ = conn.SetWriteDeadline(time.Now().Add(idleTimeout))
	err := writeResponse(conn, response)
	if response.written != nil {
		response.written(err)
	}
}

// Delivery is a method's result when the method must know whether its answer
// was written to the client, such as one that hands something over once:
// Result is answered, and Written is told how writing the answer went. A
// written answer can still be lost by a client that goes away after it.
type Delivery struct {
	Result  any
	Written func(error)
}

func call(ctx context.Context, method Method, params json.RawMessage) Response {
	result, err := method(ctx, params)
	if err != nil {
		// A method names its own code with an *Error.
		if coded, ok := errors.AsType[*Error](err); ok {
			return Response{Error: coded}
		}
		return Response{Error: &Error{Code: CodeFailed, Message: err.Error()}}
	}
	var written func(error)
	if delivery, ok := result.(Delivery); ok {
		result, written = delivery.Result, delivery.Written
	}
	data, err := json.Marshal(result)
	if err != nil {
		if written != nil {
			written(err)
		}
		return Response{Error: &Error{Code: CodeFailed, Message: "result could not be encoded"}}
	}
	return Response{OK: true, Result: data, written: written}
}

var errLineTooLong = errors.New("line too long")

// readLine reads one newline-terminated line of at most maxLine bytes.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxLine {
			return nil, errLineTooLong
		}
		if err == nil {
			return bytes.TrimSpace(line), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func writeResponse(w io.Writer, response Response) error {
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}
