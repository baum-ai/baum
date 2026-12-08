package uiserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/store"
)

// Picking and unpicking a repository reach the registry and wake the
// scheduler like clone changes do.
func TestRepositoriesRoutesNotifyOnWrites(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	changed := 0
	handler := LocalAPI{Registry: registry, Config: config.Default(), Changed: func() { changed++ }}.Handler()
	defer handler.Close()
	for _, tt := range []struct {
		method, path, body string
		code, changed      int
	}{
		{"POST", "/api/repositories", `{"repository":"owner/repo"}`, 200, 1},
		{"GET", "/api/repositories", "", 200, 1},
		{"DELETE", "/api/repositories/owner/repo", "", 204, 2},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tt.method, "http://local"+tt.path, strings.NewReader(tt.body)))
		if w.Code != tt.code || changed != tt.changed {
			t.Fatalf("%s %s: %d %s, changed %d", tt.method, tt.path, w.Code, w.Body.String(), changed)
		}
	}
}

// The pull request's detail lists are the Update handler's, not discovery's
// under /api/prs/: a route left out would answer 404 and the app would fall
// back to listing the failing checks alone.
func TestLocalAPIRoutesPullRequestDetailsToUpdate(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	var reached []string
	update := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})
	prs := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	handler := LocalAPI{Registry: registry, Config: config.Default(), Update: update, PRs: prs}.Handler()
	defer handler.Close()
	paths := []string{
		"/api/prs/review-threads",
		"/api/prs/failing-checks",
		"/api/prs/checks",
		"/api/prs/check-log",
		"/api/prs/conflicts",
		"/api/prs/description",
	}
	for _, path := range paths {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "http://local"+path+"?repository=acme/demo&pr=7", nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("GET %s: %d %s, want the Update handler", path, w.Code, w.Body.String())
		}
	}
	if strings.Join(reached, ",") != strings.Join(paths, ",") {
		t.Fatalf("Update reached %v, want %v", reached, paths)
	}
}

// Each route the viewer serves for a document is registered with the app's
// router, or it is 404 there however the viewer answers it. A request without
// a selector reaches the document handlers, which refuse it as a bad request.
func TestLocalAPIRoutesCommitDetailsToTheDocument(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	handler := LocalAPI{Registry: registry, Config: config.Default(), Facts: &fakeFacts{}}.Handler()
	defer handler.Close()
	for _, path := range []string{
		"/api/commits",
		"/api/commit",
		"/api/commit-patch",
		"/api/file",
		"/api/css-variables",
		"/api/facts/commits",
		"/api/facts/commit",
		"/api/facts/commit-patch",
		"/api/intel/status",
		"/api/intel/file",
		"/api/intel/external",
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "http://local"+path+"?oid=abc&path=a.go", nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("GET %s: %d %s, want the document handler's 400", path, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "http://local/api/intel/query", strings.NewReader(`{"kind":"hover","path":"a.go","line":1}`)))
	if w.Code != http.StatusBadRequest {
		t.Errorf("POST /api/intel/query: %d %s, want the document handler's 400", w.Code, w.Body.String())
	}
}

