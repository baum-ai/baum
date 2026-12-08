package replay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/generate/generatetest"
	"github.com/baum-ai/baum/internal/replay"
)

func fakeBackends(b *generatetest.Backend) generate.Backends {
	return generate.Backends{Claude: func(string) generate.CheckedBackend { return b }}
}

func ctx() context.Context { return context.Background() }

// pricedReplies answers every v2 call as the stub does, under a model the price
// list knows and with usage it can price.
func pricedReplies() func(context.Context, agent.Request, int) (agent.Result, error) {
	return func(_ context.Context, r agent.Request, _ int) (agent.Result, error) {
		doc, err := generatetest.V2Reply(r)
		speed, hour, size := "standard", int64(0), int64(1000)
		return agent.Result{
			Document: doc, Model: "claude-opus-5-5", Calls: 1, Tokens: 100,
			Usage: agent.Usage{Input: 100000, Output: 20000, Speed: &speed, CacheCreate1h: &hour, MinPrompt: &size, MaxPrompt: &size},
		}, err
	}
}

func v2Settings(b *generatetest.Backend) replay.Settings {
	return replay.Settings{Generator: &replay.V2Generator{}, Backends: fakeBackends(b)}
}

func TestLoadCaseKeepsTheBundleBytesAndItsDigest(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "acme-demo-7-aaaa", nil)
	ds, err := replay.OpenDataset(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ds.LoadCase(ctx(), "acme-demo-7-aaaa")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.BundleJSON, src.result.JSON) {
		t.Error("the bundle bytes changed")
	}
	// The digest the pipeline's own assembly stamped.
	if c.Digest != src.result.Bundle.Digest || c.Bundle.Digest != c.Digest {
		t.Errorf("digest %s, want %s", c.Digest, src.result.Bundle.Digest)
	}
	if c.Entry == nil || c.Repository.String() == "" {
		t.Errorf("entry=%v repository=%v", c.Entry, c.Repository)
	}
}

