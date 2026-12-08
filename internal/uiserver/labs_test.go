package uiserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/repos"
)

// Labs settings are off until turned on; the route saves the change and
// refuses what it does not know.
func TestLabsSettings(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	handler := LocalAPI{Registry: registry}.Handler()
	t.Cleanup(handler.Close)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	call := func(method, body string, code int) labsSettings {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+"/api/settings/labs", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != code {
			t.Fatalf("%s %s: got %d, want %d", method, body, response.StatusCode, code)
		}
		var got labsSettings
		if code == http.StatusOK {
			if err := json.NewDecoder(response.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	if call("GET", "", 200).Sync {
		t.Fatal("sync is on by default")
	}
	if got := call("PUT", `{"sync":true}`, 200); !got.Sync {
		t.Fatalf("sync not turned on: %+v", got)
	}
	if prefs, err := registry.Preferences(context.Background()); err != nil || !prefs.Labs.SyncOn() {
		t.Fatalf("not saved: %v", err)
	}
	if got := call("PUT", `{}`, 200); !got.Sync {
		t.Error("an empty change turned sync off")
	}
	for _, invalid := range []string{`{"sync":"yes"}`, `{"tile_reviews":true}`, `{"other":true}`, `{} {}`} {
		call("PUT", invalid, 400)
	}
	if got := call("PUT", `{"sync":false}`, 200); got.Sync || call("GET", "", 200).Sync {
		t.Error("sync not turned off")
	}
}