func TestLocalAPISelectorsAndSecretFreeSettings(t *testing.T) {
	ctx := context.Background()
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	dir := appdbtest.TempDir(t)
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "https://github.com/owner/repo"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(b), err)
		}
	}
	clone, err := registry.Add(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := store.Open(clone.CommonDir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	const id, clipID = "att_0123456789abcdef0123456789abcdef", "att_00000000000000000000000000000c11"
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	clip, err := os.ReadFile("../../bundle/testdata/video/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	document := []byte(fmt.Sprintf(`{"review":{"repository":"owner/repo","pull_request":7,"version":1},"index":{"attachments":[{"id":%q},{"id":%q}],"hunks":[{"id":"h_000000000001","path":"a.go","new_range":[3,1],"github_url":"diff-storedR3","diff":{"header":"@@ -3 +3 @@","lines":[]}}]}}`, id, clipID))
	if err = versions.Put(ctx, store.Key{Repository: "owner/repo", Number: 7}, store.Version{}, store.Version{Metadata: store.Metadata{Version: 1}, Document: document, Attachments: []store.Attachment{{ID: id, ContentType: "image/png", Bytes: png}, {ID: clipID, ContentType: "video/mp4", Bytes: clip}}}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.GitHubToken = "secret-github"
	cfg.AnthropicAPIKey = "secret-model"
	handler := LocalAPI{Registry: registry, Config: cfg}.Handler()
	defer handler.Close()
	selector := "?clone=" + clone.ID + "&pr=7"
	for _, tt := range []struct {
		path string
		code int
	}{{"/api/repos", 200}, {"/api/repositories", 200}, {"/api/settings", 200}, {"/api/diagnostics", 200}, {"/api/document" + selector, 200}, {"/api/versions" + selector, 200}, {"/api/sessions" + selector, 200}, {"/api/attachments/" + id + selector, 200}, {"/api/document?clone=/tmp&pr=7", 404}, {"/api/document?clone=" + clone.ID + "&pr=8", 404}, {"/api/document?pr=7", 400}, {"/api/attachments/att_ffffffffffffffffffffffffffffffff" + selector, 404}, {"/api/jobs", 200}} {
		t.Run(tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", "http://local"+tt.path, nil))
			if w.Code != tt.code {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "secret-github") || strings.Contains(w.Body.String(), "secret-model") {
				t.Fatal("credentials exposed")
			}
			if strings.HasPrefix(tt.path, "/api/attachments/"+id) && w.Header().Get("Content-Type") != "image/png" {
				t.Fatal("wrong media type")
			}
			// The store kept the hunk without its evidence; the document is
			// served with the derived fragment.
			if tt.path == "/api/document"+selector && !strings.Contains(w.Body.String(), `"new_range":[3,1],"github_url":"`+bundle.HunkDiffURL("a.go", 3)+`"}]`) {
				t.Fatalf("document served as %s", w.Body.String())
			}
		})
	}
	// A clip is served from its file and answers the range requests playback makes.
	ranged := httptest.NewRequest("GET", "http://local/api/attachments/"+clipID+selector, nil)
	ranged.Header.Set("Range", "bytes=4-7")
	served := httptest.NewRecorder()
	handler.ServeHTTP(served, ranged)
	if served.Code != http.StatusPartialContent || served.Body.String() != "ftyp" || served.Header().Get("Content-Type") != "video/mp4" || served.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("range: %d %q %v", served.Code, served.Body.String(), served.Header())
	}
	// Registry writes are still rejected by the enclosing server before routing.
	s, err := New(Options{API: handler})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.listener.Close() }()
	w := request(t, s, "DELETE", "/api/repos/"+clone.ID, "", "https://evil.example", "application/json", "Bearer "+s.launch, "{}")
	if w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	list, err := registry.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatal("CSRF removed registry record", err)
	}
}

