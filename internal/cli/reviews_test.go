package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewsCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BAUM_BACKEND", "")
	t.Setenv("BAUM_MODEL", "")
	if e := os.MkdirAll(filepath.Join(home, "baum"), 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(home, "baum", "config.toml"), []byte("backend = \"claude\"\nmodel = \"file-model\"\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		e := Run(append([]string{"internal", "reviews"}, args...), nil, &out, &errOut)
		return out.String(), e
	}
	show := func() reviewSettings {
		t.Helper()
		raw, e := run("show")
		if e != nil {
			t.Fatal(e)
		}
		var s reviewSettings
		if e = json.Unmarshal([]byte(raw), &s); e != nil {
			t.Fatal(e)
		}
		return s
	}
	// Until the app chooses, the config file decides.
	if got := show(); got != (reviewSettings{Backend: "claude", Model: "file-model", FixNetwork: true, Automatic: true, PullRequests: "both", Updates: "always", DecisionsBackend: "claude", DecisionsEffectiveModel: "claude-haiku-5-5", MaxLines: 10000, SessionScope: true}) {
		t.Fatalf("defaults %+v", got)
	}
	if _, e := run("set", "--backend=codex", "--model=gpt-5.5", "--automatic=false", "--pull-requests=requested"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got != (reviewSettings{Backend: "codex", Model: "gpt-5.5", FixNetwork: true, Automatic: false, PullRequests: "requested", Updates: "always", DecisionsBackend: "codex", DecisionsEffectiveModel: "gpt-6-luna", MaxLines: 10000, SessionScope: true}) {
		t.Fatalf("after set %+v", got)
	}
	// Session scope extraction is on until turned off.
	if _, e := run("set", "--session-scope=false"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.SessionScope {
		t.Fatalf("after turning session scope off %+v", got)
	}
	if _, e := run("set", "--session-scope"); e != nil {
		t.Fatal(e)
	}
	// The decision capture model is the app's choice; empty is the default.
	if _, e := run("set", "--decisions-model=gpt-6-luna"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.DecisionsModel != "gpt-6-luna" || got.Model != "gpt-5.5" {
		t.Fatalf("after setting the decisions model %+v", got)
	}
	// A model of the other provider's family is reported as ignored.
	if _, e := run("set", "--decisions-model=claude-sonnet-5-5"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.DecisionsModel != "claude-sonnet-5-5" || got.DecisionsEffectiveModel != "gpt-6-luna" || !got.DecisionsModelIgnored {
		t.Fatalf("an ignored decisions model %+v", got)
	}
	if _, e := run("set", "--decisions-model="); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.DecisionsModel != "" {
		t.Fatalf("after clearing the decisions model %+v", got)
	}
	// Data extraction can run with its own backend, apart from the reviews'.
	if _, e := run("set", "--decisions-backend=claude"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.DecisionsChosenBackend != "claude" || got.DecisionsBackend != "claude" || got.DecisionsEffectiveModel != "claude-haiku-5-5" || got.Backend != "codex" {
		t.Fatalf("after choosing the extraction backend %+v", got)
	}
	if _, e := run("set", "--decisions-backend=cursor-agent"); e == nil {
		t.Fatal("cursor-agent accepted for data extraction")
	}
	if _, e := run("set", "--decisions-backend="); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.DecisionsChosenBackend != "" || got.DecisionsBackend != "codex" {
		t.Fatalf("after following the reviews again %+v", got)
	}
	// Fix network access is on by default.
	if got := show(); !got.FixNetwork {
		t.Fatalf("fix network default %+v", got)
	}
	if _, e := run("set", "--fix-network=false"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.FixNetwork {
		t.Fatalf("after turning fix network off %+v", got)
	}
	if _, e := run("set", "--effort=high"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.FixNetwork {
		t.Fatalf("an unrelated change reset fix network %+v", got)
	}
	if _, e := run("set", "--fix-network"); e != nil {
		t.Fatal(e)
	}
	if got := show(); !got.FixNetwork {
		t.Fatalf("after turning fix network on %+v", got)
	}
	// The unit reviews' agent follows the reviews' until chosen; a chosen
	// agent with no model runs its own default.
	if _, e := run("set", "--unit-backend=claude", "--unit-effort=high"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitBackend != "claude" || got.UnitModel != "" || got.UnitEffort != "high" || got.Backend != "codex" {
		t.Fatalf("after choosing the unit agent %+v", got)
	}
	if _, e := run("set", "--unit-model=claude-opus-5-5"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitBackend != "claude" || got.UnitModel != "claude-opus-5-5" || got.UnitEffort != "high" {
		t.Fatalf("after choosing the unit model %+v", got)
	}
	// Another unit agent drops the last one's model and effort, unless
	// they are given too.
	if _, e := run("set", "--unit-backend=codex"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitBackend != "codex" || got.UnitModel != "" || got.UnitEffort != "" {
		t.Fatalf("after changing the unit agent %+v", got)
	}
	if _, e := run("set", "--unit-backend=claude", "--unit-model=claude-opus-5-5", "--unit-effort=high"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitBackend != "claude" || got.UnitModel != "claude-opus-5-5" || got.UnitEffort != "high" {
		t.Fatalf("after changing the unit agent with its model %+v", got)
	}
	// The same agent again keeps them.
	if _, e := run("set", "--unit-backend=claude"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitModel != "claude-opus-5-5" || got.UnitEffort != "high" {
		t.Fatalf("after naming the same unit agent %+v", got)
	}
	if _, e := run("set", "--unit-effort=extreme"); e == nil {
		t.Fatal("an unknown unit effort was accepted")
	}
	if _, e := run("set", "--unit-backend=nope"); e == nil {
		t.Fatal("an unknown unit agent was accepted")
	}
	// Following the reviews again drops the model and effort with it.
	if _, e := run("set", "--unit-backend="); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.UnitBackend != "" || got.UnitModel != "" || got.UnitEffort != "" {
		t.Fatalf("after following the reviews again %+v", got)
	}
	// Each use case's reasoning effort; empty is the agent's own.
	if _, e := run("set", "--effort=high", "--decisions-effort=low"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Effort != "high" || got.DecisionsEffort != "low" || got.FixEffort != "" {
		t.Fatalf("after choosing efforts %+v", got)
	}
	for _, effort := range []string{"xhigh", "max"} {
		if _, e := run("set", "--effort="+effort); e != nil {
			t.Fatal(e)
		}
		if got := show(); got.Effort != effort {
			t.Fatalf("after choosing %s effort %+v", effort, got)
		}
	}
	// Ultra is offered for Codex's delegating models only, as in the app.
	if _, e := run("set", "--effort=ultra"); e == nil || !strings.Contains(e.Error(), "low, medium, high, xhigh, max") {
		t.Fatalf("ultra accepted for gpt-5.5: %v", e)
	}
	if _, e := run("set", "--model=gpt-6.1-sol", "--effort=ultra"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Effort != "ultra" {
		t.Fatalf("after choosing ultra effort %+v", got)
	}
	if _, e := run("set", "--model=gpt-5.5"); e != nil {
		t.Fatal(e)
	}
	if _, e := run("set", "--effort=extreme"); e == nil {
		t.Fatal("an unknown effort was accepted")
	}
	if _, e := run("set", "--effort=", "--decisions-effort="); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Effort != "" || got.DecisionsEffort != "" {
		t.Fatalf("after clearing efforts %+v", got)
	}
	if _, e := run("set", "--updates=on_change"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Updates != "on_change" {
		t.Fatalf("after choosing on change %+v", got)
	}
	if _, e := run("set", "--updates=sometimes"); e == nil {
		t.Fatal("an unknown updates choice was accepted")
	}
	if _, e := run("set", "--updates=always"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Updates != "always" {
		t.Fatalf("after choosing always %+v", got)
	}
	for _, c := range []struct {
		flag string
		want int
	}{{"--max-lines=2500", 2500}, {"--max-lines=0", 0}, {"--max-lines=10000", 10000}} {
		if _, e := run("set", c.flag); e != nil {
			t.Fatal(e)
		}
		if got := show(); got.MaxLines != c.want {
			t.Fatalf("after %s %+v", c.flag, got)
		}
	}
	if _, e := run("set", "--max-lines=-1"); e == nil {
		t.Fatal("a negative size limit was accepted")
	}
	if _, e := run("set", "--pull-requests=all"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.PullRequests != "all" {
		t.Fatalf("after choosing all %+v", got)
	}
	// An empty model is the backend's default, not the file's model.
	if _, e := run("set", "--model=", "--pull-requests=both"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.Model != "" || got.PullRequests != "both" || got.Backend != "codex" {
		t.Fatalf("after clearing the model %+v", got)
	}
	// The desktop app offers Claude Code and Codex only.
	for _, backend := range []string{"cursor-agent", "anthropic"} {
		if _, e := run("set", "--backend="+backend); e == nil {
			t.Fatalf("%s accepted", backend)
		}
	}
	if _, e := run("set", "--backend=codex"); e != nil {
		t.Fatal(e)
	}
	for _, args := range [][]string{{"set", "--backend=invalid"}, {"set", "--pull-requests=everyone"}} {
		if _, e := run(args...); e == nil {
			t.Errorf("%v accepted", args)
		}
	}
	// Fixes follow the reviews until a fix agent is chosen.
	if _, e := run("set", "--fix-backend=claude", "--fix-model=sonnet"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.FixBackend != "claude" || got.FixModel != "sonnet" {
		t.Fatalf("after choosing a fix agent %+v", got)
	}
	if _, e := run("set", "--fix-backend=codex", "--fix-effort=high"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.FixBackend != "codex" || got.FixModel != "" || got.FixEffort != "high" {
		t.Fatalf("after changing the fix agent %+v", got)
	}
	if _, e := run("set", "--fix-backend=cursor-agent"); e == nil {
		t.Error("cursor-agent accepted for fixes")
	}
	if _, e := run("set", "--fix-backend="); e != nil {
		t.Fatal(e)
	}
	if got := show(); got.FixBackend != "" || got.FixModel != "" {
		t.Fatalf("after following reviews again %+v", got)
	}
	if _, e := run("set", "--fix-model=sonnet"); e == nil {
		t.Error("a fix model accepted without a fix agent")
	}
	if got := show(); got.Backend != "codex" || got.PullRequests != "both" {
		t.Fatalf("a rejected change was saved %+v", got)
	}
}
