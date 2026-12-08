package viewserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/locallink/linktest"
)

func postIntel(t *testing.T, base, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(base+"/api/intel/query", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp, readAll(t, resp)
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

// The status names the document's changed files, and queries are checked
// before the function sees them; its errors are 400 and 404.
func TestIntelRoutesCallTheirFunctions(t *testing.T) {
	var statusPaths []string
	var asked []IntelQuery
	_, base := start(t, Options{Document: []byte(fileDocument(headA)),
		IntelStatus: func(_ context.Context, review Review, paths []string) (any, error) {
			statusPaths = paths
			return map[string]any{"head": review.Head, "languages": []any{}}, nil
		},
		IntelQuery: func(_ context.Context, review Review, q IntelQuery) (any, error) {
			asked = append(asked, q)
			switch q.Path {
			case "gone.go":
				return nil, ErrIntelNoFile
			case "bad.go":
				return nil, ErrIntelBadInput
			}
			return map[string]any{"locations": []any{}, "head": review.Head}, nil
		},
		IntelExternal: func(_ context.Context, path string) (locallink.FileResult, error) {
			if path != "/lib/x.go" {
				return locallink.FileResult{}, ErrIntelNoFile
			}
			return locallink.FileResult{Available: true, Content: "package x\n"}, nil
		},
	})
	resp, body := get(t, base+"/api/intel/status")
	if resp.StatusCode != http.StatusOK || body != `{"head":"`+headA+`","languages":[]}`+"\n" || strings.Join(statusPaths, ",") != "src/new.go" {
		t.Errorf("status: %d %s, paths %v", resp.StatusCode, body, statusPaths)
	}
	resp, body = postIntel(t, base, `{"kind":"definition","path":"src/new.go","line":3,"character":4}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"head":"`+headA+`"`) || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("query: %d %s", resp.StatusCode, body)
	}
	if len(asked) != 1 || asked[0] != (IntelQuery{Kind: "definition", Path: "src/new.go", Line: 3, Character: 4}) {
		t.Errorf("asked %+v", asked)
	}
	for _, bad := range []string{`nonsense`, `{"kind":"rename","path":"a.go","line":1}`, `{"kind":"hover","path":"a.go","line":0}`,
		`{"kind":"hover","path":"a.go","line":1,"character":-1}`, `{"kind":"hover","path":"../a.go","line":1}`, `{"kind":"hover","path":"/a.go","line":1}`,
		`{"kind":"hover","path":"bad.go","line":1}`, `{"kind":"hover","path":"` + strings.Repeat("a", 9000) + `","line":1}`} {
		if resp, _ := postIntel(t, base, bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%.60s: %d, want 400", bad, resp.StatusCode)
		}
	}
	if resp, _ := postIntel(t, base, `{"kind":"hover","path":"gone.go","line":1}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("a missing file: %d", resp.StatusCode)
	}
	if resp, _ := get(t, base+"/api/intel/query"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET query: %d", resp.StatusCode)
	}
	resp, body = get(t, base+"/api/intel/external?path="+url.QueryEscape("/lib/x.go"))
	if resp.StatusCode != http.StatusOK || body != `{"path":"/lib/x.go","content":"package x\n","truncated":false}`+"\n" {
		t.Errorf("external: %d %s", resp.StatusCode, body)
	}
	if resp, _ := get(t, base+"/api/intel/external?path="+url.QueryEscape("/etc/passwd")); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an external file no answer named: %d", resp.StatusCode)
	}
}

// Without the functions, and for the sample, code intelligence is
// unavailable and no external file is served.
func TestIntelUnavailable(t *testing.T) {
	for _, c := range []struct {
		opts   Options
		reason string
	}{
		{Options{Document: []byte(fileDocument(headA))}, intelUnsetReason},
		{Options{Document: []byte(fileDocument(headA)), Sample: true,
			IntelStatus: func(context.Context, Review, []string) (any, error) { t.Error("the sample asked"); return nil, nil },
			IntelQuery:  func(context.Context, Review, IntelQuery) (any, error) { t.Error("the sample asked"); return nil, nil },
			IntelExternal: func(context.Context, string) (locallink.FileResult, error) {
				t.Error("the sample asked")
				return locallink.FileResult{}, nil
			}}, intelSampleReason},
	} {
		_, base := start(t, c.opts)
		resp, body := get(t, base+"/api/intel/status")
		want, _ := json.Marshal(map[string]any{"head": headA, "languages": []any{}, "unavailable": c.reason})
		if resp.StatusCode != http.StatusOK || body != string(want)+"\n" {
			t.Errorf("status: %d %s", resp.StatusCode, body)
		}
		resp, body = postIntel(t, base, `{"kind":"hover","path":"a.go","line":1}`)
		if resp.StatusCode != http.StatusOK || body != `{"unavailable":"`+c.reason+`"}`+"\n" {
			t.Errorf("query: %d %s", resp.StatusCode, body)
		}
		if resp, _ := get(t, base+"/api/intel/external?path=%2Fx"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("external: %d", resp.StatusCode)
		}
	}
}

// GET /api/intel/file reads any file at the head, not only those the
// document cites, and refuses paths outside the repository.
func TestIntelFileReadsAnyFileAtTheHead(t *testing.T) {
	f := linktest.NewWithFiles(t, "pkg/util.go")
	document := fmt.Sprintf(`{"schema":"baum.review/1","review":{"repository":%q,"pull_request":7,"head":%q,"base":%q},"index":{"hunks":[{"id":"h0","path":"b.txt"}]}}`+"\n",
		linktest.Repository, f.Head, f.Base)
	var reads atomic.Int32
	server, base := start(t, Options{Document: []byte(document), File: func(ctx context.Context, review Review, path string) (locallink.FileResult, error) {
		reads.Add(1)
		return locallink.ReadFile(ctx, locallink.FileRequest{Dir: f.Repo, Repository: review.Repository, Head: review.Head, Path: path})
	}})
	held := server.CachedBytes()
	for path, want := range map[string]string{"pkg/util.go": "pkg/util.go\n", "c.txt": "c\n", "a.txt": "a\n"} {
		resp, body := get(t, base+"/api/intel/file?path="+url.QueryEscape(path))
		var answer fileAnswer
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &answer) != nil || answer.Content == nil || *answer.Content != want {
			t.Errorf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	// Nothing is kept: reading a file again reads it again, and the server
	// holds no more than before.
	before := reads.Load()
	get(t, base+"/api/intel/file?path=c.txt")
	if reads.Load() != before+1 {
		t.Errorf("a second read was answered from a cache")
	}
	if server.CachedBytes() != held {
		t.Errorf("the server holds %d bytes, %d before", server.CachedBytes(), held)
	}
	if resp, body := get(t, base+"/api/intel/file?path=gone.txt"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"content":null`) {
		t.Errorf("a missing file: %d %s", resp.StatusCode, body)
	}
	for _, path := range []string{"", "../x", "/etc/passwd", "a/../a.txt", "./a.txt"} {
		if resp, _ := get(t, base+"/api/intel/file?path="+url.QueryEscape(path)); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%q: %d, want 404", path, resp.StatusCode)
		}
	}
}
