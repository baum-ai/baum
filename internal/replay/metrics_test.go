package replay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/internal/generate/generatetest"
	"github.com/baum-ai/baum/internal/replay"
)

// pricedAs is pricedReplies with the output tokens given.
func pricedAs(output int64) func(context.Context, agent.Request, int) (agent.Result, error) {
	inner := pricedReplies()
	return func(c context.Context, r agent.Request, n int) (agent.Result, error) {
		result, err := inner(c, r, n)
		result.Usage.Output = output
		return result, err
	}
}

func TestMetricsOfARun(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", map[string]any{"size": "s", "session_vendors": []string{"claude_code"}})
	d.addCase(t, "c2", map[string]any{"size": "m", "session_vendors": []string{"codex"}})
	d.addCase(t, "c3", map[string]any{"size": "m"})
	_ = os.Remove(filepath.Join(d.dir, "cases", "c3", "case.json"))
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	priced := replay.Settings{Backends: fakeBackends(&generatetest.Backend{RunFunc: pricedAs(20000)}), Generator: &replay.V2Generator{}}
	summary, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: priced})
	if err != nil || summary.Totals.OK != 2 || summary.Totals.Failed != 1 {
		t.Fatalf("%v %+v", err, summary.Totals)
	}
	runDir := filepath.Join(outDir, "run")
	m, err := replay.ReadMetrics(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Generator != "v2" || len(m.Cases) != 3 || m.All.Statuses["ok"] != 2 || m.All.Statuses["failed"] != 1 || m.All.Reasons["case"] != 1 {
		t.Errorf("%+v", m.All)
	}
	// The statistics are over the cases that succeeded; the failed one is apart.
	cost := m.All.Stats[replay.MetricCost]
	if cost.N != 2 || cost.Sum != summary.Totals.CostUSD || cost.Median <= 0 || cost.P90 < cost.Median {
		t.Errorf("cost %+v, summary %v", cost, summary.Totals.CostUSD)
	}
	if m.All.Failed[replay.MetricWall].N != 1 {
		t.Errorf("failed %+v", m.All.Failed)
	}
	for _, key := range []string{replay.MetricV2Sections, replay.MetricV2Logical, replay.MetricV2Tiles, replay.MetricV2Blocks, replay.MetricV2Points} {
		if m.All.Stats[key].N != 2 {
			t.Errorf("%s has N %d, want 2", key, m.All.Stats[key].N)
		}
	}
	if m.All.Stats[replay.MetricV2Sections].Min < 1 {
		t.Errorf("sections %+v", m.All.Stats[replay.MetricV2Sections])
	}
	if m.BySize["m"].Cases != 2 || m.BySize["m"].Statuses["ok"] != 1 || m.BySize["s"].Cases != 1 || m.ByAgent["claude_code"].Cases != 1 || m.ByAgent["codex"].Cases != 1 || m.ByAgent["none"].Cases != 1 {
		t.Errorf("by size %v by agent %v", m.BySize, m.ByAgent)
	}
	if m.FirstPairs != nil || len(m.Chains) != 0 {
		t.Error("a run without chains has chain metrics")
	}
	var printed bytes.Buffer
	m.Print(&printed)
	for _, want := range []string{"run run, generator v2", "status: failed 1, ok 2", "cases that succeeded (2 of 3)", "cases that ran and did not succeed", "cost_usd", "2*", "N below 5", "by size", "by agent", "definitions", "v2_sections:"} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, printed.String())
		}
	}
	if err := replay.WriteMetrics(runDir, m); err != nil {
		t.Fatal(err)
	}
	var back replay.RunMetrics
	raw, _ := os.ReadFile(filepath.Join(runDir, "metrics.json"))
	if err := json.Unmarshal(raw, &back); err != nil || back.All.Cases != 3 {
		t.Errorf("metrics.json: %v", err)
	}
}

