package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/jobs"
	"github.com/baum-ai/baum/internal/privatefs"
	"github.com/baum-ai/baum/internal/uiserver"
)

// TestDaemonHelper is a daemon process started by the tests below through
// Spawn. It runs the real Run with a generation queue whose one job blocks
// until it is cancelled.
func TestDaemonHelper(t *testing.T) {
	if os.Getenv("BAUM_DAEMON_HELPER") != "1" {
		t.Skip("daemon process")
	}
	paths := Paths{State: os.Getenv("BAUM_DAEMON_STATE"), Socket: os.Getenv("BAUM_DAEMON_SOCKET")}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := Run(ctx, Options{
		Paths:   paths,
		Version: os.Getenv("BAUM_DAEMON_VERSION"),
		Prepare: func(context.Context) error {
			if os.Getenv("BAUM_DAEMON_SLOW") == "1" {
				time.Sleep(1500 * time.Millisecond)
			}
			// Count the processes that got the lock: the daemons that served.
			f, err := os.OpenFile(filepath.Join(paths.State, "served"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(f, os.Getpid())
			return errors.Join(err, f.Close())
		},
		Start: func(ctx context.Context, _ *uiserver.Server) (App, error) {
			if os.Getenv("BAUM_DAEMON_JOB") != "1" {
				return App{}, nil
			}
			executor := &blockingExecutor{started: make(chan struct{}), release: filepath.Join(paths.State, "release")}
			queue, err := jobs.Open(filepath.Join(paths.State, "app.sqlite"), executor, 1, nil)
			if err != nil {
				return App{}, err
			}
			estimate, err := queue.Estimate(ctx, []jobs.Item{{Clone: "clone", PR: 1}}, "single")
			if err == nil {
				_, err = queue.Submit(ctx, estimate.ID, true, false)
			}
			if err != nil {
				queue.Close()
				return App{}, err
			}
			<-executor.started
			return App{Shutdown: queue.Shutdown, Drain: queue.Drain, DrainRunning: queue.DrainRunning, Resume: queue.Resume}, nil
		},
		Respawn: func(executable string, _ Status) error {
			cmd := exec.Command(executable, "-test.run=^TestDaemonHelper$")
			cmd.Env = append(os.Environ(), "BAUM_DAEMON_VERSION="+os.Getenv("BAUM_DAEMON_NEXT_VERSION"), "BAUM_DAEMON_JOB=0")
			_, err := Spawn(paths, cmd)
			return err
		},
		// The test binary is under the temporary directory, which the
		// default policy refuses; it is this daemon's own executable.
		trust: func(path string) (string, error) {
			if self, err := os.Executable(); err != nil || path != self {
				return "", errors.New("not this test binary")
			}
			return path, nil
		},
		ShutdownTimeout: 5 * time.Second,
	})
	if errors.Is(err, ErrRunning) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
}

// blockingExecutor's job runs until it is cancelled or the release file
// exists.
type blockingExecutor struct {
	once    sync.Once
	started chan struct{}
	release string
}

func (b *blockingExecutor) Prepare(_ context.Context, item jobs.Item) (jobs.Prepared, string, error) {
	return jobs.Prepared{Item: item, Repository: "acme/demo", HeadSHA: "head", Backend: "claude", Model: "m"}, "v1", nil
}
func (b *blockingExecutor) Execute(ctx context.Context, _ jobs.Prepared, _ func(jobs.Progress)) (*float64, error) {
	b.once.Do(func() { close(b.started) })
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if _, err := os.Stat(b.release); err == nil {
			return nil, nil
		}
	}
}

// testPaths are short, private paths: Unix socket paths are limited to about
// 100 bytes, which t.TempDir() can exceed.
func testPaths(t *testing.T) Paths {
	t.Helper()
	dir, err := os.MkdirTemp("", "bd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return Paths{State: filepath.Join(dir, "s"), Socket: filepath.Join(dir, "r", "d.sock")}
}

type helper struct {
	paths  Paths
	spawns atomic.Int32
	env    []string
}

func newHelper(t *testing.T, env ...string) *helper {
	t.Helper()
	h := &helper{paths: testPaths(t), env: env}
	t.Cleanup(func() {
		c := h.client("cleanup")
		if _, err := c.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return h
}

func (h *helper) client(version string, env ...string) *Client {
	return helperClient(h.paths, version, append(append([]string{}, h.env...), env...), func() { h.spawns.Add(1) })
}

// helperClient starts TestDaemonHelper processes of version as its daemon.
func helperClient(paths Paths, version string, env []string, spawned func()) *Client {
	self, _ := os.Executable()
	return &Client{Paths: paths, Version: version, Executable: self, ReadyTimeout: 20 * time.Second, StopTimeout: 20 * time.Second, Spawn: func(paths Paths, _ StartOptions) (<-chan struct{}, error) {
		spawned()
		cmd := exec.Command(self, "-test.run=^TestDaemonHelper$")
		cmd.Env = append(append(os.Environ(), "BAUM_DAEMON_HELPER=1", "BAUM_DAEMON_STATE="+paths.State, "BAUM_DAEMON_SOCKET="+paths.Socket, "BAUM_DAEMON_VERSION="+version), env...)
		return Spawn(paths, cmd)
	}}
}

func (h *helper) served(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.paths.State, "served"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestEnsureStartsReusesAndStops(t *testing.T) {
	h := newHelper(t)
	c := h.client("v1.0.0")
	ctx := context.Background()
	if _, err := c.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("status before start: %v", err)
	}
	first, err := c.Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.PID == os.Getpid() || first.PID <= 0 || first.Version != "v1.0.0" || first.Protocol != Protocol || first.State != h.paths.State || !strings.HasPrefix(first.App, "http://127.0.0.1:") {
		t.Fatalf("status %+v", first)
	}
	second, err := c.Ensure(ctx)
	if err != nil || second.PID != first.PID || h.spawns.Load() != 1 {
		t.Fatalf("second ensure %+v %v, %d spawns", second, err, h.spawns.Load())
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{h.paths.State: 0o700, filepath.Dir(h.paths.Socket): 0o700, h.paths.Socket: 0o600, h.paths.CredentialFile(): 0o600, h.paths.statusFile(): 0o600, h.paths.OutputFile(): 0o600} {
			if got := mode(t, path); got != want {
				t.Errorf("%s mode %o, want %o", path, got, want)
			}
		}
	}
	credential, err := ReadCredential(h.paths)
	if err != nil || credential.Origin() != first.App {
		t.Fatalf("credential %v %v", credential, err)
	}
	stopped, err := c.Stop(ctx)
	if err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	if _, err = c.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("status after stop: %v", err)
	}
	for _, gone := range []string{h.paths.Socket, h.paths.CredentialFile(), h.paths.statusFile()} {
		if _, err = os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind: %v", gone, err)
		}
	}
	if stopped, err = c.Stop(ctx); err != nil || stopped {
		t.Fatal("second stop", stopped, err)
	}
}

func TestConcurrentEnsureStartsExactlyOneDaemon(t *testing.T) {
	h := newHelper(t)
	var wg sync.WaitGroup
	pids := make([]int, 8)
	errs := make([]error, 8)
	for i := range pids {
		wg.Go(func() {
			status, err := h.client("v1.0.0").Ensure(context.Background())
			pids[i], errs[i] = status.PID, err
		})
	}
	wg.Wait()
	for i := range pids {
		if errs[i] != nil || pids[i] != pids[0] {
			t.Fatalf("ensure %d: pid %d (first %d), %v", i, pids[i], pids[0], errs[i])
		}
	}
	if served := h.served(t); len(served) != 1 || served[0] != strconv.Itoa(pids[0]) {
		t.Fatalf("daemons that served: %v", served)
	}
	if n := h.spawns.Load(); n != 1 {
		t.Fatalf("%d daemons spawned", n)
	}
}

func TestEnsureReplacesStaleFiles(t *testing.T) {
	h := newHelper(t)
	for _, dir := range []string{h.paths.State, filepath.Dir(h.paths.Socket)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A crashed daemon leaves its socket, credential and status file, but the
	// operating system has released its lock.
	stale, err := net.Listen("unix", h.paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close()
	oldCredential := Credential{URL: "http://127.0.0.1:1/#token=" + strings.Repeat("a", 43)}
	if err = writePrivate(h.paths.CredentialFile(), oldCredential); err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(h.paths.statusFile(), Status{PID: 999999}); err != nil {
		t.Fatal(err)
	}
	status, err := h.client("v1.0.0").Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	credential, err := ReadCredential(h.paths)
	if err != nil || credential == oldCredential || credential.Origin() != status.App {
		t.Fatalf("credential not replaced: %v %v", credential, err)
	}
}

func TestEnsureReportsDaemonThatHoldsTheLockButDoesNotAnswer(t *testing.T) {
	paths := testPaths(t)
	if err := privatefs.MkdirAll(paths.State); err != nil {
		t.Fatal(err)
	}
	lock, err := tryLock(context.Background(), paths.LockFile())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	if err = writePrivate(paths.statusFile(), Status{PID: 4242}); err != nil {
		t.Fatal(err)
	}
	c := &Client{Paths: paths, Version: "v1.0.0", ReadyTimeout: 300 * time.Millisecond, Spawn: func(Paths, StartOptions) (<-chan struct{}, error) {
		t.Error("spawned while another process holds the lock")
		return nil, errors.New("no")
	}}
	if _, err = c.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "did not become ready") || !strings.Contains(err.Error(), "4242") {
		t.Fatal(err)
	}
	if _, err = c.Status(context.Background()); err == nil || !strings.Contains(err.Error(), "does not answer") || !strings.Contains(err.Error(), "4242") {
		t.Fatal(err)
	}
}

func TestOlderDaemonIsRestartedAndNewerKept(t *testing.T) {
	h := newHelper(t)
	ctx := context.Background()
	old, err := h.client("v0.1.0").Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	upgraded := h.client("v0.2.0")
	var replaced []Status
	upgraded.Restarted = func(s Status) { replaced = append(replaced, s) }
	current, err := upgraded.Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if current.PID == old.PID || current.Version != "v0.2.0" || len(replaced) != 1 || replaced[0].PID != old.PID {
		t.Fatalf("old %+v, current %+v, replaced %+v", old, current, replaced)
	}
	kept, err := h.client("v0.1.5").Ensure(ctx)
	if err != nil || kept.PID != current.PID {
		t.Fatalf("an older client replaced a newer daemon: %+v %v", kept, err)
	}
}

// A daemon restarting into a newer version spawns its successor while its own
// output is still open, so the output rotates under it (Windows refuses to
// rename an open file unless it was opened to allow that).
func TestOutputRotatesWhileADaemonWritesIt(t *testing.T) {
	paths := testPaths(t)
	if err := privatefs.MkdirAll(paths.State); err != nil {
		t.Fatal(err)
	}
	old, err := openOutput(paths.OutputFile())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	if err = rotateOutput(paths); err != nil {
		t.Fatal(err)
	}
	next, err := openOutput(paths.OutputFile())
	if err != nil {
		t.Fatal(err)
	}
	if err = next.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = old.WriteString("old"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(paths.OutputFile() + ".1"); err != nil || string(data) != "old" {
		t.Fatalf("rotated output %q %v", data, err)
	}
}

// fakeControl answers every request on paths.Socket with respond.
func fakeControl(t *testing.T, paths Paths, respond func(Request) Response) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				for {
					line, err := readLine(r)
					if err != nil {
						return
					}
					var req Request
					_ = json.Unmarshal(line, &req)
					_ = writeResponse(conn, respond(req))
				}
			}()
		}
	}()
}

