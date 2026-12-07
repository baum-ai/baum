package codeintel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/viewserver"
)

// The four routes end to end: a viewer wired to a Manager as the daemon's
// app server wires it, a real clone and the fake server.
func TestRoutesEndToEnd(t *testing.T) {
	f := newFixture(t, Options{})
	document := fmt.Sprintf(`{"schema":"baum.review/1","review":{"repository":%q,"pull_request":7,"head":%q,"base":%q},"index":{"hunks":[{"id":"h0","path":"main.go"},{"id":"h1","path":"web/app.ts"},{"id":"h2","path":"notes.md"}]}}`+"\n",
		repository, f.head, f.head)
	target := func(v viewserver.Review) Target {
		return Target{Clone: f.clone, Repository: v.Repository, Head: v.Head}
	}
	server, err := viewserver.New(viewserver.Options{Document: []byte(document),
		File: func(ctx context.Context, v viewserver.Review, path string) (locallink.FileResult, error) {
			return locallink.ReadFile(ctx, locallink.FileRequest{Dir: f.clone, Repository: v.Repository, Head: v.Head, Path: path})
		},
		IntelStatus: func(_ context.Context, v viewserver.Review, paths []string) (any, error) {
			return f.m.Status(target(v), paths), nil
		},
		IntelQuery: func(ctx context.Context, v viewserver.Review, q viewserver.IntelQuery) (any, error) {
			answer, err := f.m.Query(ctx, target(v), Query(q))
			switch {
			case errors.Is(err, ErrBadInput):
				return nil, viewserver.ErrIntelBadInput
			case errors.Is(err, ErrNoFile):
				return nil, viewserver.ErrIntelNoFile
			}
			return answer, err
		},
		IntelExternal: func(_ context.Context, path string) (locallink.FileResult, error) {
			result, ok := f.m.External(path)
			if !ok {
				return result, viewserver.ErrIntelNoFile
			}
			return result, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	base, err := server.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	base = strings.TrimSuffix(base, "/")
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	do := func(method, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// The status lists TypeScript and Go (not markdown) and warms Go up;
	// TypeScript's server runs too, as the same fake.
	deadline := time.Now().Add(30 * time.Second)
	var status Status
	for {
		code, body := do("GET", "/api/intel/status", "")
		if code != http.StatusOK || json.Unmarshal([]byte(body), &status) != nil {
			t.Fatalf("status: %d %s", code, body)
		}
		if status.Languages[1].State == StateIndexing || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status.Head != f.head || len(status.Languages) != 2 || status.Languages[0].ID != TypeScript || status.Languages[1].ID != Go || status.Languages[1].State != StateIndexing {
		t.Fatalf("status = %+v", status)
	}

	code, body := do("POST", "/api/intel/query", `{"kind":"definition","path":"main.go","line":4,"character":18}`)
	var answer struct {
		Locations []Location `json:"locations"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(body), &answer) != nil || len(answer.Locations) != 2 || answer.Locations[0].Path != "other.go" {
		t.Fatalf("definition: %d %s", code, body)
	}
	t.Logf("definition answer: %s", body)
	external := answer.Locations[1].Path

	code, body = do("POST", "/api/intel/query", `{"kind":"hover","path":"main.go","line":4,"character":18}`)
	if code != http.StatusOK || !strings.HasPrefix(body, `{"hover":{"markdown":"**fake** hover at 3:18`) || !strings.Contains(body, `"range":{"line":4,"character":18,"endLine":4,"endCharacter":19}`) {
		t.Errorf("hover: %d %s", code, body)
	}
	if code, body := do("POST", "/api/intel/query", `{"kind":"hover","path":"gone.go","line":1}`); code != http.StatusNotFound {
		t.Errorf("missing file: %d %s", code, body)
	}
	if code, body := do("POST", "/api/intel/query", `{"kind":"hover","path":"notes.md","line":1}`); code != http.StatusOK || !strings.HasPrefix(body, `{"unavailable":`) {
		t.Errorf("no language: %d %s", code, body)
	}

	// Any file at the head, and the external file the answer named.
	if code, body := do("GET", "/api/intel/file?path=other.go", ""); code != http.StatusOK || body != `{"path":"other.go","content":"package main\n\nfunc other() string {\n\treturn \"\"\n}\n","truncated":false}`+"\n" {
		t.Errorf("file: %d %s", code, body)
	}
	if code, body := do("GET", "/api/intel/external?path="+url.QueryEscape(external), ""); code != http.StatusOK || !strings.Contains(body, `"content":"package fmt`) {
		t.Errorf("external: %d %s", code, body)
	}
	if code, _ := do("GET", "/api/intel/external?path="+url.QueryEscape(f.clone+"/main.go"), ""); code != http.StatusNotFound {
		t.Errorf("an external path no answer named: %d", code)
	}
}