func TestMetricsOfAChainRun(t *testing.T) {
	d, _, _ := chainDataset(t)
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	seen := &bundleSeen{fail: "r-c"}
	if _, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Chain: true, Settings: v2Settings(seen.backend())}); err != nil {
		t.Fatal(err)
	}
	m, err := replay.ReadMetrics(filepath.Join(outDir, "run"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Chains) != 2 || m.FirstPairs == nil || m.LaterPairs == nil || !m.Info.Chain {
		t.Fatalf("%+v", m.Chains)
	}
	// Pull request 7: r-a to r-b is the first pair, measured; r-b to r-c is a
	// later pair, not measured because r-c failed.
	for _, c := range m.Chains {
		if !strings.HasSuffix(c.PullRequest, "#7") {
			continue
		}
		if len(c.Pairs) != 2 || c.Pairs[0].Skipped != "" || !c.Pairs[0].First || c.Pairs[1].Skipped == "" || c.Pairs[1].First || c.Stopped == "" {
			t.Errorf("%+v", c)
		}
	}
	// Two first pairs (7 and 8), no later pair measured.
	if m.FirstPairs.Cases != 2 || m.LaterPairs.Cases != 0 {
		t.Errorf("first %d later %d", m.FirstPairs.Cases, m.LaterPairs.Cases)
	}
	// The stub keeps every section ID, hunks and body identical: reuse and
	// body similarity are 1.
	stats := m.FirstPairs.Stats
	if stats[replay.MetricV2SectionsPrevious].N != 2 || stats[replay.MetricV2SectionsPrevious].Sum == 0 ||
		stats[replay.MetricV2SectionsReused].Sum != stats[replay.MetricV2SectionsPrevious].Sum ||
		m.FirstPairs.Derived["v2_section_reuse_pooled"] != 1 || m.FirstPairs.Derived["v2_body_similarity_pooled"] != 1 {
		t.Errorf("%+v %v", stats, m.FirstPairs.Derived)
	}
	var printed bytes.Buffer
	m.Print(&printed)
	for _, want := range []string{"first pair of each chain (2)", "v2_section_reuse_pooled", "v2_section_reuse_pooled 1.0000"} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, printed.String())
		}
	}
	// Per pull request figures.
	for _, c := range m.Chains {
		if strings.HasSuffix(c.PullRequest, "#8") && (c.Totals[replay.MetricV2SectionsPrevious] == 0 || c.Derived["v2_section_reuse_pooled"] != 1) {
			t.Errorf("%+v", c)
		}
	}
}

func TestMetricsOfAGeneratorWithoutMeter(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	if _, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: replay.Settings{Backends: fakeBackends(&generatetest.Backend{}), Generator: echo{valid: true}}}); err != nil {
		t.Fatal(err)
	}
	m, err := replay.ReadMetrics(filepath.Join(outDir, "run"))
	if err != nil || m.All.Stats[replay.MetricDocument].N != 1 || m.All.Stats[replay.MetricFailed].Sum != 1 || m.All.Stats[replay.MetricV2Sections].N != 0 {
		t.Fatalf("%v %+v", err, m.All)
	}
	var printed bytes.Buffer
	m.Print(&printed)
	if !strings.Contains(printed.String(), "has no metrics of its own") {
		t.Error(printed.String())
	}
}

// meterEcho is a generator that contributes its own metrics.
type meterEcho struct{ echo }

func (meterEcho) Name() string { return "meterecho" }
func (meterEcho) DocumentMetrics(document []byte) (map[string]float64, error) {
	return map[string]float64{"tiles": float64(len(document))}, nil
}
func (meterEcho) PairMetrics(previous, next []byte) (map[string]float64, error) {
	return map[string]float64{"tile_id_retention": 1}, nil
}

// A generator adds its metrics by registering a Meter, and itself by
// registering a constructor; the command changes nothing.
func TestAnotherGeneratorContributesItsMetrics(t *testing.T) {
	replay.RegisterMeter("meterecho", meterEcho{})
	t.Cleanup(func() { replay.UnregisterMeter("meterecho") })
	replay.RegisterGenerator("meterecho", func(c replay.GeneratorConfig) (replay.Generator, error) {
		return meterEcho{echo{valid: c.Options["valid"] == "yes"}}, nil
	})
	t.Cleanup(func() { replay.UnregisterGenerator("meterecho") })
	if !slices.Contains(replay.GeneratorNames(), "meterecho") || !slices.Contains(replay.GeneratorNames(), "v2") {
		t.Errorf("generators %v", replay.GeneratorNames())
	}
	if _, err := replay.NewGenerator("nope", replay.GeneratorConfig{}); err == nil {
		t.Error("an unknown generator is built")
	}
	if _, err := replay.NewGenerator("v2", replay.GeneratorConfig{Options: map[string]string{"x": "y"}}); err == nil {
		t.Error("the v2 generator accepts an unknown option")
	}
	gen, err := replay.NewGenerator("meterecho", replay.GeneratorConfig{Options: map[string]string{"valid": "yes"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, register := range map[string]func(){
		"meter":     func() { replay.RegisterMeter("meterecho", meterEcho{}) },
		"generator": func() { replay.RegisterGenerator("v2", nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("registering a %s twice does not panic", name)
				}
			}()
			register()
		}()
	}
	src := assembleSource(t)
	d := newDataset(t, src)
	d.addCase(t, "c1", nil)
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	if _, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Settings: replay.Settings{Backends: fakeBackends(&generatetest.Backend{}), Generator: gen}}); err != nil {
		t.Fatal(err)
	}
	m, err := replay.ReadMetrics(filepath.Join(outDir, "run"))
	if err != nil || m.All.Stats["tiles"].N != 1 || m.All.Stats["tiles"].Sum == 0 {
		t.Fatalf("%v %+v", err, m.All.Stats)
	}
}

