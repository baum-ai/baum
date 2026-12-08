package repos

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/appdb/appdbtest"
	"github.com/baum-ai/baum/internal/config"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("git %v: %s %v", args, out, e)
	}
}
func clone(t *testing.T, remote string) string {
	t.Helper()
	p := appdbtest.TempDir(t)
	git(t, p, "init")
	git(t, p, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "init")
	git(t, p, "remote", "add", "origin", remote)
	return p
}
func registry(t *testing.T) *Registry {
	t.Helper()
	r, e := Open(filepath.Join(appdbtest.TempDir(t), "registry.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}
func TestClonesAndSettings(t *testing.T) {
	ctx := context.Background()
	r := registry(t)
	p := clone(t, "https://github.com/Owner/Repo.git")
	s := Settings{Automatic: new(true)}
	c, e := r.Add(ctx, p, &s)
	if e != nil {
		t.Fatal(e)
	}
	wt := filepath.Join(appdbtest.TempDir(t), "linked")
	git(t, p, "worktree", "add", "-b", "linked", wt)
	w, e := r.Add(ctx, wt, nil)
	if e != nil {
		t.Fatal(e)
	}
	other, e := r.Add(ctx, clone(t, "https://github.com/owner/repo"), nil)
	if e != nil {
		t.Fatal(e)
	}
	if w.ID == c.ID || other.ID == c.ID || w.CommonDir != c.CommonDir || other.CommonDir == c.CommonDir || w.Repository != "owner/repo" || !explicitlyOn(w.Settings.Automatic) {
		t.Fatalf("clones %#v %#v %#v", c, w, other)
	}
	again, e := r.Add(ctx, p, nil)
	if e != nil || !explicitlyOn(again.Settings.Automatic) {
		t.Fatalf("idempotent %#v %v", again, e)
	}
	git(t, p, "remote", "set-url", "origin", "https://github.com/owner/replaced")
	list, e := r.List(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range list {
		if (v.ID == c.ID || v.ID == w.ID) && v.Available {
			t.Fatal("changed remote available")
		}
	}
	if e = os.RemoveAll(other.Path); e != nil {
		t.Fatal(e)
	}
	list, e = r.List(ctx)
	if e != nil || len(list) != 3 {
		t.Fatalf("missing retained %v %v", list, e)
	}
	for _, v := range list {
		if v.ID == other.ID && v.Available {
			t.Fatal("missing available")
		}
	}
	if e = r.Remove(ctx, other.Path); e != nil {
		t.Fatal(e)
	}
	if e = r.UpdateRepository(ctx, c.Repository, Settings{}); e != nil {
		t.Fatal(e)
	}
	if e = r.Remove(ctx, w.ID); e != nil {
		t.Fatal(e)
	}
}
func TestRejectAndFallback(t *testing.T) {
	r := registry(t)
	ctx := context.Background()
	for _, p := range []string{filepath.Join(appdbtest.TempDir(t), "gone"), appdbtest.TempDir(t), clone(t, "https://gitlab.com/owner/repo")} {
		if _, e := r.Add(ctx, p, nil); e == nil {
			t.Fatal("accepted", p)
		}
	}
	p := clone(t, "https://gitlab.com/owner/repo")
	git(t, p, "remote", "add", "upstream", "https://token:secret@github.com/owner/repo")
	c, e := r.Add(ctx, p, nil)
	if e != nil || c.Settings.Automatic != nil || c.Repository != "owner/repo" {
		t.Fatalf("%#v %v", c, e)
	}
	t.Setenv("GH_HOST", "git.example.com")
	enterprise, e := r.Add(ctx, clone(t, "https://git.example.com/owner/repo"), nil)
	if e != nil || enterprise.Repository == c.Repository {
		t.Fatalf("enterprise %#v %v", enterprise, e)
	}
}
func TestPermissionsAndConcurrentProcesses(t *testing.T) {
	if os.Getenv("BAUM_REGISTRY_CHILD") != "" {
		r, e := Open(os.Getenv("BAUM_REGISTRY_DB"))
		if e != nil {
			t.Fatal(e)
		}
		defer func() { _ = r.Close() }()
		if _, e = r.Add(context.Background(), os.Getenv("BAUM_REGISTRY_CLONE"), nil); e != nil {
			t.Fatal(e)
		}
		return
	}
	path := filepath.Join(appdbtest.TempDir(t), "registry.sqlite")
	if runtime.GOOS != "windows" {
		if e := os.WriteFile(path, nil, 0644); e != nil {
			t.Fatal(e)
		}
		if db, e := Open(path); e == nil {
			_ = db.Close()
			t.Fatal("accepted a public database file")
		}
		if e := os.Remove(path); e != nil {
			t.Fatal(e)
		}
	}
	r, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = r.Close() }()
	info, e := os.Stat(path)
	if e != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v %v", info, e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		p := clone(t, fmt.Sprintf("https://github.com/owner/repo%d", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestPermissionsAndConcurrentProcesses$")
			cmd.Env = append(os.Environ(), "BAUM_REGISTRY_CHILD=1", "BAUM_REGISTRY_DB="+path, "BAUM_REGISTRY_CLONE="+p)
			if out, e := cmd.CombinedOutput(); e != nil {
				t.Errorf("child: %s %v", out, e)
			}
		}()
	}
	wg.Wait()
	list, e := r.List(context.Background())
	if e != nil || len(list) != 4 {
		t.Fatalf("lost writes %d %v", len(list), e)
	}
}
func TestHTTP(t *testing.T) {
	r := registry(t)
	h := r.Handler()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	p := clone(t, "https://github.com/owner/repo")
	check := func(path string) string {
		t.Helper()
		w := request(http.MethodGet, "/api/repos/check?path="+url.QueryEscape(path), "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := check(p); got != `{"valid":true,"repository":"owner/repo"}` {
		t.Fatal(got)
	}
	if got := check(appdbtest.TempDir(t)); !strings.Contains(got, `"valid":false`) || !strings.Contains(got, "not a git working tree") {
		t.Fatal(got)
	}
	body, _ := json.Marshal(map[string]string{"path": p})
	w := request("POST", "/api/repos", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var c Clone
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	if got := check(p); got != `{"valid":true,"repository":"owner/repo","registered":true}` {
		t.Fatal(got)
	}
	for _, body := range []string{`{"unknown":1}`, `{"daily_cap":-1}`, `{"backend":"no"}`, `{} {}`, `{"model":""}`} {
		if w = request("PUT", "/api/repos/"+c.ID+"/settings", body); w.Code != 400 {
			t.Fatal(body, w.Code)
		}
	}
	// An older app still sends the daily cap baum no longer has: it is
	// ignored, not refused.
	if w = request("PUT", "/api/repos/"+c.ID+"/settings", `{"automatic":true,"backend":null,"model":null,"daily_cap":0}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w = request(http.MethodGet, "/api/repos", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"automatic":true`) || strings.Contains(w.Body.String(), "daily_cap") {
		t.Fatal(w.Code, w.Body)
	}
	if w = request("DELETE", "/api/repos/"+c.ID, ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w = request("DELETE", "/api/repos/"+c.ID, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestSpecialDatabasePath(t *testing.T) {
	name := "with?#space "
	if runtime.GOOS == "windows" {
		name = "with# space" // Windows forbids '?' and trailing spaces in directory names.
	}
	p := filepath.Join(appdbtest.TempDir(t), name, "repos.sqlite")
	r, e := Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = r.Close() }()
	if _, e = r.Add(context.Background(), clone(t, "https://github.com/owner/repo"), nil); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(p); e != nil {
		t.Fatal(e)
	}
}

func TestConcurrentSettingsPatches(t *testing.T) {
	p := clone(t, "https://github.com/owner/repo")
	path := filepath.Join(appdbtest.TempDir(t), "repos.sqlite")
	r, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = r.Close() }()
	other, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = other.Close() }()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, db := range []*Registry{r, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, e := db.AddPatch(context.Background(), p, func(s Settings) (Settings, error) {
				if i == 0 {
					s.Automatic = new(true)
				} else {
					s.Decisions = new(false)
				}
				return s, nil
			})
			if e != nil {
				t.Error(e)
			}
		}()
	}
	close(start)
	wg.Wait()
	list, e := r.List(context.Background())
	if e != nil || len(list) != 1 || !explicitlyOn(list[0].Settings.Automatic) || list[0].Settings.Decisions == nil || *list[0].Settings.Decisions {
		t.Fatalf("lost settings %#v %v", list, e)
	}
}

// Each pull requests choice covers what it names; all covers pull requests
// the viewer neither authored nor was asked to review.
func TestPreferencesCoverTheChosenPullRequests(t *testing.T) {
	for _, tc := range []struct {
		choice                       string
		authored, requested, neither bool
	}{
		{"", true, true, false},
		{PullRequestsAuthored, true, false, false},
		{PullRequestsRequested, false, true, false},
		{PullRequestsAll, true, true, true},
		// The saved inboxes decide, not Covers.
		{PullRequestsInboxes, false, false, false},
	} {
		p := Preferences{PullRequests: tc.choice}
		if p.Validate() != nil {
			t.Fatalf("%q rejected", tc.choice)
		}
		if got := [3]bool{p.Covers(true, false), p.Covers(false, true), p.Covers(false, false)}; got != [3]bool{tc.authored, tc.requested, tc.neither} {
			t.Fatalf("%q covers %v", tc.choice, got)
		}
	}
	if (Preferences{PullRequests: "everyone"}).Validate() == nil {
		t.Fatal("unknown choice accepted")
	}
}

func TestPreferencesConcurrencyFallsBackToTheMaximum(t *testing.T) {
	for stored, want := range map[int]int{0: MaxJobConcurrency, 2: 2, MaxJobConcurrency + 1: MaxJobConcurrency, -1: MaxJobConcurrency} {
		p := Preferences{JobConcurrency: stored}
		if got := p.Concurrency(); got != want {
			t.Errorf("stored %d: %d, want %d", stored, got, want)
		}
		if err := p.Validate(); err != nil {
			t.Errorf("stored %d blocks other settings: %v", stored, err)
		}
	}
}
func TestPreferencesTimeLimitsReplaceTheFiles(t *testing.T) {
	global := config.Default()
	got := (Preferences{ReviewTimeLimit: 20, RunTimeLimit: 90}).Resolve(global).Budgets
	if time.Duration(got.ReviewTimeout) != 20*time.Minute || time.Duration(got.RunTimeout) != 90*time.Minute {
		t.Fatalf("set limits: %+v", got)
	}
	for _, p := range []Preferences{{}, {ReviewTimeLimit: -1, RunTimeLimit: MaxTimeLimit + 1}} {
		if got := p.Resolve(global).Budgets; got != global.Budgets {
			t.Errorf("%+v changed the file's budgets: %+v", p, got)
		}
		if err := p.Validate(); err != nil {
			t.Errorf("%+v blocks other settings: %v", p, err)
		}
	}
	// The session panel's limit is its own, no limit by default, and the
	// app can set it, or no limit over a file's.
	if global.Budgets.SessionTimeout != 0 {
		t.Errorf("default session limit: %v", global.Budgets.SessionTimeout)
	}
	fileLimited := global
	fileLimited.Budgets.SessionTimeout = config.Duration(time.Hour)
	for stored, want := range map[int]time.Duration{0: 0, 45: 45 * time.Minute} {
		got := (Preferences{SessionTimeLimit: &stored}).Resolve(fileLimited).Budgets
		if time.Duration(got.SessionTimeout) != want || got.RunTimeout != global.Budgets.RunTimeout {
			t.Errorf("session limit %d: %+v", stored, got)
		}
	}
	for _, stored := range []int{-1, MaxTimeLimit + 1} {
		if got := (Preferences{SessionTimeLimit: &stored}).Resolve(fileLimited).Budgets; got != fileLimited.Budgets {
			t.Errorf("session limit %d changed the file's: %+v", stored, got)
		}
	}
	if ValidateTimeLimit(0) != nil || ValidateTimeLimit(MaxTimeLimit) != nil || ValidateTimeLimit(MaxTimeLimit+1) == nil || ValidateTimeLimit(-1) == nil {
		t.Error("ValidateTimeLimit bounds")
	}
}

func TestPreferencesFixAgent(t *testing.T) {
	claude, codex, cursor := config.BackendClaude, config.BackendCodex, config.BackendCursorAgent
	for _, b := range []*config.Backend{nil, &claude, &codex} {
		if err := (Preferences{FixBackend: b}).Validate(); err != nil {
			t.Fatalf("%v rejected: %v", b, err)
		}
	}
	if err := (Preferences{FixBackend: &cursor}).Validate(); err == nil || err.Error() != "fixes run with Claude Code or Codex only" {
		t.Fatalf("cursor-agent: %v", err)
	}
	long := strings.Repeat("m", 257)
	if (Preferences{FixBackend: &claude, FixModel: &long}).Validate() == nil {
		t.Fatal("long fix model accepted")
	}
	short, empty := "sonnet", ""
	if (Preferences{FixModel: &short}).Validate() == nil {
		t.Fatal("a fix model without a fix agent accepted")
	}
	if err := (Preferences{FixModel: &empty}).Validate(); err != nil {
		t.Fatalf("an empty fix model without a fix agent: %v", err)
	}
	review := config.Config{Backend: config.BackendCursorAgent, Model: "review-model"}
	if got := (Preferences{}).ResolveFix(review); got.Backend != review.Backend || got.Model != review.Model {
		t.Fatalf("same as reviews: %+v", got)
	}
	if got := (Preferences{FixModel: &long}).ResolveFix(review); got.Backend != review.Backend || got.Model != review.Model {
		t.Fatalf("a model without a backend: %+v", got)
	}
	if got := (Preferences{FixBackend: &codex}).ResolveFix(review); got.Backend != config.BackendCodex || got.Model != "" {
		t.Fatalf("default model: %+v", got)
	}
	model := " gpt-fix "
	if got := (Preferences{FixBackend: &codex, FixModel: &model}).ResolveFix(review); got.Backend != config.BackendCodex || got.Model != "gpt-fix" {
		t.Fatalf("fix agent: %+v", got)
	}
}

func TestPreferencesUnitAgent(t *testing.T) {
	claude, codex, cursor := config.BackendClaude, config.BackendCodex, config.BackendCursorAgent
	for _, b := range []*config.Backend{nil, &claude, &codex} {
		if err := (Preferences{UnitBackend: b}).Validate(); err != nil {
			t.Fatalf("%v rejected: %v", b, err)
		}
	}
	if err := (Preferences{UnitBackend: &cursor}).Validate(); err == nil || err.Error() != "unit reviews run with Claude Code or Codex only" {
		t.Fatalf("cursor-agent: %v", err)
	}
	opus, high := "claude-opus-5-5", "high"
	if (Preferences{UnitModel: &opus}).Validate() == nil || (Preferences{UnitEffort: &high}).Validate() == nil {
		t.Fatal("a unit model or effort without a unit agent accepted")
	}
	review := config.Config{Backend: config.BackendClaude, Model: "review-model", Effort: "low", ClaudeConfigDir: "/work"}
	// The default follows the reviews: nothing changes until an agent is chosen.
	if got := (Preferences{}).ResolveUnit(review); got.Backend != review.Backend || got.Model != review.Model || got.Effort != review.Effort {
		t.Fatalf("same as reviews: %+v", got)
	}
	if got := (Preferences{UnitBackend: &codex}).ResolveUnit(review); got.Backend != config.BackendCodex || got.Model != "" || got.Effort != "" {
		t.Fatalf("default model: %+v", got)
	}
	model := " claude-opus-5-5 "
	got := (Preferences{UnitBackend: &claude, UnitModel: &model, UnitEffort: &high}).ResolveUnit(review)
	if got.Backend != config.BackendClaude || got.Model != "claude-opus-5-5" || got.Effort != "high" || got.ClaudeConfigDir != "/work" {
		t.Fatalf("unit agent: %+v", got)
	}
}

func TestPreferencesExtractionBackend(t *testing.T) {
	claude, codex, anthropic, cursor, auto := config.BackendClaude, config.BackendCodex, config.BackendAnthropic, config.BackendCursorAgent, config.BackendAuto
	for _, b := range []*config.Backend{nil, &claude, &codex} {
		if err := (Preferences{Decisions: DecisionPreferences{Backend: b}}).ValidateChange(Preferences{}); err != nil {
			t.Fatalf("%v rejected: %v", b, err)
		}
	}
	for _, b := range []*config.Backend{&anthropic, &cursor, &auto} {
		if (Preferences{Decisions: DecisionPreferences{Backend: b}}).ValidateChange(Preferences{}) == nil {
			t.Fatalf("%s accepted", *b)
		}
	}
	// A retired backend stored by a pre-release version does not block saving
	// other settings, but choosing it anew is refused.
	stored := Preferences{Backend: &cursor, Decisions: DecisionPreferences{Backend: &anthropic}}
	if err := stored.ValidateChange(stored); err != nil {
		t.Fatalf("stored retired backends block saving: %v", err)
	}
	if (Preferences{Backend: &cursor}).ValidateChange(Preferences{}) == nil || (Preferences{Backend: &anthropic}).ValidateChange(Preferences{}) == nil {
		t.Fatal("a retired review backend was accepted")
	}
}

// Fix network access is on unless turned off, and needs no fix agent.
func TestPreferencesFixNetwork(t *testing.T) {
	if !(Preferences{}).FixNetworkAllowed() {
		t.Fatal("nil fix network is off")
	}
	off, on := false, true
	if (Preferences{FixNetwork: &off}).FixNetworkAllowed() || !(Preferences{FixNetwork: &on}).FixNetworkAllowed() {
		t.Fatal("fix network not read")
	}
	if err := (Preferences{FixNetwork: &off}).Validate(); err != nil {
		t.Fatalf("fix network without a fix agent: %v", err)
	}
	r, err := Open(filepath.Join(appdbtest.TempDir(t), "repos.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := r.UpdatePreferences(context.Background(), func(p Preferences) Preferences { p.FixNetwork = &off; return p }); err != nil {
		t.Fatal(err)
	}
	got, err := r.Preferences(context.Background())
	if err != nil || got.FixNetwork == nil || got.FixNetworkAllowed() {
		t.Fatalf("round trip %+v %v", got, err)
	}
}

// Each use case has its own reasoning effort: reviews', fixes' with a fix
// agent, and data extraction's.
func TestPreferencesEfforts(t *testing.T) {
	low, high, medium, wrong, empty := "low", "high", "medium", "extreme", ""
	codex := config.BackendCodex
	for _, p := range []Preferences{{Effort: &wrong}, {FixBackend: &codex, FixEffort: &wrong}, {Decisions: DecisionPreferences{Effort: &wrong}}, {FixEffort: &high}} {
		if p.Validate() == nil {
			t.Fatalf("%+v accepted", p)
		}
	}
	p := Preferences{Effort: &low, FixBackend: &codex, FixEffort: &high, Decisions: DecisionPreferences{Effort: &medium}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Preferences{FixEffort: &empty}).Validate(); err != nil {
		t.Fatalf("an empty fix effort without a fix agent: %v", err)
	}
	review := p.Resolve(config.Config{Backend: config.BackendClaude})
	if review.Effort != "low" {
		t.Fatalf("review %+v", review)
	}
	if fix := p.ResolveFix(review); fix.Effort != "high" || fix.Backend != codex {
		t.Fatalf("fix %+v", fix)
	}
	if extraction := p.ResolveExtraction(review); extraction.Effort != "medium" {
		t.Fatalf("extraction %+v", extraction)
	}
	// Without a fix agent the fix follows the reviews, effort included; data
	// extraction without an effort of its own uses the harness's own.
	if fix := (Preferences{Effort: &low}).ResolveFix(review); fix.Effort != "low" {
		t.Fatalf("same as reviews %+v", fix)
	}
	if extraction := (Preferences{}).ResolveExtraction(review); extraction.Effort != "" {
		t.Fatalf("extraction default %+v", extraction)
	}
}
