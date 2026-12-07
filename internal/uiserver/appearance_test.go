package uiserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/repos"
)

func TestAppearanceSurvivesNewDaemonOrigin(t *testing.T) {
	path := filepath.Join(appdbtest.TempDir(t), "repos.sqlite")
	start := func() (*httptest.Server, func()) {
		t.Helper()
		registry, err := repos.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		handler := LocalAPI{Registry: registry}.Handler()
		server := httptest.NewServer(handler)
		return server, func() { server.Close(); handler.Close(); _ = registry.Close() }
	}
	call := func(server *httptest.Server, method, body string, code int) appearanceSettings {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+"/api/settings/appearance", strings.NewReader(body))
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
		var saved appearanceSettings
		if code == http.StatusOK {
			if err := json.NewDecoder(response.Body).Decode(&saved); err != nil {
				t.Fatal(err)
			}
		}
		saved.Themes = nil // compared in TestAppearanceThemes
		return saved
	}
	server, closeFirst := start()
	if got := call(server, "GET", "", 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "system", KeyHints: true, Sidebar: "pinned", ReviewPage: "full", HowItWorks: "pages"}) {
		t.Fatalf("defaults: %#v", got)
	}
	call(server, "PUT", `{"theme":"dark","key_hints":false,"page_modifier":"alt","sidebar":"folded","review_page":"tiles"}`, 200)
	for _, invalid := range []string{`{"theme":"sepia"}`, `{"page_modifier":"shift"}`, `{"key_hints":"false"}`, `{"sidebar":"hidden"}`, `{"review_page":"grid"}`, `{"review_page":""}`, `{"extra":true}`, `{} {}`} {
		call(server, "PUT", invalid, 400)
	}
	closeFirst()
	// Reopen the on-disk registry behind a newly allocated HTTP origin, as a
	// daemon restart does, with no browser storage or cookies carried over.
	server, closeSecond := start()
	defer closeSecond()
	if got := call(server, "GET", "", 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "dark", KeyHints: false, PageModifier: "alt", Sidebar: "folded", ReviewPage: "tiles", HowItWorks: "pages"}) {
		t.Fatalf("after restart: %#v", got)
	}
	if got := call(server, "PUT", `{"theme":"light"}`, 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "light", KeyHints: false, PageModifier: "alt", Sidebar: "folded", ReviewPage: "tiles", HowItWorks: "pages"}) {
		t.Fatalf("partial theme edit: %#v", got)
	}
	if got := call(server, "PUT", `{"key_hints":true}`, 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "light", KeyHints: true, PageModifier: "alt", Sidebar: "folded", ReviewPage: "tiles", HowItWorks: "pages"}) {
		t.Fatalf("partial hints edit: %#v", got)
	}
	// How it works is a page per section unless one scrolling page is chosen.
	if got := call(server, "PUT", `{"how_it_works":"one_page"}`, 200); got.HowItWorks != "one_page" {
		t.Fatalf("how_it_works = %q, want one_page", got.HowItWorks)
	}
	call(server, "PUT", `{"how_it_works":"scroll"}`, 400)
	if got := call(server, "PUT", `{"how_it_works":"pages"}`, 200); got.HowItWorks != "pages" {
		t.Fatalf("how_it_works = %q, want pages", got.HowItWorks)
	}
	// The Pull requests list folds units only once that is chosen.
	if got := call(server, "PUT", `{"pull_request_units":true}`, 200); !got.PullRequestUnits {
		t.Fatal("pull_request_units = false, want true")
	}
	if got := call(server, "PUT", `{"pull_request_units":false}`, 200); got.PullRequestUnits {
		t.Fatal("pull_request_units = true, want false")
	}
	if got := call(server, "PUT", `{"page_modifier":""}`, 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "light", KeyHints: true, Sidebar: "folded", ReviewPage: "tiles", HowItWorks: "pages"}) {
		t.Fatalf("page modifier back to the platform's: %#v", got)
	}
	if got := call(server, "PUT", `{"sidebar":"pinned"}`, 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "light", KeyHints: true, Sidebar: "pinned", ReviewPage: "tiles", HowItWorks: "pages"}) {
		t.Fatalf("sidebar pinned again: %#v", got)
	}
	if got := call(server, "PUT", `{"review_page":"full"}`, 200); !reflect.DeepEqual(got, appearanceSettings{LightTheme: "default-light", DarkTheme: "default-dark", Theme: "light", KeyHints: true, Sidebar: "pinned", ReviewPage: "full", HowItWorks: "pages"}) {
		t.Fatalf("review page back to the full review: %#v", got)
	}
}