func TestCompareAlignsCasesByID(t *testing.T) {
	src := assembleSource(t)
	d := newDataset(t, src)
	for _, id := range []string{"c1", "c2", "c3"} {
		d.addCase(t, id, nil)
	}
	ds, _ := replay.OpenDataset(d.dir)
	outDir := t.TempDir()
	runWith := func(name string, ids []string, backend func() *generatetest.Backend) replay.RunMetrics {
		t.Helper()
		settings := replay.Settings{Backends: fakeBackends(backend()), Generator: &replay.V2Generator{}}
		if _, _, err := execute(t, replay.Plan{Dataset: ds, OutDir: outDir, Name: name, Settings: settings, Selection: replay.Selection{IDs: ids}}); err != nil {
			t.Fatal(err)
		}
		m, err := replay.ReadMetrics(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	base := runWith("base", []string{"c1", "c2", "c3"}, func() *generatetest.Backend { return &generatetest.Backend{RunFunc: pricedAs(20000)} })
	// The same analysis, at twice the output tokens (cost) and with c3 left out.
	same := runWith("same", []string{"c1", "c2"}, func() *generatetest.Backend { return &generatetest.Backend{RunFunc: pricedAs(40000)} })
	c := replay.Compare(same, base)
	if c.Aligned != 2 || c.Completed != 2 || !slices.Equal(c.OnlyBaseline, []string{"c3"}) || len(c.OnlyRun) != 0 || len(c.StatusChanges) != 0 {
		t.Errorf("%+v", c)
	}
	// The case sets differ, so the selections differ: the comparison says so.
	if !slices.ContainsFunc(c.Warnings, func(w string) bool { return strings.Contains(w, "selection") }) {
		t.Errorf("warnings %v", c.Warnings)
	}
	cost := c.Metrics[replay.MetricCost]
	if cost.N != 2 || cost.Median <= 0 || cost.MedianRatio <= 1 || cost.Changed != 2 || c.Metrics[replay.MetricV2Sections].Changed != 0 || c.Equality == "" {
		t.Errorf("cost %+v sections %+v", cost, c.Metrics[replay.MetricV2Sections])
	}
	// Another analysis: c2 fails (after 4 calls of c1).
	failing := runWith("failing", []string{"c1", "c2"}, func() *generatetest.Backend {
		return &generatetest.Backend{RunFunc: func(cx context.Context, r agent.Request, n int) (agent.Result, error) {
			if n >= 4 {
				return agent.Result{Calls: 1}, os.ErrDeadlineExceeded
			}
			return pricedAs(20000)(cx, r, n)
		}}
	})
	c = replay.Compare(failing, base)
	if len(c.StatusChanges) != 1 || c.StatusChanges[0].CaseID != "c2" || c.StatusChanges[0].Run != "failed" || c.StatusChanges[0].Baseline != "ok" || c.Completed != 1 {
		t.Errorf("%+v", c)
	}
	// A document that differs in what it measures, in a key the baseline lacks,
	// and in a case whose metrics did not decode.
	changed := base
	changed.Cases = slices.Clone(base.Cases)
	for i := range changed.Cases {
		values := map[string]float64{}
		for k, v := range changed.Cases[i].Values {
			values[k] = v
		}
		values[replay.MetricV2Sections]++
		if i == 0 {
			values["custom_extra"] = 1
		}
		changed.Cases[i].Values = values
	}
	c = replay.Compare(changed, base)
	if c.Identical != 0 || c.Metrics[replay.MetricV2Sections].Median != 1 || c.Metrics[replay.MetricV2Sections].Changed != 3 || c.Metrics[replay.MetricCost].Changed != 0 || c.Metrics["custom_extra"].Missing != 1 || c.Metrics["custom_extra"].N != 0 {
		t.Errorf("%+v %+v", c.Metrics[replay.MetricV2Sections], c.Metrics["custom_extra"])
	}
	undecoded := base
	undecoded.Cases = slices.Clone(base.Cases)
	undecoded.Cases[0].Problem = "the document is not a review"
	if c = replay.Compare(undecoded, base); c.Identical != 2 || c.Undecoded != 1 {
		t.Errorf("identical %d undecoded %d", c.Identical, c.Undecoded)
	}
	var printed bytes.Buffer
	replay.Compare(changed, base).Print(&printed)
	for _, want := range []string{"identical document metrics in 0 of 3", "v2_sections", "baseline", "a case is identical when"} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("the comparison lacks %q:\n%s", want, printed.String())
		}
	}
	raw, _ := json.Marshal(c)
	if !strings.Contains(string(raw), `"baseline"`) || strings.Contains(string(raw), `"other"`) {
		t.Errorf("the JSON fields: %s", raw)
	}
}
