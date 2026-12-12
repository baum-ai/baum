package sessions

import (
	"github.com/baum-ai/agentsessions"
	"github.com/baum-ai/agentsessions/collector"
	"github.com/baum-ai/agentsessions/collector/model"
	"github.com/baum-ai/agentsessions/metrics"
	"github.com/baum-ai/agentsessions/prompttext"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/internal/agentdirs"
	"github.com/baum-ai/baum/internal/workstats"
)

type workstatsSink struct{}

func (workstatsSink) Add(name string, delta int64)         { workstats.Add(name, delta) }
func (workstatsSink) Gauge(name string, read func() int64) { workstats.Gauge(name, read) }

func init() {
	metrics.SetSink(workstatsSink{})
	collector.SetClaudeConfigDirsProvider(func() []string { return agentdirs.Claude.All("") })
	collector.SetCodexHomesProvider(func() []string { return agentdirs.Codex.All("") })
	model.RegisterAgentRunDirPrefix(agent.RunDirPrefix)
	agentsessions.RegisterGenerationRunMarker(GenerationRunMarker)
	prompttext.RegisterLeadPrefix(AppMessageLead)
}