// A case runs through the production pipeline with the fake backend: the agent
// sees the saved bundle byte for byte and the saved trees, and the files of the
// run are written without touching the dataset.
func TestRunGeneratesFromTheSavedCase(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "acme-demo-7-aaaa", nil)
	ds, _ := replay.OpenDataset(d.dir)
	c, err := ds.LoadCase(ctx(), "acme-demo-7-aaaa")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	var bundleSeen []byte
	var imagesSeen int
	backend := &generatetest.Backend{Version: "9.9.9"}
	backend.RunFunc = func(_ context.Context, r agent.Request, n int) (agent.Result, error) {
		if n == 0 {
			bundleSeen, _ = os.ReadFile(filepath.Join(r.Directory, "bundle.json"))
			for _, root := range []string{"head", "merge-base"} {
				_ = filepath.WalkDir(filepath.Join(r.Directory, root), func(path string, e os.DirEntry, err error) error {
					if err == nil && e.Type().IsRegular() {
						rel, _ := filepath.Rel(r.Directory, path)
						content, _ := os.ReadFile(path)
						seen[filepath.ToSlash(rel)] = string(content)
					}
					return nil
				})
			}
			entries, _ := os.ReadDir(filepath.Join(r.Directory, "attachments"))
			imagesSeen = len(entries)
		}
		doc, err := generatetest.V2Reply(r)
		return agent.Result{Document: doc, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}
	before := snapshot(t, d.dir)
	out := t.TempDir()
	settings := replay.Settings{Generator: &replay.V2Generator{}, Backends: fakeBackends(backend), OutputDir: out}
	runner, err := replay.NewRunner(ctx(), settings)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := runner.Run(ctx(), c)
	if err != nil || !outcome.OK() {
		t.Fatalf("%v %+v", err, outcome)
	}
	if !bytes.Equal(bundleSeen, src.result.JSON) {
		t.Error("the agent did not read the saved bundle bytes")
	}
	if !maps(seen, src.trees) {
		t.Errorf("the agent saw %d files, the case has %d, or their content differs", len(seen), len(src.trees))
	}
	if imagesSeen != len(src.images) {
		t.Errorf("images %d", imagesSeen)
	}
	if outcome.BundleDigest != c.Digest || outcome.Backend != "claude" || outcome.Calls == 0 || !outcome.DocumentValid || len(outcome.CallLog) == 0 {
		t.Errorf("outcome %+v", outcome)
	}
	for _, file := range []string{"document.json", "outcome.json", "progress.log", "diagnostics.json", "transcript.jsonl"} {
		if _, err := os.Stat(filepath.Join(out, file)); err != nil && file != "transcript.jsonl" {
			t.Errorf("missing %s", file)
		}
	}
	var document struct {
		Review struct{ Repository string }
	}
	raw, _ := os.ReadFile(filepath.Join(out, "document.json"))
	if err := json.Unmarshal(raw, &document); err != nil || document.Review.Repository != "acme/demo" || !bytes.Equal(raw, outcome.Document) {
		t.Errorf("document: %v %q", err, document.Review.Repository)
	}
	unchanged(t, d.dir, before)
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestLoadCaseNamesWhatIsBroken(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "good", nil)
	ds, _ := replay.OpenDataset(d.dir)
	caseDir := func(id string) string { return filepath.Join(d.dir, "cases", id) }
	cases := []struct {
		name   string
		id     string
		break_ func(t *testing.T, id string)
		want   string
	}{
		{"unknown", "nothing", nil, "no such case"},
		{"bad id", "../good", nil, "not a case id"},
		{"no bundle", "a", func(t *testing.T, id string) { _ = os.Remove(filepath.Join(caseDir(id), "bundle.json")) }, "reading bundle.json"},
		{"not a bundle", "b", func(t *testing.T, id string) {
			_ = os.WriteFile(filepath.Join(caseDir(id), "bundle.json"), []byte("[1]"), 0o644)
		}, "does not decode"},
		{"digest", "c", func(t *testing.T, id string) {
			_ = os.WriteFile(filepath.Join(caseDir(id), "bundle.json"), append(bytes.Clone(src.result.JSON), '\n'), 0o644)
		}, "digest case.json records"},
		{"image", "d", func(t *testing.T, id string) { _ = os.RemoveAll(filepath.Join(caseDir(id), "attachments")) }, "no such file"},
		{"refs", "e", func(t *testing.T, id string) {
			git(t, filepath.Join(d.dir, "checkouts.git"), "update-ref", "-d", "refs/cases/"+id+"/head")
		}, "checkout refs do not resolve"},
		{"trees", "f", func(t *testing.T, id string) {
			git(t, filepath.Join(d.dir, "checkouts.git"), "update-ref", "refs/cases/"+id+"/head", gitRef(t, d.dir, "refs/cases/"+id+"/merge-base"))
		}, "trees differ"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.break_ != nil {
				d.addCase(t, tc.id, nil)
				tc.break_(t, tc.id)
			}
			_, err := ds.LoadCase(ctx(), tc.id)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "case "+tc.id) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

func gitRef(t *testing.T, dir, ref string) string {
	return git(t, filepath.Join(dir, "checkouts.git"), "rev-parse", ref)
}

func TestSelection(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", map[string]any{"split": "calibration", "size": "s", "representative": true, "session_vendors": []string{"claude_code"}})
	d.addCase(t, "c2", map[string]any{"split": "held_out", "size": "m", "session_vendors": []string{"codex"}})
	d.addCase(t, "c3", map[string]any{"split": "calibration", "size": "m", "primary": false})
	d.addCase(t, "c4", map[string]any{"split": "calibration", "size": "l", "representative": true, "session_vendors": []string{"claude_code", "codex"}})
	ds, err := replay.OpenDataset(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	seed := uint64(3)
	for _, tc := range []struct {
		name string
		sel  replay.Selection
		want []string
	}{
		{"all, sorted", replay.Selection{}, []string{"c1", "c2", "c3", "c4"}},
		{"split", replay.Selection{Split: "calibration"}, []string{"c1", "c3", "c4"}},
		{"held out", replay.Selection{Split: "held_out"}, []string{"c2"}},
		{"representative", replay.Selection{Representative: true}, []string{"c1", "c4"}},
		{"primary", replay.Selection{Primary: true}, []string{"c1", "c2", "c4"}},
		{"sizes", replay.Selection{Sizes: []string{"m", "l"}}, []string{"c2", "c3", "c4"}},
		{"claude sessions", replay.Selection{Sessions: "claude_code"}, []string{"c1", "c4"}},
		{"codex sessions", replay.Selection{Sessions: "codex"}, []string{"c2", "c4"}},
		{"no sessions", replay.Selection{Sessions: "none"}, []string{"c3"}},
		{"limit", replay.Selection{Limit: 2}, []string{"c1", "c2"}},
		{"cases", replay.Selection{IDs: []string{"c4", "c2", "c4"}}, []string{"c2", "c4"}},
		{"combined", replay.Selection{Split: "calibration", Sizes: []string{"m", "l"}, Sessions: "claude_code"}, []string{"c4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ds.Select(tc.sel)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}
	t.Run("shuffle is deterministic", func(t *testing.T) {
		a, _ := ds.Select(replay.Selection{ShuffleSeed: &seed})
		b, _ := ds.Select(replay.Selection{ShuffleSeed: &seed})
		other := uint64(4)
		c, _ := ds.Select(replay.Selection{ShuffleSeed: &other, Limit: 2})
		if !slices.Equal(a, b) || len(a) != 4 || len(c) != 2 {
			t.Errorf("%v %v %v", a, b, c)
		}
	})
	for name, sel := range map[string]replay.Selection{
		"split":         {Split: "dev"},
		"sessions":      {Sessions: "cursor"},
		"cases+filters": {IDs: []string{"c1"}, Split: "calibration"},
	} {
		if _, err := ds.Select(sel); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func execute(t *testing.T, p replay.Plan) (replay.Summary, string, error) {
	t.Helper()
	var out bytes.Buffer
	p.Out = &out
	if p.OutDir == "" {
		p.OutDir = t.TempDir()
	}
	if p.Name == "" {
		p.Name = "run"
	}
	summary, err := replay.Execute(ctx(), p)
	return summary, out.String(), err
}

func TestExecuteWritesTheRun(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	d.addCase(t, "c2", nil)
	ds, _ := replay.OpenDataset(d.dir)
	backend := &generatetest.Backend{Version: "9.9.9"}
	override := "Replace the map guidance.\n"
	settings := replay.Settings{Backends: fakeBackends(backend), Generator: &replay.V2Generator{PromptOverrides: prompt.Overrides{prompt.IDReviewMap: override}}}
	outDir := t.TempDir()
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: settings, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Totals.OK != 2 || summary.Totals.Calls == 0 || len(summary.FailuresByReason) != 0 {
		t.Errorf("%+v", summary.Totals)
	}
	for _, want := range []string{"c1", "c2", "TOTAL", "2 ok"} {
		if !strings.Contains(printed, want) {
			t.Errorf("output lacks %q:\n%s", want, printed)
		}
	}
	var manifest replay.Manifest
	raw, err := os.ReadFile(filepath.Join(outDir, "run", "manifest.json"))
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		t.Fatal(err)
	}
	gs := manifest.GeneratorSettings
	if manifest.Backend != "claude" || manifest.BackendVersion != "9.9.9" || manifest.Generator != "v2" || gs["reuse"] != false ||
		!strings.HasSuffix(gs["prompt_version"].(string), prompt.CustomSuffix) || gs["prompt_digest"] == "" || len(gs["prompt_overrides"].([]any)) != 1 || manifest.DatasetIndexSHA256 == "" ||
		!slices.Equal(manifest.CaseIDs, []string{"c1", "c2"}) || manifest.ToolCommit == "" {
		t.Errorf("manifest %+v", manifest)
	}
	for _, id := range []string{"c1", "c2"} {
		out, err := replay.ReadOutcome(filepath.Join(outDir, "run", "cases", id))
		if err != nil || !out.OK() || out.PromptVersion != gs["prompt_version"] {
			t.Errorf("%s: %v %+v", id, err, out)
		}
		if _, err := os.Stat(filepath.Join(outDir, "run", "cases", id, "document.json")); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(outDir, "run", "summary.json")); err != nil {
		t.Error(err)
	}
	// The override's text is what the model was sent.
	if !slices.ContainsFunc(backend.Requests, func(r agent.Request) bool { return strings.Contains(r.Prompt, strings.TrimSpace(override)) }) {
		t.Error("no request carried the override")
	}
}

func TestExecuteReportsABrokenCaseAndGoesOn(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	d.addCase(t, "c2", nil)
	_ = os.Remove(filepath.Join(d.dir, "cases", "c1", "bundle.json"))
	ds, _ := replay.OpenDataset(d.dir)
	backend := &generatetest.Backend{}
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, Settings: v2Settings(backend)})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Totals.OK != 1 || summary.Totals.Failed != 1 || summary.FailuresByReason["case"] != 1 || !strings.Contains(printed, "failures by reason: case: 1") {
		t.Errorf("%+v\n%s", summary, printed)
	}
}

func TestResumeSkipsCasesThatSucceeded(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	d.addCase(t, "c2", nil)
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	// The first run's second case fails: the backend breaks after one v2 case (4 calls).
	failing := true
	backend := &generatetest.Backend{RunFunc: func(_ context.Context, r agent.Request, n int) (agent.Result, error) {
		if failing && n >= 4 {
			return agent.Result{Calls: 1}, os.ErrDeadlineExceeded
		}
		doc, err := generatetest.V2Reply(r)
		return agent.Result{Document: doc, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}}
	first, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: v2Settings(backend)})
	if err != nil || first.Totals.OK != 1 || first.Totals.Failed != 1 {
		t.Fatalf("%v %+v", err, first.Totals)
	}
	failing = false
	calls := len(backend.Requests)
	second, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Resume: true, Settings: v2Settings(backend)})
	if err != nil {
		t.Fatal(err)
	}
	if second.Totals.Resumed != 1 || second.Totals.OK != 1 || second.Totals.Cases != 2 {
		t.Errorf("%+v", second.Totals)
	}
	if ran := len(backend.Requests) - calls; ran != 4 {
		t.Errorf("the second run made %d model calls, want the 4 of the one case that failed", ran)
	}
	// Without --resume the finished case runs again.
	third, _, _ := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: v2Settings(backend)})
	if third.Totals.Resumed != 0 || third.Totals.OK != 2 {
		t.Errorf("%+v", third.Totals)
	}
}

