package uiserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/codeintel"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/repos"
)

func TestLanguageServerSettingsRoutes(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()

	// Without CodeIntel, GET reports available: false and mutations return 503.
	noIntel := LocalAPI{Registry: registry, Config: config.Default()}.Handler()
	defer noIntel.Close()

	rec := httptest.NewRecorder()
	noIntel.ServeHTTP(rec, httptest.NewRequest("GET", "http://local/api/settings/language-servers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET without CodeIntel: %d %s", rec.Code, rec.Body.String())
	}
	var resp codeintel.ServersResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Available || len(resp.Servers) != 0 {
		t.Fatalf("unexpected response without CodeIntel: %+v, err=%v", resp, err)
	}

	rec = httptest.NewRecorder()
	noIntel.ServeHTTP(rec, httptest.NewRequest("POST", "http://local/api/settings/language-servers/typescript/install", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST without CodeIntel: %d, want 503", rec.Code)
	}

	// With CodeIntel, GET lists all 4 languages and unknown IDs return 404.
	serversDir := filepath.Join(t.TempDir(), "language-servers")
	intel := codeintel.New(codeintel.Options{
		Dir:        filepath.Join(t.TempDir(), "code-intel"),
		ServersDir: serversDir,
	})
	defer intel.Close()

	h := LocalAPI{Registry: registry, Config: config.Default(), CodeIntel: intel}.Handler()
	defer h.Close()

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "http://local/api/settings/language-servers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with CodeIntel: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Available || resp.Dir != serversDir || len(resp.Servers) != 4 {
		t.Fatalf("unexpected servers response: %+v", resp)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "http://local/api/settings/language-servers/bogus/install", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST unknown: %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "http://local/api/settings/language-servers/bogus", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE unknown: %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "http://local/api/settings/language-servers/typescript", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE typescript: %d %s", rec.Code, rec.Body.String())
	}
}