func TestNewerProtocolIsRefusedClearly(t *testing.T) {
	paths := testPaths(t)
	newer := Status{Protocol: Protocol + 1, Version: "v9.0.0", PID: 77}
	fakeControl(t, paths, func(Request) Response { return Response{OK: true, Status: &newer} })
	c := &Client{Paths: paths, Version: "v1.0.0", Spawn: func(Paths, StartOptions) (<-chan struct{}, error) {
		t.Error("spawned beside a newer daemon")
		return nil, errors.New("no")
	}}
	_, err := c.Ensure(context.Background())
	var incompatible *IncompatibleError
	if !errors.As(err, &incompatible) || !strings.Contains(err.Error(), fmt.Sprintf("protocol %d", Protocol+1)) || !strings.Contains(err.Error(), "baum daemon stop") {
		t.Fatal(err)
	}
}

// runInProcess runs a daemon in this process until the test ends.
func runInProcess(t *testing.T, paths Paths, opts Options) (stop func()) {
	t.Helper()
	opts.Paths = paths
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, opts) }()
	c := &Client{Paths: paths, ReadyTimeout: 10 * time.Second}
	if _, err := c.waitReady(ctx, nil); err != nil {
		cancel()
		t.Fatal(err, <-done)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func rawCall(t *testing.T, paths Paths, line string) Response {
	t.Helper()
	conn, err := net.Dial("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := readLine(bufio.NewReader(conn))
	if err != nil {
		t.Fatal(err)
	}
	var response Response
	if err = json.Unmarshal(reply, &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestControlProtocol(t *testing.T) {
	paths := testPaths(t)
	runInProcess(t, paths, Options{Version: "v1.2.3", Methods: map[string]Method{
		"echo": func(_ context.Context, params json.RawMessage) (any, error) { return params, nil },
	}})
	hello := rawCall(t, paths, `{"protocol":0,"method":"hello"}`)
	if !hello.OK || hello.Status == nil || hello.Status.Version != "v1.2.3" || hello.Status.Protocol != Protocol {
		t.Fatalf("hello from an old client: %+v", hello)
	}
	mismatch := rawCall(t, paths, `{"protocol":99,"method":"ping"}`)
	if mismatch.OK || mismatch.Error == nil || mismatch.Error.Code != CodeProtocolMismatch || mismatch.Status == nil {
		t.Fatalf("mismatch %+v", mismatch)
	}
	if r := rawCall(t, paths, fmt.Sprintf(`{"protocol":%d,"method":"ping"}`, Protocol)); !r.OK {
		t.Fatalf("ping %+v", r)
	}
	if r := rawCall(t, paths, fmt.Sprintf(`{"protocol":%d,"method":"echo","params":{"a":1}}`, Protocol)); !r.OK || string(r.Result) != `{"a":1}` {
		t.Fatalf("echo %+v", r)
	}
	if r := rawCall(t, paths, fmt.Sprintf(`{"protocol":%d,"method":"ingest"}`, Protocol)); r.Error == nil || r.Error.Code != CodeUnknownMethod {
		t.Fatalf("unknown %+v", r)
	}
	if r := rawCall(t, paths, "not json"); r.Error == nil || r.Error.Code != CodeBadRequest {
		t.Fatalf("bad %+v", r)
	}
	if r := rawCall(t, paths, `{"method":"`+strings.Repeat("x", maxLine)+`"}`); r.Error == nil || r.Error.Code != CodeBadRequest {
		t.Fatalf("long %+v", r)
	}
}

// A method that takes longer than the connection's idle time still has its
// answer written: the deadline set to read the request does not cut it off.
func TestSlowMethodStillAnswers(t *testing.T) {
	old := idleTimeout
	idleTimeout = 200 * time.Millisecond
	t.Cleanup(func() { idleTimeout = old })
	paths := testPaths(t)
	runInProcess(t, paths, Options{Methods: map[string]Method{
		"slow": func(ctx context.Context, _ json.RawMessage) (any, error) {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
			}
			return "done", nil
		},
	}})
	if r := rawCall(t, paths, fmt.Sprintf(`{"protocol":%d,"method":"slow"}`, Protocol)); !r.OK || string(r.Result) != `"done"` {
		t.Fatalf("slow %+v", r)
	}
}

func TestSecondRunReportsRunning(t *testing.T) {
	paths := testPaths(t)
	runInProcess(t, paths, Options{})
	err := Run(context.Background(), Options{Paths: paths, LockTimeout: 100 * time.Millisecond})
	if !errors.Is(err, ErrRunning) {
		t.Fatal(err)
	}
}

// exchange posts the credential's token to the bootstrap exchange as the
// app's webview does.
func exchange(t *testing.T, credential Credential) int {
	t.Helper()
	req, err := http.NewRequest("POST", credential.Origin()+"/api/auth/exchange", strings.NewReader(fmt.Sprintf(`{"token":%q}`, credential.Token())))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", credential.Origin())
	req.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

func TestCredentialAuthenticatesRepeatedlyUntilTheDaemonRestarts(t *testing.T) {
	paths := testPaths(t)
	stop := runInProcess(t, paths, Options{})
	first, err := ReadCredential(paths)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && mode(t, paths.CredentialFile()) != 0o600 {
		t.Fatal("credential is not private")
	}
	// The app is relaunched many times against one daemon.
	for range 3 {
		if code := exchange(t, first); code != http.StatusOK {
			t.Fatalf("exchange: %d", code)
		}
	}
	req, _ := http.NewRequest("GET", first.Origin()+"/api/health", nil)
	req.Header.Set("Authorization", "Bearer "+first.Token())
	response, err := http.DefaultClient.Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatal(response, err)
	}
	_ = response.Body.Close()
	port, err := strconv.Atoi(first.Origin()[strings.LastIndex(first.Origin(), ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err = ReadCredential(paths); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("credential left after stop: %v", err)
	}
	// A new daemon on the same port has a new credential; the old one fails.
	runInProcess(t, paths, Options{Port: port})
	second, err := ReadCredential(paths)
	if err != nil || second == first || second.Origin() != first.Origin() {
		t.Fatalf("second credential %v %v", second, err)
	}
	if code := exchange(t, first); code != http.StatusUnauthorized {
		t.Fatalf("stale credential: %d", code)
	}
	if code := exchange(t, second); code != http.StatusOK {
		t.Fatalf("new credential: %d", code)
	}
}

func TestStopRecordsRunningJobInterrupted(t *testing.T) {
	h := newHelper(t, "BAUM_DAEMON_JOB=1")
	c := h.client("v1.0.0")
	if _, err := c.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	journal, err := readJobJournal(filepath.Join(h.paths.State, "app.sqlite"))
	if err != nil || len(journal) != 1 || journal[0].State != "running" {
		t.Fatalf("before stop: %+v %v", journal, err)
	}
	if stopped, err := c.Stop(context.Background()); err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	if journal, err = readJobJournal(filepath.Join(h.paths.State, "app.sqlite")); err != nil || journal[0].State != "interrupted" || journal[0].Reason != "interrupted" {
		t.Fatalf("after stop: %+v %v", journal, err)
	}
}

func TestReadCredentialRefusesUnsafeFiles(t *testing.T) {
	paths := testPaths(t)
	if err := os.MkdirAll(paths.State, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCredential(paths); !errors.Is(err, ErrNoCredential) {
		t.Fatal(err)
	}
	for _, url := range []string{"http://example.com:1/#token=" + strings.Repeat("a", 43), "http://127.0.0.1:1/#token=short", "https://127.0.0.1:1/#token=" + strings.Repeat("a", 43)} {
		if err := writePrivate(paths.CredentialFile(), Credential{URL: url}); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCredential(paths); err == nil {
			t.Errorf("accepted %s", url)
		}
	}
	if runtime.GOOS != "windows" {
		if err := writePrivate(paths.CredentialFile(), Credential{URL: "http://127.0.0.1:1/#token=" + strings.Repeat("a", 43)}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(paths.CredentialFile(), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCredential(paths); err == nil {
			t.Error("accepted a readable credential")
		}
	}
}

func TestOlder(t *testing.T) {
	for _, tc := range []struct {
		daemon, client string
		want           bool
	}{
		{"v0.1.0", "v0.2.0", true},
		{"v0.2.0", "v0.1.0", false},
		{"v0.2.0", "v0.2.0", false},
		{"devel", "v0.2.0", true},
		{"v0.2.0", "devel", false},
		{"devel", "devel", false},
	} {
		if got := Older(tc.daemon, tc.client); got != tc.want {
			t.Errorf("Older(%s, %s) = %v", tc.daemon, tc.client, got)
		}
	}
}

func TestDefaultPaths(t *testing.T) {
	// An absolute path on Windows needs a volume, so root both on the temp one.
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run", "user", "7"))
	p, err := DefaultPaths()
	if err != nil || p.State != filepath.Join(root, "state", "baum", "daemon") || p.Socket != filepath.Join(root, "run", "user", "7", "baum", "daemon.sock") {
		t.Fatal(p, err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	if p, err = DefaultPaths(); err != nil || p.Socket != filepath.Join(p.State, "daemon.sock") {
		t.Fatal(p, err)
	}
	if runtime.GOOS != "windows" {
		t.Setenv("XDG_STATE_HOME", "/"+strings.Repeat("long/", 30))
		want := "/tmp/baum-" + strconv.Itoa(os.Getuid()) + "/daemon.sock"
		for _, tmp := range []string{"", t.TempDir(), "/private/var/folders/session/T/"} {
			t.Setenv("TMPDIR", tmp)
			if p, err = DefaultPaths(); err != nil || p.Socket != want {
				t.Fatalf("TMPDIR=%q: %+v %v, want socket %s", tmp, p, err, want)
			}
		}
	}
}

// TestPathsHelper prints DefaultPaths' socket, for a process started with
// another environment than the test's.
func TestPathsHelper(t *testing.T) {
	if os.Getenv("BAUM_PATHS_HELPER") != "1" {
		t.Skip("paths process")
	}
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("socket=" + p.Socket)
}

// Two processes of the user whose TMPDIR differs (the app and an agent's
// sandboxed hook) find the daemon on the same socket.
func TestFallbackSocketIgnoresTMPDIR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no fallback socket directory")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var sockets []string
	for _, tmp := range []string{t.TempDir(), t.TempDir()} {
		cmd := exec.Command(self, "-test.run=^TestPathsHelper$", "-test.v")
		cmd.Env = append(os.Environ(), "BAUM_PATHS_HELPER=1", "XDG_RUNTIME_DIR=", "XDG_STATE_HOME=/"+strings.Repeat("long/", 30), "TMPDIR="+tmp)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(string(out), err)
		}
		_, after, ok := strings.Cut(string(out), "socket=")
		if !ok {
			t.Fatalf("no socket in %s", out)
		}
		socket, _, _ := strings.Cut(after, "\n")
		sockets = append(sockets, socket)
	}
	want := "/tmp/baum-" + strconv.Itoa(os.Getuid()) + "/daemon.sock"
	if sockets[0] != want || sockets[1] != want {
		t.Fatalf("sockets %q, want both %s", sockets, want)
	}
}

// A daemon whose socket file is removed listens again, so clients reach it
// instead of finding no socket and a lock they cannot take.
func TestDaemonListensAgainWhenItsSocketIsRemoved(t *testing.T) {
	paths := testPaths(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Paths: paths, Version: "v1.0.0", socketCheck: 20 * time.Millisecond})
	}()
	c := &Client{Paths: paths, Version: "v1.0.0", Spawn: func(Paths, StartOptions) (<-chan struct{}, error) {
		t.Error("started a daemon while one runs")
		return nil, errors.New("no")
	}}
	reachable := func() Status {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			status, err := c.Hello(context.Background())
			if err == nil {
				return status
			}
			if time.Now().After(deadline) {
				t.Fatalf("daemon unreachable: %v", err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	first := reachable()
	// A connection open before the removal keeps working.
	conn, err := net.Dial("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for _, remove := range []string{paths.Socket, filepath.Dir(paths.Socket)} {
		if err = os.RemoveAll(remove); err != nil {
			t.Fatal(err)
		}
		if again := reachable(); again.PID != first.PID || again.StartedAt != first.StartedAt {
			t.Fatalf("reached %+v, want %+v", again, first)
		}
	}
	if runtime.GOOS != "windows" {
		if got := mode(t, filepath.Dir(paths.Socket)); got != 0o700 {
			t.Errorf("socket directory mode %o", got)
		}
		if got := mode(t, paths.Socket); got != 0o600 {
			t.Errorf("socket mode %o", got)
		}
	}
	if _, err = conn.Write([]byte(`{"protocol":1,"method":"ping"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, `"ok":true`) {
		t.Fatalf("old connection: %q %v", line, err)
	}
	if status, err := c.Ensure(context.Background()); err != nil || status.PID != first.PID {
		t.Fatalf("ensure %+v %v", status, err)
	}
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not stop")
	}
	if _, err = os.Lstat(paths.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket left behind: %v", err)
	}
}

// A client refuses a socket in a directory another user could have made: the
// /tmp fallback has a predictable name.
func TestClientRefusesSocketInSharedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	paths := testPaths(t)
	fakeControl(t, paths, func(Request) Response { return Response{OK: true, Status: &Status{}} })
	if err := os.Chmod(filepath.Dir(paths.Socket), 0o777); err != nil {
		t.Fatal(err)
	}
	c := &Client{Paths: paths}
	if _, err := c.Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("hello through a shared directory: %v", err)
	}
	if err := os.Chmod(filepath.Dir(paths.Socket), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hello(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRotatingFileIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	log, err := OpenLog(path, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if _, err = fmt.Fprintf(log, "line %02d %s\n", i, strings.Repeat("x", 30)); err != nil {
			t.Fatal(err)
		}
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + ".1", path + ".2"} {
		info, err := os.Stat(name)
		if err != nil || info.Size() > 100 {
			t.Fatalf("%s: %v %v", name, info, err)
		}
	}
	if _, err = os.Stat(path + ".3"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kept a fourth file")
	}
	last, _ := os.ReadFile(path)
	if !strings.Contains(string(last), "line 19") {
		t.Fatalf("latest line not in the current file: %q", last)
	}
}

// TestEnsureHelper is a separate "baum daemon ensure" process: it ensures the
// helper daemon, prints its status as one JSON line and exits.
func TestEnsureHelper(t *testing.T) {
	if os.Getenv("BAUM_ENSURE_HELPER") != "1" {
		t.Skip("ensure process")
	}
	paths := Paths{State: os.Getenv("BAUM_DAEMON_STATE"), Socket: os.Getenv("BAUM_DAEMON_SOCKET")}
	client := helperClient(paths, "v1.0.0", nil, func() {
		f, err := os.OpenFile(filepath.Join(paths.State, "spawned"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, os.Getpid())
			_ = f.Close()
		}
	})
	status, err := client.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(status)
	fmt.Printf("STATUS %s\n", data)
}

// Separate processes ensure at once: exactly one daemon starts, and each
// client's output reaches EOF although the daemon it started keeps running.
func TestEnsureFromSeparateProcessesStartsOneAndReturns(t *testing.T) {
	h := newHelper(t)
	if err := os.MkdirAll(h.paths.State, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const n = 4
	type result struct {
		pid int
		err error
	}
	results := make(chan result, n)
	for range n {
		go func() {
			cmd := exec.Command(self, "-test.run=^TestEnsureHelper$")
			cmd.Env = append(os.Environ(), "BAUM_ENSURE_HELPER=1", "BAUM_DAEMON_STATE="+h.paths.State, "BAUM_DAEMON_SOCKET="+h.paths.Socket)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				results <- result{err: err}
				return
			}
			cmd.Stderr = os.Stderr
			if err = cmd.Start(); err != nil {
				results <- result{err: err}
				return
			}
			out, readErr := io.ReadAll(stdout) // EOF only once nothing holds the pipe
			waitErr := cmd.Wait()
			var status Status
			for _, line := range strings.Split(string(out), "\n") {
				if rest, ok := strings.CutPrefix(line, "STATUS "); ok {
					err = json.Unmarshal([]byte(rest), &status)
				}
			}
			results <- result{pid: status.PID, err: errors.Join(readErr, waitErr, err)}
		}()
	}
	var pids []int
	for range n {
		select {
		case r := <-results:
			if r.err != nil || r.pid == 0 {
				t.Fatalf("ensure process: pid %d, %v", r.pid, r.err)
			}
			pids = append(pids, r.pid)
		case <-time.After(60 * time.Second):
			t.Fatal("an ensure process's output never reached EOF")
		}
	}
	for _, pid := range pids {
		if pid != pids[0] {
			t.Fatalf("different daemons: %v", pids)
		}
	}
	if served := h.served(t); len(served) != 1 {
		t.Fatalf("daemons that served: %v", served)
	}
	spawned, _ := os.ReadFile(filepath.Join(h.paths.State, "spawned"))
	if len(strings.Fields(string(spawned))) != 1 {
		t.Fatalf("spawned by %q", spawned)
	}
}

// A client whose runtime directory differs from the daemon's (ssh, su, a
// sandbox) finds the socket through the daemon's own record.
func TestClientFindsTheSocketTheDaemonRecorded(t *testing.T) {
	h := newHelper(t)
	started, err := h.client("v1.0.0").Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := &Client{Paths: Paths{State: h.paths.State, Socket: filepath.Join(t.TempDir(), "other.sock")}, Version: "v1.0.0", ReadyTimeout: 2 * time.Second, Spawn: func(Paths, StartOptions) (<-chan struct{}, error) {
		t.Error("spawned a second daemon")
		return nil, errors.New("no")
	}}
	status, err := elsewhere.Ensure(context.Background())
	if err != nil || status.PID != started.PID {
		t.Fatalf("%+v %v", status, err)
	}
}

func TestStopWhileTheDaemonIsStarting(t *testing.T) {
	h := newHelper(t)
	c := h.client("v1.0.0", "BAUM_DAEMON_SLOW=1")
	if err := os.MkdirAll(h.paths.State, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Spawn(h.paths, StartOptions{}); err != nil {
		t.Fatal(err)
	}
	// Wait until it holds the lock but does not answer yet.
	for deadline := time.Now().Add(20 * time.Second); ; {
		if locked, _ := c.locked(context.Background()); locked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon never took the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := c.Hello(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("answered too early: %v", err)
	}
	stopped, err := c.Stop(context.Background())
	if err != nil || !stopped {
		t.Fatal(stopped, err)
	}
	if _, err = c.Status(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("still running after stop: %v", err)
	}
}

// A newer client with the same protocol keeps a busy older daemon, which
// restarts as the newer version once its job finishes; the job is not
// interrupted.
func TestUpgradeWaitsUntilJobsFinish(t *testing.T) {
	h := newHelper(t, "BAUM_DAEMON_JOB=1", "BAUM_DAEMON_NEXT_VERSION=v0.2.0")
	ctx := context.Background()
	old, err := h.client("v0.1.0").Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	upgraded := h.client("v0.2.0")
	var deferred []Status
	upgraded.Deferred = func(s Status) { deferred = append(deferred, s) }
	upgraded.Restarted = func(Status) { t.Error("interrupted a busy daemon") }
	kept, err := upgraded.Ensure(ctx)
	if err != nil || kept.PID != old.PID || !kept.RestartPending || len(deferred) != 1 {
		t.Fatalf("kept %+v, %v, deferred %v", kept, err, deferred)
	}
	if err = os.WriteFile(filepath.Join(h.paths.State, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var current Status
	for deadline := time.Now().Add(30 * time.Second); ; {
		current, err = upgraded.Hello(ctx)
		if err == nil && current.Version == "v0.2.0" && !current.Stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never restarted as v0.2.0: %+v %v", current, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if current.PID == old.PID {
		t.Fatal("same process")
	}
	journal, err := readJobJournal(filepath.Join(h.paths.State, "app.sqlite"))
	if err != nil || len(journal) != 1 || journal[0].State != "completed" {
		t.Fatalf("journal %+v %v", journal, err)
	}
}

func TestSelfReportsTheDaemonInThisProcess(t *testing.T) {
	if _, ok := Self(); ok {
		t.Fatal("no daemon runs yet")
	}
	paths := testPaths(t)
	stop := runInProcess(t, paths, Options{Version: "v3.0.0"})
	status, ok := Self()
	if !ok || status.Version != "v3.0.0" || status.PID != os.Getpid() {
		t.Fatalf("%+v %v", status, ok)
	}
	stop()
	if _, ok = Self(); ok {
		t.Fatal("still reported after stop")
	}
}

// Racing newer clients: the daemon restarts as the newest, and a client is
// told about the deferred restart once, not on every ensure.
func TestRestartTargetsTheNewestClientAndNoticesOnce(t *testing.T) {
	paths := testPaths(t)
	var busy atomic.Bool
	busy.Store(true)
	respawned := make(chan string, 4)
	runInProcess(t, paths, Options{
		Version: "v0.1.0",
		Start: func(context.Context, *uiserver.Server) (App, error) {
			return App{Drain: func() bool { return !busy.Load() }}, nil
		},
		Respawn: func(executable string, _ Status) error { respawned <- executable; return nil },
		trust:   func(path string) (string, error) { return path, nil },
	})
	notices := 0
	client := &Client{Paths: paths, Version: "v0.2.0", Executable: "/opt/baum-0.2.0", Deferred: func(Status) { notices++ }}
	for range 3 {
		status, err := client.Ensure(context.Background())
		if err != nil || status.Version != "v0.1.0" || !status.RestartPending {
			t.Fatalf("%+v %v", status, err)
		}
	}
	if notices != 1 {
		t.Fatalf("%d notices", notices)
	}
	for _, c := range []struct{ version, exe string }{{"v0.3.0", "/opt/baum-0.3.0"}, {"v0.2.5", "/opt/baum-0.2.5"}} {
		r := rawCall(t, paths, fmt.Sprintf(`{"protocol":%d,"method":"stop","client":%q,"params":{"when_idle":true,"executable":%q}}`, Protocol, c.version, c.exe))
		if !r.OK || r.Status == nil || r.Status.Stopping {
			t.Fatalf("%+v", r)
		}
	}
	busy.Store(false)
	select {
	case exe := <-respawned:
		if exe != "/opt/baum-0.3.0" {
			t.Fatalf("restarted as %s", exe)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never restarted")
	}
}

// A spawned daemon resolves its own socket: the paths never depend on the
// TMPDIR a hook drops from its environment.
func TestSpawnArgs(t *testing.T) {
	args := spawnArgs(StartOptions{Port: 8080})
	want := []string{"daemon", "run", "--detached", "--port", "8080"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Errorf("args = %q, want %q", args, want)
	}
}

// A stop the daemon acts on marks its status stopping before the answer is
// written, so a hello answered while it shuts down never reports it usable.
func TestStopMarksTheDaemonStoppingBeforeAnswering(t *testing.T) {
	for name, line := range map[string]string{
		"plain":     `{"method":"stop"}`,
		"when idle": `{"method":"stop","params":{"when_idle":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := &controller{status: Status{Version: "v1.0.0"}, log: slog.New(slog.DiscardHandler), drain: func() bool { return true }}
			response, stop := c.dispatch([]byte(line))
			if !stop || !response.OK || response.Status == nil || !response.Status.Stopping {
				t.Fatalf("%+v %v", response, stop)
			}
			if !c.current().Stopping {
				t.Fatal("the answer said stopping but a hello would not")
			}
		})
	}
}

// The idle restart marks the daemon stopping in the step that finds it idle:
// a hello that arrives while the queue drains already sees it stopping.
func TestIdleRestartMarksStoppingWhileDraining(t *testing.T) {
	seen := make(chan Status, 1)
	stopped := make(chan struct{})
	c := &controller{status: Status{Version: "v1.0.0", RestartPending: true}, log: slog.New(slog.DiscardHandler), restartInto: "/opt/baum-next", restartVersion: "v2.0.0"}
	c.drain = func() bool {
		go func() { seen <- c.current() }()
		// Give the hello every chance to be answered before drain returns.
		time.Sleep(50 * time.Millisecond)
		return true
	}
	c.trust = func(path string) (string, error) { return path, nil }
	c.respawn = func(string, Status) error { return nil }
	c.stop = func() { close(stopped) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c.restartWhenIdle(ctx)
	select {
	case <-stopped:
	default:
		t.Fatal("did not stop")
	}
	if status := <-seen; !status.Stopping {
		t.Fatalf("a hello during the drain saw %+v", status)
	}
}

// A restart waits only for running jobs (DrainRunning): queued ones stay for
// the new daemon. A stop asked to wait for idle still stops at once only when
// nothing is queued either, and otherwise leaves the restart to the loop.
func TestRestartWaitsOnlyForRunningJobs(t *testing.T) {
	var running atomic.Bool
	running.Store(true)
	held := make(chan struct{}, 16)
	c := &controller{status: Status{Version: "v1.0.0"}, log: slog.New(slog.DiscardHandler)}
	// A queued job is always pending.
	c.drain = func() bool { return false }
	c.drainRunning = func() bool {
		select {
		case held <- struct{}{}:
		default:
		}
		return !running.Load()
	}
	c.resume = func() { t.Error("resumed") }
	c.trust = func(path string) (string, error) { return path, nil }
	respawned := make(chan string, 1)
	c.respawn = func(executable string, _ Status) error { respawned <- executable; return nil }
	stopped := make(chan struct{})
	c.stop = func() { close(stopped) }
	response, stop := c.dispatch([]byte(`{"method":"stop","client":"v2.0.0","params":{"when_idle":true,"executable":"/opt/baum-next"}}`))
	if stop || !response.OK || response.Status == nil || response.Status.Stopping || !response.Status.RestartPending {
		t.Fatalf("%+v %v", response, stop)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { c.restartWhenIdle(ctx); close(done) }()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never held the queue")
	}
	select {
	case <-respawned:
		t.Fatal("restarted while a job runs")
	case <-time.After(2 * restartPoll):
	}
	running.Store(false)
	select {
	case exe := <-respawned:
		if exe != "/opt/baum-next" {
			t.Fatalf("restarted as %s", exe)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never restarted with only queued jobs left")
	}
	<-done
	select {
	case <-stopped:
	default:
		t.Fatal("did not stop")
	}
	if !c.current().Stopping {
		t.Fatal("not marked stopping")
	}
}

// A "baum daemon run" of an older version that wins the daemon lock while
// Ensure starts a daemon is judged like one found running: it is replaced,
// not reported as ensured.
func TestEnsureReplacesAnOlderDaemonThatWonTheStartRace(t *testing.T) {
	paths := testPaths(t)
	var spawned atomic.Int32
	spawn := func(paths Paths, _ StartOptions) (<-chan struct{}, error) {
		version := "v1.0.0"
		if spawned.Add(1) == 1 {
			version = "v0.9.0"
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := Run(ctx, Options{Paths: paths, Version: version}); err != nil {
				t.Error(err)
			}
		}()
		t.Cleanup(func() { cancel(); <-done })
		return done, nil
	}
	restarted := 0
	client := &Client{Paths: paths, Version: "v1.0.0", Spawn: spawn, ReadyTimeout: 10 * time.Second, Restarted: func(Status) { restarted++ }}
	status, err := client.Ensure(context.Background())
	if err != nil || status.Version != "v1.0.0" || status.Stopping {
		t.Fatalf("%+v %v", status, err)
	}
	if spawned.Load() != 2 || restarted != 1 {
		t.Fatalf("%d spawned, %d restarted", spawned.Load(), restarted)
	}
}

// Background work that ignores its context does not keep the daemon from
// stopping, so a client's stop (and the app's quit) still ends.
func TestStopDoesNotWaitForWorkThatIgnoresItsContext(t *testing.T) {
	paths := testPaths(t)
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Paths: paths, Version: "v1.0.0", stopGrace: 50 * time.Millisecond,
			Start: func(context.Context, *uiserver.Server) (App, error) {
				return App{Run: func(context.Context) { close(started); <-stuck }}, nil
			}})
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("daemon did not start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon waited for work that ignores its context")
	}
}

// readJobJournal reads the job queue's rows (internal/jobs), oldest first.
func readJobJournal(path string) ([]jobs.Job, error) {
	db, err := appdb.Open(path, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT job FROM jobs ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []jobs.Job
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var j jobs.Job
		if err = json.Unmarshal(raw, &j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