func TestLocalAPIJobConcurrency(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	applied := 0
	handler := LocalAPI{Registry: registry, Config: config.Default(), ConcurrencyChanged: func(n int) { applied = n }}.Handler()
	defer handler.Close()
	current := func() int {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
		var body struct {
			JobConcurrency int `json:"job_concurrency"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(rec.Body.String(), err)
		}
		return body.JobConcurrency
	}
	put := func(body string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings/job-concurrency", strings.NewReader(body)))
		return rec.Code
	}
	if n := current(); n != repos.MaxJobConcurrency {
		t.Fatalf("default = %d", n)
	}
	if code := put(`{"job_concurrency":2}`); code != 200 || applied != 2 || current() != 2 {
		t.Fatalf("PUT = %d, applied %d, now %d", code, applied, current())
	}
	for _, body := range []string{`{"job_concurrency":0}`, `{"job_concurrency":5}`, `{}`, `{"concurrency":2}`} {
		if code := put(body); code != 400 {
			t.Errorf("%s = %d", body, code)
		}
	}
	if applied != 2 || current() != 2 {
		t.Fatalf("a refused PUT changed it: applied %d, now %d", applied, current())
	}
}

func TestLocalAPITimeLimits(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	handler := LocalAPI{Registry: registry, Config: config.Default()}.Handler()
	defer handler.Close()
	type limits struct {
		Review  int `json:"review_time_limit_minutes"`
		Run     int `json:"run_time_limit_minutes"`
		Session int `json:"session_time_limit_minutes"`
	}
	current := func() limits {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
		var body limits
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(rec.Body.String(), err)
		}
		return body
	}
	put := func(body string) (int, limits) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings/time-limits", strings.NewReader(body)))
		var answer limits
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		return rec.Code, answer
	}
	// The session panel has no limit by default.
	if got := current(); got != (limits{10, 30, 0}) {
		t.Fatalf("defaults = %+v", got)
	}
	if code, answer := put(`{"review_time_limit_minutes":15,"run_time_limit_minutes":60}`); code != 200 || answer != (limits{15, 60, 0}) || current() != answer {
		t.Fatalf("PUT = %d %+v, now %+v", code, answer, current())
	}
	prefs, err := registry.Preferences(context.Background())
	if err != nil || prefs.ReviewTimeLimit != 15 || prefs.RunTimeLimit != 60 || prefs.SessionTimeLimit != nil {
		t.Fatalf("stored %+v, %v", prefs, err)
	}
	// The session limit is set on its own, apart from the fix limit, and
	// one left out keeps the saved one.
	if code, answer := put(`{"review_time_limit_minutes":15,"run_time_limit_minutes":60,"session_time_limit_minutes":90}`); code != 200 || answer != (limits{15, 60, 90}) {
		t.Fatalf("PUT session = %d %+v", code, answer)
	}
	if code, answer := put(`{"review_time_limit_minutes":15,"run_time_limit_minutes":60}`); code != 200 || answer != (limits{15, 60, 90}) {
		t.Fatalf("PUT without session = %d %+v", code, answer)
	}
	if code, answer := put(`{"review_time_limit_minutes":15,"run_time_limit_minutes":60,"session_time_limit_minutes":0}`); code != 200 || answer != (limits{15, 60, 0}) {
		t.Fatalf("PUT no session limit = %d %+v", code, answer)
	}
	if prefs, err := registry.Preferences(context.Background()); err != nil || prefs.SessionTimeLimit == nil || *prefs.SessionTimeLimit != 0 {
		t.Fatalf("stored %+v, %v", prefs, err)
	}
	for _, body := range []string{`{"review_time_limit_minutes":15,"run_time_limit_minutes":60,"session_time_limit_minutes":-1}`, `{"review_time_limit_minutes":15,"run_time_limit_minutes":60,"session_time_limit_minutes":241}`, `{"review_time_limit_minutes":0,"run_time_limit_minutes":30}`, `{"review_time_limit_minutes":10,"run_time_limit_minutes":241}`, `{"review_time_limit_minutes":10}`, `{}`, `{"review_minutes":10,"run_time_limit_minutes":30}`} {
		if code, _ := put(body); code != 400 {
			t.Errorf("%s = %d", body, code)
		}
	}
	if current() != (limits{15, 60, 0}) {
		t.Fatalf("a refused PUT changed them: %+v", current())
	}
}

func TestLocalAPIAgentEnvironment(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	cfg := config.Default()
	cfg.AgentEnv = map[string]string{"FROM_FILE": "1"}
	handler := LocalAPI{Registry: registry, Config: cfg}.Handler()
	defer handler.Close()
	settings := func() (env map[string]string, source string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
		var body struct {
			AgentEnv       map[string]string `json:"agent_env"`
			AgentEnvSource string            `json:"agent_env_source"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(rec.Body.String(), err)
		}
		return body.AgentEnv, body.AgentEnvSource
	}
	put := func(body string) int {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings/agent-env", strings.NewReader(body)))
		return rec.Code
	}
	fixAgent := func() (string, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
		var body struct {
			FixBackend *string `json:"fix_backend"`
			FixModel   *string `json:"fix_model"`
			FixNetwork *bool   `json:"fix_network"`
			FixBots    *struct {
				Mode   string   `json:"mode"`
				Logins []string `json:"logins"`
			} `json:"fix_bots"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.FixBackend == nil || body.FixModel == nil || body.FixNetwork == nil || body.FixBots == nil || body.FixBots.Logins == nil || body.FixBots.Mode != "except" {
			t.Fatal(rec.Body.String(), err)
		}
		if !*body.FixNetwork {
			t.Fatal("fix network off by default: " + rec.Body.String())
		}
		return *body.FixBackend, *body.FixModel
	}
	if b, m := fixAgent(); b != "" || m != "" {
		t.Fatalf("unset fix agent %q %q", b, m)
	}
	if _, err := registry.UpdatePreferences(context.Background(), func(p repos.Preferences) repos.Preferences {
		backend, model := config.BackendCodex, "gpt-fix"
		p.FixBackend, p.FixModel = &backend, &model
		return p
	}); err != nil {
		t.Fatal(err)
	}
	if b, m := fixAgent(); b != "codex" || m != "gpt-fix" {
		t.Fatalf("fix agent %q %q", b, m)
	}
	if _, err := registry.UpdatePreferences(context.Background(), func(p repos.Preferences) repos.Preferences {
		p.FixBackend, p.FixModel = nil, nil
		return p
	}); err != nil {
		t.Fatal(err)
	}
	if env, source := settings(); env["FROM_FILE"] != "1" || source != "file" {
		t.Fatalf("before a choice: %v from %q", env, source)
	}
	if code := put(`{"agent_env":{"GIT_CONFIG_GLOBAL":"~/agent.gitconfig"}}`); code != 200 {
		t.Fatalf("PUT = %d", code)
	}
	if env, source := settings(); len(env) != 1 || env["GIT_CONFIG_GLOBAL"] != "~/agent.gitconfig" || source != "app" {
		t.Fatalf("after the app's choice: %v from %q", env, source)
	}
	if code := put(`{"agent_env":{"1BAD":"x"}}`); code != 400 {
		t.Fatalf("an invalid name = %d", code)
	}
	if code := put(`{"agent_env":{}}`); code != 200 {
		t.Fatalf("clearing = %d", code)
	}
	if env, source := settings(); env["FROM_FILE"] != "1" || source != "file" {
		t.Fatalf("after clearing: %v from %q", env, source)
	}
}

// The Settings routes never answer with a secret's value: they say it is set,
// and a save keeps it by name.
func TestLocalAPIAgentEnvironmentMasksSecrets(t *testing.T) {
	registry, err := repos.Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registry.Close() }()
	handler := LocalAPI{Registry: registry, Config: config.Default()}.Handler()
	defer handler.Close()
	const apiKey = "sk-ant-api03-SENTINELSECRETVALUE-wxyz"
	awsKey := "AKIA" + "Z3MQ5TNV2XWB7KDL"
	type answer struct {
		AgentEnv       map[string]string `json:"agent_env"`
		AgentEnvMasked map[string]string `json:"agent_env_masked"`
	}
	call := func(method, path, body string) (int, answer, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		var a answer
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
				t.Fatal(rec.Body.String(), err)
			}
		}
		return rec.Code, a, rec.Body.String()
	}
	saved := func() map[string]string {
		t.Helper()
		prefs, err := registry.Preferences(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return prefs.AgentEnv
	}
	body := fmt.Sprintf(`{"agent_env":{"ANTHROPIC_API_KEY":%q,"STASH":%q,"CLAUDE_CONFIG_DIR":"~/.claude-work","GIT_AUTHOR_EMAIL":"dev@example.com","PIN":"1"}}`, apiKey, awsKey)
	code, put, raw := call("PUT", "/api/settings/agent-env", body)
	if code != 200 || strings.Contains(raw, "SENTINELSECRET") || strings.Contains(raw, awsKey) {
		t.Fatalf("PUT = %d %s", code, raw)
	}
	_, got, raw := call("GET", "/api/settings", "")
	for _, a := range []answer{put, got} {
		if a.AgentEnv["ANTHROPIC_API_KEY"] != "" || a.AgentEnvMasked["ANTHROPIC_API_KEY"] != "ends in wxyz" || a.AgentEnv["STASH"] != "" || a.AgentEnvMasked["STASH"] == "" ||
			a.AgentEnv["CLAUDE_CONFIG_DIR"] != "~/.claude-work" || a.AgentEnv["GIT_AUTHOR_EMAIL"] != "dev@example.com" || a.AgentEnv["PIN"] != "1" || len(a.AgentEnvMasked) != 2 {
			t.Fatalf("answered %+v", a)
		}
	}
	if strings.Contains(raw, "SENTINELSECRET") || strings.Contains(raw, awsKey) {
		t.Fatalf("GET /api/settings has a secret: %s", raw)
	}
	// The app sends the names it keeps, a changed path, and leaves STASH out.
	if code, _, raw := call("PUT", "/api/settings/agent-env", `{"agent_env":{"CLAUDE_CONFIG_DIR":"~/.claude"},"keep":["ANTHROPIC_API_KEY"]}`); code != 200 {
		t.Fatalf("keeping = %d %s", code, raw)
	}
	if env := saved(); len(env) != 2 || env["ANTHROPIC_API_KEY"] != apiKey || env["CLAUDE_CONFIG_DIR"] != "~/.claude" {
		t.Fatalf("saved %v", env)
	}
	// A renamed hidden variable takes its value to its new name.
	if code, _, raw := call("PUT", "/api/settings/agent-env", `{"agent_env":{"CLAUDE_CONFIG_DIR":"~/.claude"},"renamed":{"CLAUDE_API_KEY":"ANTHROPIC_API_KEY"}}`); code != 200 {
		t.Fatalf("renaming = %d %s", code, raw)
	}
	if env := saved(); len(env) != 2 || env["CLAUDE_API_KEY"] != apiKey || env["CLAUDE_CONFIG_DIR"] != "~/.claude" {
		t.Fatalf("saved %v", env)
	}
	// Under a name that does not look secret, a kept value stays hidden.
	for _, path := range []string{"PUT", "GET"} {
		var a answer
		if path == "PUT" {
			_, a, _ = call("PUT", "/api/settings/agent-env", `{"agent_env":{"CLAUDE_CONFIG_DIR":"~/.claude"},"renamed":{"STASHED":"CLAUDE_API_KEY"}}`)
		} else {
			_, a, _ = call("GET", "/api/settings", "")
		}
		if a.AgentEnv["STASHED"] != "" || a.AgentEnvMasked["STASHED"] != "ends in wxyz" {
			t.Fatalf("%s answered the renamed value: %+v", path, a)
		}
	}
	if code, _, raw := call("PUT", "/api/settings/agent-env", `{"agent_env":{"CLAUDE_CONFIG_DIR":"~/.claude"},"renamed":{"ANTHROPIC_API_KEY":"STASHED"}}`); code != 200 {
		t.Fatalf("renaming back = %d %s", code, raw)
	}
	// A replaced value is the one given.
	if code, _, _ := call("PUT", "/api/settings/agent-env", `{"agent_env":{"ANTHROPIC_API_KEY":"new"}}`); code != 200 || saved()["ANTHROPIC_API_KEY"] != "new" {
		t.Fatalf("replacing = %d, %v", code, saved())
	}
	for _, body := range []string{`{"agent_env":{},"keep":["NOT_SET"]}`, `{"agent_env":{"ANTHROPIC_API_KEY":"x"},"keep":["ANTHROPIC_API_KEY"]}`,
		`{"agent_env":{},"renamed":{"B":"NOT_SET"}}`, `{"agent_env":{"B":"x"},"renamed":{"B":"ANTHROPIC_API_KEY"}}`,
		`{"agent_env":{},"keep":["ANTHROPIC_API_KEY"],"renamed":{"ANTHROPIC_API_KEY":"ANTHROPIC_API_KEY"}}`} {
		if code, _, _ := call("PUT", "/api/settings/agent-env", body); code != 400 {
			t.Errorf("%s = %d", body, code)
		}
	}
	if env := saved(); len(env) != 1 || env["ANTHROPIC_API_KEY"] != "new" {
		t.Fatalf("a refused PUT changed it: %v", env)
	}
}
