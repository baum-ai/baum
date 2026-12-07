package codeintel

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	procgroup "github.com/baum-ai/baum/internal/proc"
)

const (
	// initializeTimeout bounds a server's initialize request.
	initializeTimeout = 2 * time.Minute
	// stopGrace is how long a server asked to shut down may take before it
	// is killed.
	stopGrace = 5 * time.Second
	// maxStderrBytes is how much of a server's stderr is kept.
	maxStderrBytes = 64 << 10
	// maxDetailBytes is how much of it a failed state's detail shows.
	maxDetailBytes = 2 << 10
)

// process is one running language server for one workspace.
type process struct {
	m   *Manager
	ws  *workspace
	srv *server

	cmd    *exec.Cmd
	conn   *conn
	cancel context.CancelFunc
	stderr *tail
	// initialized is closed when initialize has answered; initErr is its
	// failure and encoding the position encoding the server chose.
	initialized chan struct{}
	initErr     error
	encoding    string
	exited      chan struct{}

	// openMu orders didOpen before the requests about the file.
	openMu sync.Mutex
	// mu guards the fields below; it is never held during I/O.
	mu sync.Mutex
	// progress are the work-done progress tokens begun and not yet ended.
	progress map[string]bool
	// opened are the repository paths opened with didOpen.
	opened   map[string]bool
	lastUsed time.Time
	stopping bool
}

func (p *process) ready() bool {
	select {
	case <-p.initialized:
		return p.initErr == nil
	default:
		return false
	}
}

func (p *process) indexing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.progress) > 0
}

// startProcess runs binary for s in w with env. It runs outside m.mu.
func (m *Manager) startProcess(w *workspace, s *server, binary string, env []string) (*process, error) {
	ctx, cancel := context.WithCancel(m.life)
	cmd := exec.CommandContext(ctx, binary, s.args...)
	cmd.Dir = w.dir
	cmd.Env = env
	procgroup.Configure(cmd)
	cmd.WaitDelay = stopGrace
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	p := &process{m: m, ws: w, srv: s, cmd: cmd, cancel: cancel, stderr: &tail{max: maxStderrBytes},
		initialized: make(chan struct{}), exited: make(chan struct{}),
		progress: map[string]bool{}, opened: map[string]bool{}, lastUsed: m.now()}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	untrack := procgroup.Track(cmd)
	p.conn = newConn(stdout, stdin, p.handle)
	m.wg.Add(2)
	go func() {
		defer m.wg.Done()
		err := cmd.Wait()
		untrack()
		cancel()
		close(p.exited)
		m.exited(p, err)
	}()
	go func() {
		defer m.wg.Done()
		p.initialize(stdin)
	}()
	return p, nil
}

func (p *process) initialize(stdin io.Closer) {
	ctx, cancel := context.WithTimeout(p.m.life, initializeTimeout)
	defer cancel()
	root := pathURI(p.ws.dir)
	params := map[string]any{
		"processId":  os.Getpid(),
		"clientInfo": map[string]any{"name": "baum"},
		"rootUri":    root,
		"rootPath":   p.ws.dir,
		"workspaceFolders": []any{
			map[string]any{"uri": root, "name": "review"},
		},
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{encodingUTF16}},
			"window":  map[string]any{"workDoneProgress": true},
			"workspace": map[string]any{
				"configuration": true, "workspaceFolders": true,
				"didChangeConfiguration": map[string]any{"dynamicRegistration": false},
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{"dynamicRegistration": false},
				"definition":      map[string]any{"linkSupport": true},
				"typeDefinition":  map[string]any{"linkSupport": true},
				"implementation":  map[string]any{"linkSupport": true},
				"references":      map[string]any{},
				"hover":           map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
			},
		},
	}
	if p.srv.settings != nil {
		params["initializationOptions"] = p.srv.settings
	}
	var result struct {
		Capabilities struct {
			PositionEncoding string `json:"positionEncoding"`
		} `json:"capabilities"`
	}
	err := p.conn.Call(ctx, "initialize", params, &result)
	if err == nil {
		err = p.conn.NotifyCtx(ctx, "initialized", map[string]any{})
	}
	if err == nil && p.srv.settings != nil {
		err = p.conn.NotifyCtx(ctx, "workspace/didChangeConfiguration", map[string]any{"settings": map[string]any{p.srv.section: p.srv.settings}})
	}
	p.encoding = result.Capabilities.PositionEncoding
	p.initErr = err
	close(p.initialized)
	if err != nil {
		p.m.log.Info("a language server did not initialize", "server", p.srv.binary, "err", err)
		_ = stdin.Close()
		p.cancel()
	}
}