func TestCostGuardStopsStartingCases(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	for _, id := range []string{"c1", "c2", "c3"} {
		d.addCase(t, id, nil)
	}
	ds, _ := replay.OpenDataset(d.dir)
	backend := &generatetest.Backend{RunFunc: pricedReplies()}
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, Settings: v2Settings(backend), MaxCostUSD: 0.01})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Totals.OK != 1 || summary.Totals.Skipped != 2 || !strings.Contains(summary.Stopped, "cost guard") || summary.Totals.CostUSD <= 0.01 {
		t.Errorf("%+v stopped=%q\n%s", summary.Totals, summary.Stopped, printed)
	}
	if !strings.Contains(printed, "stopped: cost guard") {
		t.Errorf("the table does not say why it stopped:\n%s", printed)
	}
}

func TestMaxCasesRefusesALargeSelection(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	for _, id := range []string{"c1", "c2", "c3"} {
		d.addCase(t, id, nil)
	}
	ds, _ := replay.OpenDataset(d.dir)
	var made atomic.Int32
	_, _, err := execute(t, replay.Plan{Dataset: ds, MaxCases: 2, Settings: replay.Settings{},
		NewRunner: func(context.Context, replay.Settings) (*replay.Runner, error) { made.Add(1); return nil, os.ErrInvalid }})
	if err == nil || !strings.Contains(err.Error(), "--max-cases 2") || made.Load() != 0 {
		t.Errorf("error %v, runners %d", err, made.Load())
	}
}

