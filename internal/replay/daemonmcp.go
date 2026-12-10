package replay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/baum-ai/baum/internal/agentcontext"
	"github.com/baum-ai/baum/internal/daemon"
	"github.com/baum-ai/baum/internal/generate"
)

// DaemonMCP gives a replay's review agents baum's MCP server, as the desktop
// app gives its own (generate.V2.MCP), with every read answered by the
// running desktop daemon. A frozen case has no daemon, so without it the
// agents read only bundle.json, which keeps two prompts per session: with it
// they can read whole session transcripts, search them and see the runs a
// session made, as an app review can.
//
// The server runs in this process on a loopback port. Its tools read through
// a handler that forwards GET requests to the daemon's /api/ routes with the
// daemon's launch credential and refuses every other method, so nothing the
// agents do can change the daemon's state. The answers are live, not frozen:
// they hold the pull request as the daemon has it now, so pick cases whose
// head is the pull request's current head.
//
// The returned function stops the server.
func DaemonMCP(paths daemon.Paths) (generate.ReviewMCP, func(), error) {
	credential, err := daemon.ReadCredential(paths)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the running daemon's credential: %w", err)
	}
	api := daemonReads{origin: credential.Origin(), token: credential.Token(), client: &http.Client{Timeout: 2 * time.Minute}}
	server := agentcontext.New(agentcontext.Options{API: api, Version: "replay"})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/mcp", server)
	httpServer := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = httpServer.Serve(listener) }()
	address := "http://" + listener.Addr().String() + "/api/mcp"
	review := &agentcontext.ReviewMCP{}
	review.Serve(server.Registry, func() string { return address })
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
	}
	return review.Attach, stop, nil
}

// daemonReads is the LocalAPI handler a replay's MCP server reads through:
// the running daemon's HTTP transport, GET only.
type daemonReads struct {
	origin, token string
	client        *http.Client
}

func (d daemonReads) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "a replay reads the daemon and never changes it", http.StatusMethodNotAllowed)
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, d.origin+r.URL.RequestURI(), nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	request.Header.Set("Authorization", "Bearer "+d.token)
	response, err := d.client.Do(request)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, context.Canceled) {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, "the daemon did not answer", status)
		return
	}
	defer func() { _ = response.Body.Close() }()
	if kind := response.Header.Get("Content-Type"); kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}