// handle answers what the server sends.
func (p *process) handle(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "$/progress":
		var progress struct {
			Token json.RawMessage `json:"token"`
			Value struct {
				Kind string `json:"kind"`
			} `json:"value"`
		}
		if json.Unmarshal(params, &progress) == nil {
			p.mu.Lock()
			switch progress.Value.Kind {
			case "begin":
				p.progress[string(progress.Token)] = true
			case "end":
				delete(p.progress, string(progress.Token))
			}
			p.mu.Unlock()
		}
		return nil, nil
	case "workspace/configuration":
		var request struct {
			Items []struct {
				Section string `json:"section"`
			} `json:"items"`
		}
		_ = json.Unmarshal(params, &request)
		answers := make([]any, len(request.Items))
		for i, item := range request.Items {
			if p.srv.settings != nil && item.Section == p.srv.section {
				answers[i] = p.srv.settings
			}
		}
		return answers, nil
	case "workspace/workspaceFolders":
		return []any{map[string]any{"uri": pathURI(p.ws.dir), "name": "review"}}, nil
	case "workspace/applyEdit":
		return map[string]any{"applied": false}, nil
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability",
		"window/showMessageRequest", "window/showDocument":
		return nil, nil
	}
	if strings.HasSuffix(method, "/refresh") {
		return nil, nil
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + method}
}

// open sends didOpen for a repository path once per server. openMu keeps
// another query's request for the file behind it; p.mu, which the read loop
// takes for progress, is never held while writing, so a server that stops
// reading cannot stall the read loop or anyone holding the manager's lock.
func (p *process) open(ctx context.Context, rel, abs string, text string) error {
	p.openMu.Lock()
	defer p.openMu.Unlock()
	p.mu.Lock()
	opened := p.opened[rel]
	p.mu.Unlock()
	if opened {
		return nil
	}
	languageID := p.srv.languageIDs[strings.ToLower(extOf(rel))]
	err := p.conn.NotifyCtx(ctx, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": pathURI(abs), "languageId": languageID, "version": 1, "text": text,
	}})
	if err == nil {
		p.mu.Lock()
		p.opened[rel] = true
		p.mu.Unlock()
	}
	return err
}

func extOf(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 && !strings.Contains(p[i:], "/") {
		return p[i:]
	}
	return ""
}

// stop asks the server to shut down and kills it, with its process group,
// after stopGrace. The caller holds m.mu.
func (p *process) stop() {
	p.mu.Lock()
	already := p.stopping
	p.stopping = true
	p.mu.Unlock()
	if already {
		return
	}
	p.m.wg.Add(1)
	go func() {
		defer p.m.wg.Done()
		ctx, cancel := context.WithTimeout(p.m.life, stopGrace)
		defer cancel()
		if p.ready() {
			if p.conn.Call(ctx, "shutdown", nil, nil) == nil {
				_ = p.conn.NotifyCtx(ctx, "exit", nil)
			}
		}
		select {
		case <-p.exited:
		case <-ctx.Done():
		}
		// Whatever the server started goes too.
		p.cancel()
	}()
}

// kill stops the server and its process group at once.
func (p *process) kill() {
	p.mu.Lock()
	p.stopping = true
	p.mu.Unlock()
	p.cancel()
}

// exited records a server that stopped. One that stopped unasked has
// crashed: the next query starts it again, unless it crashed before within
// crashWindow, which marks the language failed for the workspace.
func (m *Manager) exited(p *process, err error) {
	p.mu.Lock()
	asked := p.stopping
	p.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	lang := p.ws.langs[p.srv.id]
	if lang == nil || lang.proc != p {
		return
	}
	lang.proc = nil
	if asked || m.closed {
		return
	}
	now := m.now()
	detail := p.stderr.String()
	if !lang.crashed.IsZero() && now.Sub(lang.crashed) < crashWindow {
		lang.failed = failedDetail(p.srv, detail)
	}
	lang.crashed = now
	m.log.Info("a language server stopped", "server", p.srv.binary, "dir", p.ws.dir, "err", err, "stderr", lastLines(detail, 5))
}

func failedDetail(s *server, stderr string) string {
	detail := "The " + s.label + " language server stopped twice"
	if stderr = strings.TrimSpace(stderr); stderr != "" {
		if len(stderr) > maxDetailBytes {
			stderr = stderr[len(stderr)-maxDetailBytes:]
			if i := strings.IndexByte(stderr, '\n'); i >= 0 {
				stderr = stderr[i+1:]
			}
		}
		detail += ":\n" + stderr
	}
	return detail
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.buf), "")
}