func TestDryRunCallsNoModel(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	d.addCase(t, "c2", nil)
	_ = os.Remove(filepath.Join(d.dir, "cases", "c2", "case.json"))
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	made := false
	_, printed, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, DryRun: true, Settings: replay.Settings{},
		NewRunner: func(context.Context, replay.Settings) (*replay.Runner, error) { made = true; return nil, os.ErrInvalid }})
	if err != nil || made {
		t.Fatalf("%v, runner built: %v", err, made)
	}
	if !strings.Contains(printed, "2 case(s) would run") || !strings.Contains(printed, "c1\n") || !strings.Contains(printed, "would fail to load") {
		t.Errorf("output:\n%s", printed)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Errorf("a dry run wrote %d entries", len(entries))
	}
}

func TestSettingsAreChecked(t *testing.T) {
	backend := &generatetest.Backend{}
	v2 := func(g *replay.V2Generator) replay.Settings {
		return replay.Settings{Backends: fakeBackends(backend), Generator: g}
	}
	for name, tc := range map[string]struct {
		settings replay.Settings
		want     string
	}{
		"unknown prompt": {v2(&replay.V2Generator{PromptOverrides: prompt.Overrides{"nope": "x\n"}}), "not a baum.review/2 prompt"},
		"fix prompt":     {v2(&replay.V2Generator{PromptOverrides: prompt.Overrides{prompt.IDFix: "x\n"}}), "not a baum.review/2 prompt"},
		"empty prompt":   {v2(&replay.V2Generator{PromptOverrides: prompt.Overrides{prompt.IDReviewMap: " "}}), "must not be empty"},
		"effort":         {replay.Settings{Backends: fakeBackends(backend), Effort: "huge"}, "effort"},
		"cursor":         {replay.Settings{Backends: fakeBackends(backend), Backend: config.BackendCursorAgent}, "does not run jobs"},
		"cap":            {replay.Settings{Backends: fakeBackends(backend), Caps: map[string]int{"nope": 1}}, "unknown cap"},
		"agent env":      {replay.Settings{Backends: fakeBackends(backend), AgentEnv: map[string]string{"bad name": "1"}}, "agent environment"},
		"broken backend": {replay.Settings{Backends: fakeBackends(&generatetest.Backend{CheckErr: os.ErrNotExist})}, "file does not exist"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := replay.NewRunner(ctx(), tc.settings); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAFailedGenerationIsAnOutcome(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	ds, _ := replay.OpenDataset(d.dir)
	c, err := ds.LoadCase(ctx(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	backend := &generatetest.Backend{RunFunc: func(_ context.Context, r agent.Request, _ int) (agent.Result, error) {
		if r.Stage == "map" {
			return agent.Result{Calls: 1}, os.ErrPermission
		}
		doc, err := generatetest.V2Reply(r)
		return agent.Result{Document: doc, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}}
	runner, err := replay.NewRunner(ctx(), v2Settings(backend))
	if err != nil {
		t.Fatal(err)
	}
	out, err := runner.Run(ctx(), c)
	if err != nil || out.OK() || out.Reason != string(generate.CategoryBackend) || out.Error == "" || out.Document != nil {
		t.Errorf("%v %+v", err, out)
	}
}

func TestFailedSectionsAreReported(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	ds, _ := replay.OpenDataset(d.dir)
	backend := &generatetest.Backend{RunFunc: func(_ context.Context, r agent.Request, _ int) (agent.Result, error) {
		if r.Stage == "section-sec-rest" {
			return agent.Result{Calls: 1}, os.ErrPermission
		}
		doc, err := generatetest.V2ReplyWith(r, true)
		return agent.Result{Document: doc, Model: "stub-model", Calls: 1, Tokens: 100}, err
	}}
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, Settings: v2Settings(backend)})
	if err != nil || summary.Totals.OK != 1 || !slices.Equal(summary.Rows[0].Notes, []string{"sec_rest"}) || !strings.Contains(printed, "sec_rest") {
		t.Errorf("%v %+v\n%s", err, summary.Rows, printed)
	}
}

// By default every section is generated whatever the previous version holds;
// with Reuse the v2 pipeline reuses unchanged sections from the previous
// document carried by Next.
func TestReuseOfPreviousDetailsIsExplicit(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "first", nil)
	d.addCase(t, "second", nil)
	ds, _ := replay.OpenDataset(d.dir)
	firstDoc := mustDocument(t, src)
	for _, tc := range []struct {
		reuse       bool
		calls       int
		description string
	}{
		{false, 4, "default: every section generated"},
		{true, 3, "reuse: unchanged section skipped"},
	} {
		g := &replay.V2Generator{Reuse: tc.reuse}
		c, err := ds.LoadCase(ctx(), "second")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.Next(c, firstDoc); err != nil {
			t.Fatal(err)
		}
		settings := replay.Settings{Backends: fakeBackends(&generatetest.Backend{}), Generator: g}
		runner, err := replay.NewRunner(ctx(), settings)
		if err != nil {
			t.Fatal(err)
		}
		out, err := runner.Run(ctx(), c)
		if err != nil || !out.OK() || len(out.CallLog) != tc.calls {
			t.Errorf("%s: %v ok=%v calls=%d (%s)", tc.description, err, out.OK(), len(out.CallLog), out.Error)
		}
	}
}

// echo is a second generator with its own document format, run through the
// driver without a model.
type echo struct{ valid bool }

func (echo) Name() string { return "echo" }
func (echo) Describe(context.Context, string) (map[string]any, error) {
	return map[string]any{"format": "echo/1"}, nil
}
func (e echo) Generate(_ context.Context, o generate.Options, c replay.Case) (replay.Generated, error) {
	doc := []byte(`{"kind":"echo","repository":"` + c.Bundle.Repository + `"}`)
	return replay.Generated{Document: doc, Outcome: agent.Outcome{Calls: 1, Tokens: 5}, PromptVersion: "echo-v1", Notes: []string{"tile-failed"}, Details: map[string]any{"tiles": 2}}, nil
}
func (e echo) Validate(document []byte, c replay.Case) []string {
	if !e.valid {
		return []string{"echo is not valid"}
	}
	return nil
}

func TestAnotherGeneratorRunsThroughTheDriver(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	backend := &generatetest.Backend{}
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: replay.Settings{Backends: fakeBackends(backend), Generator: echo{valid: true}}})
	if err != nil || summary.Totals.OK != 1 || !strings.Contains(printed, "tile-failed") || len(backend.Requests) != 0 {
		t.Fatalf("%v %+v\n%s", err, summary.Totals, printed)
	}
	out, err := replay.ReadOutcome(filepath.Join(outDir, "run", "cases", "c1"))
	raw, _ := os.ReadFile(filepath.Join(outDir, "run", "cases", "c1", "document.json"))
	if err != nil || out.Generator != "echo" || out.PromptVersion != "echo-v1" || out.Details["tiles"] != float64(2) || !strings.Contains(string(raw), `"kind":"echo"`) {
		t.Errorf("%v %+v %s", err, out, raw)
	}
	// The generator's validation decides the status.
	summary, _, _ = execute(t, replay.Plan{Dataset: ds, Name: "invalid", Settings: replay.Settings{Backends: fakeBackends(backend), Generator: echo{}}})
	if summary.Totals.Failed != 1 || summary.FailuresByReason["validation"] != 1 {
		t.Errorf("%+v", summary)
	}
}

func TestInterruptionLeavesNothingBehind(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	d.addCase(t, "c2", nil)
	ds, _ := replay.OpenDataset(d.dir)
	cancelCtx, cancel := context.WithCancel(ctx())
	defer cancel()
	backend := &generatetest.Backend{RunFunc: func(c context.Context, r agent.Request, n int) (agent.Result, error) {
		cancel()
		<-c.Done()
		return agent.Result{}, c.Err()
	}}
	outDir := t.TempDir()
	var out bytes.Buffer
	summary, err := replay.Execute(cancelCtx, replay.Plan{Dataset: ds, OutDir: outDir, Name: "run", Settings: v2Settings(backend), Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Rows[0].Status != "interrupted" || summary.Totals.Skipped != 1 || summary.Stopped != "interrupted" {
		t.Errorf("%+v", summary)
	}
	entries, _ := os.ReadDir(filepath.Join(outDir, "run", "cases"))
	if len(entries) != 0 {
		t.Errorf("the interrupted case left %d entries", len(entries))
	}
}

func TestCostGuardWithoutACostStops(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	for _, id := range []string{"c1", "c2", "c3"} {
		d.addCase(t, id, nil)
	}
	ds, _ := replay.OpenDataset(d.dir)
	// The stub's model is not in the price list.
	summary, printed, err := execute(t, replay.Plan{Dataset: ds, Settings: v2Settings(&generatetest.Backend{}), MaxCostUSD: 5})
	if err != nil || summary.Totals.OK != 1 || summary.Totals.Skipped != 2 || !strings.Contains(summary.Stopped, "has no cost") {
		t.Errorf("%v %+v stopped=%q\n%s", err, summary.Totals, summary.Stopped, printed)
	}
}

func TestResumeKeepsItsSettingsAndItsSpend(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	for _, id := range []string{"c1", "c2"} {
		d.addCase(t, id, nil)
	}
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	priced := func() replay.Settings {
		return replay.Settings{Backends: fakeBackends(&generatetest.Backend{RunFunc: pricedReplies()}), Generator: &replay.V2Generator{}}
	}
	if _, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: priced(), Selection: replay.Selection{IDs: []string{"c1"}}}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*replay.Settings){
		"model":       func(s *replay.Settings) { s.Model = "sonnet" },
		"effort":      func(s *replay.Settings) { s.Effort = "low" },
		"reuse":       func(s *replay.Settings) { s.Generator = &replay.V2Generator{Reuse: true} },
		"concurrency": func(s *replay.Settings) { s.Generator = &replay.V2Generator{Concurrency: 2} },
		"prompt": func(s *replay.Settings) {
			s.Generator = &replay.V2Generator{PromptOverrides: prompt.Overrides{prompt.IDReviewMap: "Other.\n"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := priced()
			change(&s)
			_, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Resume: true, Settings: s})
			if err == nil || !strings.Contains(err.Error(), "other settings") {
				t.Errorf("error %v", err)
			}
		})
	}
	// The same settings resume; the spend of the resumed case counts toward the guard.
	summary, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Resume: true, Settings: priced(), MaxCostUSD: 0.01})
	if err != nil || summary.Totals.Resumed != 1 || summary.Totals.Skipped != 1 || !strings.Contains(summary.Stopped, "cost guard") {
		t.Errorf("%v %+v %q", err, summary.Totals, summary.Stopped)
	}
	// A changed setting continues when asked to.
	s := priced()
	s.Effort = "low"
	summary, _, err = execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Resume: true, ResumeAnyway: true, Settings: s})
	if err != nil || summary.Totals.OK != 1 {
		t.Errorf("%v %+v", err, summary.Totals)
	}
}
