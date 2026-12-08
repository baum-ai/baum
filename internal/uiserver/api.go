package uiserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/baum-ai/baum/internal/addedtiles"
	"github.com/baum-ai/baum/internal/agentdirs"
	"github.com/baum-ai/baum/internal/agentplugins"
	"github.com/baum-ai/baum/internal/codeintel"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/doctor"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/tiledrafts"
	"github.com/baum-ai/baum/internal/tilelibrary"
	"github.com/baum-ai/baum/internal/tileview"
	"github.com/baum-ai/baum/internal/viewserver"
	"github.com/baum-ai/baum/sessions"
)

// LocalAPI composes the existing local services. It never selects a filesystem
// path supplied by HTTP: document selectors must name a registered clone ID.
// Providers for later capabilities may be installed without changing the
// authentication or instance boundary.
type LocalAPI struct {
	Integrations     http.Handler
	Registry         *repos.Registry
	Config           config.Config
	PRs, Index, Jobs http.Handler
	Background       http.Handler
	GitHubAuth       http.Handler
	// Automatic serves /api/automatic: the automatic generation preferences
	// and per-repository status.
	Automatic http.Handler
	// Live serves /api/live-sessions: the agent sessions in progress, and
	// /api/live-sessions/{agent}/{id}/transcript: one of their transcripts.
	Live http.Handler
	// AgentRequests serves /api/agent-requests and /api/agent-messages: the
	// permission requests and questions agents wait on the app to answer, and
	// the messages queued for running sessions (internal/agentrequests).
	AgentRequests http.Handler
	// Clones serves /api/clones/found: the local clones found without asking.
	Clones http.Handler
	// Merge serves /api/prs/merge-options and /api/prs/merge: merging a pull
	// request from the app.
	Merge http.Handler
	// Review serves /api/prs/review: submitting a pull request review with
	// inline comments from the app.
	Review http.Handler
	// Chat serves GET /api/prs/chat: the stored conversations of the earlier
	// Ask feature with the agent that wrote a review (ChatHandler).
	Chat http.Handler
	// Update serves /api/prs/update-branch and /api/prs/rerun-checks, with
	// their -options reads: updating a pull request's branch and re-running its
	// failed workflow runs. With merging, submitting a review and a
	// fix's push, they are the GitHub writes the app makes.
	Update http.Handler
	// GitHubReads serves /api/prs/threads, /api/prs/timeline and /api/issue:
	// read-only GitHub answers for baum's MCP tools.
	GitHubReads http.Handler
	// LinkedIssues serves GET /api/prs/issues and /api/prs/issue: the issues
	// linked to a pull request, GitHub's and the connected trackers'
	// (LinkedIssuesHandler).
	LinkedIssues http.Handler
	// Groups serves /api/groups: review groups and their combined reviews
	// (internal/reviewgroups).
	Groups http.Handler
	// Units serves /api/units: the review units a pull request is in, and
	// their Linear issues read on request (reviewgroups.UnitsAPI).
	Units http.Handler
	// Inboxes serves /api/inboxes: the saved filters listed under Inbox in
	// the app. Without it the route reports the capability unavailable.
	Inboxes http.Handler
	// Console serves /api/console/: the session panel's conversations and
	// their proposals (internal/console). Without it the routes report the
	// capability unavailable.
	Console http.Handler
	// Inbox serves /api/inbox: the queue the daemon builds, with which saved
	// inboxes hold each pull request (internal/inboxqueue).
	Inbox http.Handler
	// TileChecks serves /api/tile-checks/: the render check's runner routes
	// and the tiles page's first-show preflight (internal/tilechecks).
	// Without it the routes report the capability unavailable.
	TileChecks http.Handler
	// UIState keeps inbox bookkeeping and review drafts across browser origins.
	UIState http.Handler
	// GitHubRepositories serves the account's repositories for picking
	// (/api/github/repositories) and cloning one
	// (/api/repositories/{owner}/{name}/clone and clone-target).
	GitHubRepositories http.Handler
	// PlanUsage serves /api/plan-usage: what remains of the Claude and Codex
	// plans.
	PlanUsage http.Handler
	// PlanUsageCached returns the plans PlanUsage last read, without reading
	// again: what CachedPlans filters for the MCP server, which must never
	// cause a fetch.
	PlanUsageCached func() []json.RawMessage
	// Analytics serves /api/analytics: what the agents did, cost and
	// delivered (internal/analytics).
	Analytics http.Handler
	// CurrentName lets POST /api/repos register a folder whose remote uses
	// an earlier name of the repository (repos.Registry.HandlerWith).
	CurrentName repos.CurrentName
	Changed     func()
	// Timeline serves /api/timeline/: the features and decisions of the
	// local decision log (internal/decisionlog).
	Timeline http.Handler
	// Sessions are the session stores a pull request page's linked sessions
	// are read from; the zero value reads this computer's default stores.
	Sessions sessions.Options
	// CodeIntel answers a saved review's code intelligence routes
	// (/api/intel/status, /api/intel/query, /api/intel/external) with
	// language servers run on the review's head. Without it they report code
	// intelligence unavailable; /api/intel/file works either way.
	CodeIntel *codeintel.Manager
	// Facts builds what GET /api/facts answers: a pull request's facts for
	// its page while it has no saved review (internal/facts). Without it the
	// route reports the capability unavailable.
	Facts FactsSource
	// Decisions builds the handler of /api/decisions, the decisions captured
	// from agent sessions (internal/decisionlog), given the sessions a pull
	// request's saved review links, as its PR page lists them.
	Decisions func(LinkedSessions) http.Handler
	// DecisionModel resolves the decision model capture uses with the given
	// preferences, for GET and PUT /api/settings/decisions; nil reports none.
	DecisionModel func(context.Context, repos.Preferences) DecisionModel
	// ClaudeSignedIn checks a Claude Code configuration directory chosen
	// for data extraction (agentdirs.Claude.Choose); nil asks the claude the
	// config file names, else the one on PATH.
	ClaudeSignedIn agentdirs.SignedIn
	// CodexSignedIn is the same for a Codex home (agentdirs.Codex.Choose);
	// nil asks the codex the config file names, else the one on PATH.
	CodexSignedIn agentdirs.SignedIn
	// DecisionsChanged, when set, is called after a change to what decision
	// capture does: its settings or a repository's. The daemon publishes the
	// app's decisions event with it.
	DecisionsChanged func()
	// DecisionSettingsChanged, when set, is called after a save of the
	// global decision capture settings alone (not a repository's), after
	// DecisionsChanged. The daemon has the review units follow it.
	DecisionSettingsChanged func()
	// ConcurrencyChanged, when set, applies a new job concurrency
	// (repos.Preferences.JobConcurrency) to the running queue.
	ConcurrencyChanged func(int)
	// Log receives what the API logs; nil is slog.Default.
	Log *slog.Logger
	// Diagnostics builds the report served at /api/diagnostics; nil serves the
	// capability fields with a null report. It must honour its context.
	Diagnostics func(context.Context) doctor.Report
	// HookTrust checks Codex session reporting without running a conversation.
	HookTrust func(context.Context) agentplugins.HookTrust
	// DiagnosticsTimeout bounds one shared run; zero means
	// defaultDiagnosticsTimeout.
	DiagnosticsTimeout time.Duration
	// Version is this baum's version, named in the "Report a problem" link
	// that /api/diagnostics returns.
	Version string
	// Added keeps the tiles each person added to a pull request's review
	// page, which the tile route serves and POST /api/tiles/added removes
	// and restores. Without it no tile is added and the route reports the
	// capability unavailable.
	Added *addedtiles.Service
	// Fills fills the tiles a person added to a review that a version has
	// no data for; nil leaves them pending.
	Fills TileFiller
	// TileTypes is the person's tile library, which GET
	// /api/tile-types/{name}/preview draws a type from and the Tile library
	// page's routes (tilelibrarypage.go) list and change. Without it only baum's
	// own types preview and the library is empty.
	TileTypes *tilelibrary.Store
	// TileImportCheck runs the render check on an imported tile type's
	// samples (tilechecks.Checker.ImportCheck). An import runs it and refuses
	// a type that fails; with no runner, or nil, the type is saved "Not
	// checked yet", and the check runs in the background on its first
	// preview once a runner is there, marking it checked (Store.MarkChecked).
	TileImportCheck tilelibrary.SampleCheck
	// Drafts are the pending cards of tiles being made in the session panel,
	// which the tile route serves beside the tiles and DELETE
	// /api/tiles/drafts removes. Nil serves none.
	Drafts *tiledrafts.Store

	// diagnosticsWaiting is a test hook, called once a request is waiting on
	// the shared run.
	diagnosticsWaiting func()
}

// FactsSource builds and keeps pull requests' facts (review.Facts);
// *facts.Service implements it.
type FactsSource interface {
	// Facts answers the pull request's facts at head, the head the page
	// shows, building them when they are due.
	Facts(ctx context.Context, clone repos.Clone, number int, head string) ([]byte, error)
	// Cached is the facts last built for the pull request and the head they
	// describe, nil when none; it never reads GitHub.
	Cached(clone repos.Clone, number int) ([]byte, string)
}

const defaultDiagnosticsTimeout = 45 * time.Second

var errDiagnosticsTimeout = errors.New("diagnostics timed out")

// LocalHandler owns bounded per-document viewer resources.
type LocalHandler struct {
	http.Handler
	documents *documentCache
}

func (h *LocalHandler) InvalidateSessions() { h.documents.invalidateSessions() }

func (h *LocalHandler) Close() { h.documents.close() }
func (a LocalAPI) Handler() *LocalHandler {
	cache := newDocumentCache()
	cache.sessions = a.Sessions
	cache.intel = a.CodeIntel
	mux := http.NewServeMux()
	registry := a.Registry.HandlerWith(a.CurrentName)
	mutate := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		registry.ServeHTTP(w, r)
		if r.Method != "GET" && r.Method != "HEAD" {
			if a.Changed != nil {
				a.Changed()
			}
			if a.DecisionsChanged != nil {
				a.DecisionsChanged()
			}
		}
	})
	mux.Handle("/api/repos", mutate)
	mux.Handle("/api/repos/", mutate)
	mux.Handle("/api/repositories", mutate)
	mux.Handle("/api/repositories/", mutate)
	provider := func(h http.Handler, code string) http.Handler {
		if h != nil {
			return h
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				http.Error(w, "capability unavailable", http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, map[string]any{"available": false, "code": code})
		})
	}
	connections := provider(a.Integrations, "integrations_unavailable")
	mux.Handle("/api/integrations", connections)
	mux.Handle("/api/integrations/", connections)
	merge := provider(a.Merge, "merge_unavailable")
	mux.Handle("GET /api/prs/merge-options", merge)
	mux.Handle("POST /api/prs/merge", merge)
	mux.Handle("POST /api/prs/review", provider(a.Review, "review_unavailable"))
	mux.Handle("GET /api/prs/chat", provider(a.Chat, "chat_unavailable"))
	update := provider(a.Update, "update_unavailable")
	mux.Handle("GET /api/prs/update-branch-options", update)
	mux.Handle("POST /api/prs/update-branch", update)
	mux.Handle("GET /api/prs/rerun-checks-options", update)
	mux.Handle("POST /api/prs/rerun-checks", update)
	mux.Handle("GET /api/prs/review-threads", update)
	reads := provider(a.GitHubReads, "github_reads_unavailable")
	mux.Handle("GET /api/prs/threads", reads)
	mux.Handle("GET /api/prs/timeline", reads)
	mux.Handle("GET /api/issue", reads)
	linkedIssues := provider(a.LinkedIssues, "linked_issues_unavailable")
	mux.Handle("GET /api/prs/issues", linkedIssues)
	mux.Handle("GET /api/prs/issue", linkedIssues)
	mux.Handle("POST /api/prs/resolve-thread", update)
	mux.Handle("GET /api/prs/failing-checks", update)
	mux.Handle("GET /api/prs/checks", update)
	mux.Handle("GET /api/prs/check-log", update)
	mux.Handle("GET /api/prs/description", update)
	mux.Handle("GET /api/prs/conflicts", update)
	mux.Handle("POST /api/prs/rerun-job", update)
	mux.Handle("/api/prs", provider(a.PRs, "discovery_unavailable"))
	mux.Handle("/api/prs/", provider(a.PRs, "discovery_unavailable"))
	mux.Handle("/api/background", provider(a.Background, "background_unavailable"))
	mux.Handle("GET /api/debug/stats", debugStats())
	mux.Handle("GET /api/debug/pprof/", debugProfiles())
	mux.Handle("/api/automatic", provider(a.Automatic, "automatic_unavailable"))
	mux.Handle("POST /api/automatic/catch-up", provider(a.Automatic, "automatic_unavailable"))
	mux.Handle("/api/live-sessions", provider(a.Live, "live_sessions_unavailable"))
	mux.Handle("/api/live-sessions/", provider(a.Live, "live_sessions_unavailable"))
	agentRequests := provider(a.AgentRequests, "agent_requests_unavailable")
	mux.Handle("/api/agent-requests", agentRequests)
	mux.Handle("/api/agent-requests/", agentRequests)
	mux.Handle("/api/agent-messages", agentRequests)
	mux.Handle("/api/agent-messages/", agentRequests)
	mux.Handle("/api/groups", provider(a.Groups, "groups_unavailable"))
	mux.Handle("/api/groups/", provider(a.Groups, "groups_unavailable"))
	mux.Handle("/api/units", provider(a.Units, "units_unavailable"))
	mux.Handle("/api/units/", provider(a.Units, "units_unavailable"))
	mux.Handle("/api/inboxes", provider(a.Inboxes, "inboxes_unavailable"))
	mux.Handle("/api/console/", provider(a.Console, "console_unavailable"))
	mux.Handle("/api/inbox", provider(a.Inbox, "inbox_unavailable"))
	mux.Handle("/api/tile-checks/", provider(a.TileChecks, "tile_checks_unavailable"))
	mux.Handle("/api/ui-state/", provider(a.UIState, "ui_state_unavailable"))
	mux.Handle("/api/clones/found", provider(a.Clones, "clones_unavailable"))
	mux.Handle("/api/clones/found/", provider(a.Clones, "clones_unavailable"))
	repositories := provider(a.GitHubRepositories, "github_repositories_unavailable")
	mux.Handle("GET /api/github/repositories", repositories)
	mux.Handle("GET /api/repositories/{owner}/{name}/clone-target", repositories)
	mux.Handle("GET /api/repositories/{owner}/{name}/clone", repositories)
	mux.Handle("POST /api/repositories/{owner}/{name}/clone", repositories)
	if a.PlanUsage != nil {
		mux.HandleFunc("/api/plan-usage", a.planUsageHandler)
	} else {
		mux.Handle("/api/plan-usage", provider(nil, "plan_usage_unavailable"))
	}
	mux.Handle("/api/analytics", provider(a.Analytics, "analytics_unavailable"))
	mux.Handle("/api/timeline/", provider(a.Timeline, "timeline_unavailable"))
	var decisions http.Handler
	if a.Decisions != nil {
		decisions = a.Decisions(a.linkedSessions(cache, viewserver.MaxDocumentBytes))
	}
	mux.Handle("/api/decisions", provider(decisions, "decisions_unavailable"))
	mux.Handle("/api/github-auth", provider(a.GitHubAuth, "github_auth_unavailable"))
	mux.Handle("/api/github-auth/", provider(a.GitHubAuth, "github_auth_unavailable"))
	mux.Handle("/api/index", provider(a.Index, "index_unavailable"))
	mux.Handle("/api/jobs", provider(a.Jobs, "runner_unavailable"))
	mux.Handle("/api/jobs/", provider(a.Jobs, "runner_unavailable"))
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		// The app's backend and model, chosen during setup, override the file.
		cfg := a.Config
		source := ""
		if len(cfg.AgentEnv) > 0 {
			source = "file"
		}
		fixBackend, fixModel, fixEffort, fixClaudeDir, fixCodexHome := "", "", "", "", ""
		fixNetwork := true
		unitBackend, unitModel, unitEffort := "", "", ""
		fixBots := fixBotsBody{Mode: repos.FixBotsExcept, Logins: []string{}}
		concurrency := repos.MaxJobConcurrency
		prefs, prefsErr := a.Registry.Preferences(r.Context())
		if prefsErr == nil {
			concurrency = prefs.Concurrency()
			cfg = prefs.Resolve(cfg)
			if prefs.FixBackend != nil {
				fixBackend = string(*prefs.FixBackend)
			}
			if prefs.FixModel != nil {
				fixModel = *prefs.FixModel
			}
			if prefs.FixEffort != nil {
				fixEffort = *prefs.FixEffort
			}
			fixNetwork = prefs.FixNetworkAllowed()
			if prefs.UnitBackend != nil {
				unit := prefs.ResolveUnit(cfg)
				unitBackend, unitModel, unitEffort = string(unit.Backend), unit.Model, unit.Effort
			}
			if len(prefs.FixBots.Logins) > 0 {
				fixBots = fixBotsBody{Mode: prefs.FixBots.Mode, Logins: prefs.FixBots.Logins}
				if fixBots.Mode == "" {
					fixBots.Mode = repos.FixBotsExcept
				}
			}
			if prefs.FixBackend != nil && prefs.FixClaudeConfigDir != nil {
				fixClaudeDir = *prefs.FixClaudeConfigDir
			}
			if prefs.FixBackend != nil && prefs.FixCodexHome != nil {
				fixCodexHome = *prefs.FixCodexHome
			}
			if len(prefs.AgentEnv) > 0 {
				source = "app"
			}
		}
		env, masked := maskAgentEnv(r.Context(), cfg.AgentEnv, prefs.AgentEnvHidden)
		writeJSON(w, struct {
			Backend config.Backend `json:"backend"`
			Model   string         `json:"model"`
			Budgets config.Budgets `json:"budgets"`
			Caps    map[string]int `json:"caps"`
			// AgentEnv holds every variable's name; a secret's value is
			// left out ("") and AgentEnvMasked says it is set.
			AgentEnv       map[string]string `json:"agent_env"`
			AgentEnvMasked map[string]string `json:"agent_env_masked"`
			AgentEnvSource string            `json:"agent_env_source"`
			FixBackend     string            `json:"fix_backend"`
			FixModel       string            `json:"fix_model"`
			Effort         string            `json:"effort"`
			FixEffort      string            `json:"fix_effort"`
			FixNetwork     bool              `json:"fix_network"`
			// The agent of reviews of several pull requests (units and
			// groups); all empty while it follows the reviews'.
			UnitBackend    string      `json:"unit_backend"`
			UnitModel      string      `json:"unit_model"`
			UnitEffort     string      `json:"unit_effort"`
			FixBots        fixBotsBody `json:"fix_bots"`
			JobConcurrency int         `json:"job_concurrency"`
			// The time limits in force, in whole minutes; a session time
			// limit of 0 is no limit.
			ReviewTimeLimit  int `json:"review_time_limit_minutes"`
			RunTimeLimit     int `json:"run_time_limit_minutes"`
			SessionTimeLimit int `json:"session_time_limit_minutes"`
			// The Claude Code configuration directories chosen for reviews
			// and fixes, empty for the environment's; the one the
			// environment gives, and every one baum knows, to choose from.
			ClaudeConfigDir        string   `json:"claude_config_dir"`
			FixClaudeConfigDir     string   `json:"fix_claude_config_dir"`
			DefaultClaudeConfigDir string   `json:"default_claude_config_dir"`
			ClaudeConfigDirs       []string `json:"claude_config_dirs"`
			// The same for Codex homes.
			CodexHome        string   `json:"codex_home"`
			FixCodexHome     string   `json:"fix_codex_home"`
			DefaultCodexHome string   `json:"default_codex_home"`
			CodexHomes       []string `json:"codex_homes"`
			// Home is the user's home directory, which the app writes as ~
			// in those paths.
			Home string `json:"home"`
			// The app's saved choices could not be read, so the answer is
			// the config file's alone: not what a run started now would use
			// once they can be read again.
			PreferencesUnavailable bool `json:"preferences_unavailable,omitempty"`
		}{cfg.Backend, cfg.Model, cfg.Budgets, cfg.Caps, env, masked, source, fixBackend, fixModel, cfg.Effort, fixEffort, fixNetwork, unitBackend, unitModel, unitEffort, fixBots, concurrency,
			minutes(cfg.Budgets.ReviewTimeout), minutes(cfg.Budgets.RunTimeout), minutes(cfg.Budgets.SessionTimeout),
			cfg.ClaudeConfigDir, fixClaudeDir, defaultAgentDir(cfg, agentdirs.Claude), agentdirs.Claude.All(""),
			cfg.CodexHome, fixCodexHome, defaultAgentDir(cfg, agentdirs.Codex), agentdirs.Codex.All(""), userHome(), prefsErr != nil})
	})
	// The time limits apply to runs that start after the change. The
	// session time limit is optional: left out, it keeps the saved one; 0 is
	// no limit.
	mux.HandleFunc("PUT /api/settings/time-limits", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ReviewTimeLimit  int  `json:"review_time_limit_minutes"`
			RunTimeLimit     int  `json:"run_time_limit_minutes"`
			SessionTimeLimit *int `json:"session_time_limit_minutes"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid JSON request", http.StatusBadRequest)
			return
		}
		if err := checkTimeLimits(input.ReviewTimeLimit, input.RunTimeLimit, input.SessionTimeLimit); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		prefs, err := a.updatePreferences(r.Context(), nil, func(p repos.Preferences) repos.Preferences {
			return setTimeLimits(p, input.ReviewTimeLimit, input.RunTimeLimit, input.SessionTimeLimit)
		})
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		budgets := prefs.Resolve(a.Config).Budgets
		writeJSON(w, map[string]int{"review_time_limit_minutes": minutes(budgets.ReviewTimeout), "run_time_limit_minutes": minutes(budgets.RunTimeout),
			"session_time_limit_minutes": minutes(budgets.SessionTimeout)})
	})
	mux.HandleFunc("GET /api/settings/panel", a.getPanel)
	mux.HandleFunc("PUT /api/settings/panel", a.putPanel)
	mux.HandleFunc("GET /api/settings/appearance", a.getAppearance)
	mux.HandleFunc("PUT /api/settings/appearance", a.putAppearance)
	mux.HandleFunc("POST /api/settings/appearance/themes", a.postTheme)
	mux.HandleFunc("PATCH /api/settings/appearance/themes/{id}", a.patchTheme)
	mux.HandleFunc("DELETE /api/settings/appearance/themes/{id}", a.deleteTheme)
	mux.HandleFunc("GET /api/settings/plan-usage", a.getPlanUsageSettings)
	mux.HandleFunc("PUT /api/settings/plan-usage", a.putPlanUsageSettings)
	mux.HandleFunc("GET /api/settings/decisions", a.getDecisionSettings)
	mux.HandleFunc("PUT /api/settings/decisions", a.putDecisionSettings)
	mux.HandleFunc("GET /api/settings/labs", a.getLabs)
	mux.HandleFunc("PUT /api/settings/labs", a.putLabs)
	mux.HandleFunc("GET /api/settings/language-servers", a.getLanguageServers)
	mux.HandleFunc("POST /api/settings/language-servers/{id}/install", a.installLanguageServer)
	mux.HandleFunc("DELETE /api/settings/language-servers/{id}", a.removeLanguageServer)
	// Custom prompts; a run resolves them when it starts, so no change
	// notification is needed.
	mux.HandleFunc("GET /api/settings/prompts", func(w http.ResponseWriter, r *http.Request) {
		a.Registry.ServePrompts(w, r, repos.GlobalPrompts)
	})
	mux.HandleFunc("PUT /api/settings/prompts/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.Registry.ServePromptPut(w, r, repos.GlobalPrompts, r.PathValue("id"))
	})
	// The app's agent environment replaces the config file's; an empty one
	// goes back to the file's. Keep names the variables whose values, never
	// shown (maskAgentEnv), stay as they are in force; Renamed maps a new
	// name to the name whose value in force it takes.
	mux.HandleFunc("PUT /api/settings/agent-env", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			AgentEnv map[string]string `json:"agent_env"`
			Keep     []string          `json:"keep"`
			Renamed  map[string]string `json:"renamed"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid JSON request", http.StatusBadRequest)
			return
		}
		if err := config.ValidateAgentEnv(input.AgentEnv); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var invalid error
		prefs, err := a.Registry.UpdatePreferencesIf(r.Context(), func(p repos.Preferences) (repos.Preferences, error) {
			env, hidden, err := keepAgentEnv(input.AgentEnv, input.Keep, input.Renamed, p.Resolve(a.Config).AgentEnv)
			if err != nil {
				invalid = err
				return p, err
			}
			p = setAgentEnv(p, env)
			p.AgentEnvHidden = nil
			if len(p.AgentEnv) > 0 {
				p.AgentEnvHidden = hidden
			}
			return p, nil
		})
		if invalid != nil {
			http.Error(w, invalid.Error(), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		env, masked := maskAgentEnv(r.Context(), prefs.Resolve(a.Config).AgentEnv, prefs.AgentEnvHidden)
		writeJSON(w, map[string]map[string]string{"agent_env": env, "agent_env_masked": masked})
	})
	// How many jobs run at once applies to the running queue at once
	// (saveJobConcurrency).
	mux.HandleFunc("PUT /api/settings/job-concurrency", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			JobConcurrency int `json:"job_concurrency"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid JSON request", http.StatusBadRequest)
			return
		}
		if err := checkJobConcurrency(input.JobConcurrency); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		prefs, err := a.saveJobConcurrency(r.Context(), input.JobConcurrency, nil)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]int{"job_concurrency": prefs.Concurrency()})
	})
	// Each fresh read starts Codex processes, so answers are cached for a few
	// minutes; ?refresh=1 reads again.
	hookTrust := newHookTrustCache(a.HookTrust)
	mux.HandleFunc("GET /api/agent-hooks/codex", func(w http.ResponseWriter, r *http.Request) {
		if a.HookTrust == nil {
			writeJSON(w, map[string]bool{"available": false})
			return
		}
		writeJSON(w, hookTrust.Get(r.URL.Query().Get("refresh") == "1"))
	})
	var diagnostics singleflight.Group
	diagnosticsReports := newDiagnosticsCache()
	mux.HandleFunc("GET /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{"local": true, "generation_runner": a.Jobs != nil, "discovery": a.PRs != nil, "index": a.Index != nil, "report": nil}
		// The report's paths are this user's; the app shows the home directory as ~.
		if home, err := os.UserHomeDir(); err == nil {
			body["home"] = home
		}
		if a.Diagnostics != nil {
			timeout := a.DiagnosticsTimeout
			if timeout <= 0 {
				timeout = defaultDiagnosticsTimeout
			}
			// Concurrent requests share one run, which a single client
			// disconnecting does not cancel.
			result := diagnosticsReports.doChan(&diagnostics, r.URL.Query().Get("refresh") != "", func() (any, error) {
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				done := make(chan doctor.Report, 1)
				go func() { done <- a.Diagnostics(ctx) }()
				select {
				case report := <-done:
					return report, nil
				case <-ctx.Done():
					return nil, errDiagnosticsTimeout
				}
			})
			if a.diagnosticsWaiting != nil {
				a.diagnosticsWaiting()
			}
			select {
			case <-r.Context().Done():
				return
			case res := <-result:
				if res.Err != nil {
					http.Error(w, res.Err.Error(), http.StatusGatewayTimeout)
					return
				}
				body["report"] = res.Val
				if report, ok := res.Val.(doctor.Report); ok {
					home, _ := os.UserHomeDir()
					info := doctor.IssueInfo{
						Version: cmp.Or(a.Version, "unknown"),
						OS:      runtime.GOOS + "/" + runtime.GOARCH,
						Home:    home,
					}
					// The tray and window menu open the link; the app's
					// Report a problem dialog builds its own from the parts.
					body["report_issue_url"] = doctor.IssueURL(report, info)
					body["report_issue"] = report.PublicIssueParts(info)
				}
			}
		}
		writeJSON(w, body)
	})
	mux.HandleFunc("GET /api/versions", func(w http.ResponseWriter, r *http.Request) {
		c, key, _, ok := a.selector(w, r)
		if !ok {
			return
		}
		s, err := store.Open(c.CommonDir, "", false)
		if err != nil {
			apiError(w, err)
			return
		}
		versions, err := s.Versions(r.Context(), key)
		if err != nil {
			apiError(w, err)
			return
		}
		writeJSON(w, versions)
	})
	// viewed serves a request with the document's viewer. hold keeps one of
	// the request slots while the viewer answers; a code intelligence
	// request, which may wait half a minute on a language server, gives its
	// slot back once it has the viewer so it never holds up the page's reads.
	viewed := func(hold bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			serveViewed(a, cache, hold, w, r)
		}
	}
	document := viewed(true)
	intel := viewed(false)
	mux.HandleFunc("GET /api/document", document)
	mux.HandleFunc("GET /api/tiles", a.tilesHandler(cache.requests, new(tileview.Cache)))
	mux.HandleFunc("GET /api/tile-types/{name}/preview", a.tileTypePreview)
	a.tileLibraryRoutes(mux)
	a.addedRoutes(mux)
	a.draftRoutes(mux)
	mux.HandleFunc("GET /api/sessions", document)
	mux.HandleFunc("GET /api/sessions/{id}", document)
	mux.HandleFunc("GET /api/patch", document)
	mux.HandleFunc("GET /api/commits", document)
	mux.HandleFunc("GET /api/commit", document)
	mux.HandleFunc("GET /api/commit-patch", document)
	mux.HandleFunc("GET /api/file", document)
	mux.HandleFunc("GET /api/intel/status", intel)
	mux.HandleFunc("POST /api/intel/query", intel)
	mux.HandleFunc("GET /api/intel/file", intel)
	mux.HandleFunc("GET /api/intel/external", intel)
	mux.HandleFunc("GET /api/css-variables", document)
	a.factsRoutes(mux, cache)
	a.cloneRoutes(mux)
	mux.HandleFunc("GET /api/attachments/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, key, n, ok := a.selector(w, r)
		if !ok {
			return
		}
		s, err := store.Open(c.CommonDir, "", false)
		if err != nil {
			apiError(w, err)
			return
		}
		image, err := s.Attachment(r.Context(), key, n, r.PathValue("id"))
		if errors.Is(err, store.ErrNotFound) && a.Added != nil {
			// An image of a tile the person added (an images tile) is the
			// pull request's, on every version.
			if added, aerr := a.Added.Image(r.Context(), addedtiles.Key(key.Repository, key.Number), r.PathValue("id")); aerr == nil {
				image, err = store.Attachment{ID: r.PathValue("id"), ContentType: added.ContentType, Bytes: added.Bytes}, nil
			}
		}
		if err != nil {
			apiError(w, err)
			return
		}
		var content io.ReadSeeker = bytes.NewReader(image.Bytes)
		if image.Path != "" {
			file, err := os.Open(image.Path)
			if err != nil {
				apiError(w, err)
				return
			}
			defer file.Close()
			content = file
		}
		w.Header().Set("Content-Type", image.ContentType)
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		// ServeContent answers range requests, which video playback makes.
		http.ServeContent(w, r, "", time.Time{}, content)
	})

	return &LocalHandler{Handler: mux, documents: cache}
}
func (a LocalAPI) selector(w http.ResponseWriter, r *http.Request) (repos.Clone, store.Key, int, bool) {
	q := r.URL.Query()
	id := q.Get("clone")
	number, err := strconv.Atoi(q.Get("pr"))
	n := 0
	var nerr error
	if raw := q.Get("version"); raw != "" {
		n, nerr = strconv.Atoi(raw)
	}
	if id == "" || err != nil || number <= 0 || nerr != nil || n < 0 {
		http.Error(w, "clone and positive pr required; version must be nonnegative", http.StatusBadRequest)
		return repos.Clone{}, store.Key{}, 0, false
	}
	clones, err := a.Registry.List(r.Context())
	if err != nil {
		apiError(w, err)
		return repos.Clone{}, store.Key{}, 0, false
	}
	for _, c := range clones {
		if c.ID == id {
			return c, store.Key{Repository: c.Repository, Number: number}, n, true
		}
	}
	http.NotFound(w, r)
	return repos.Clone{}, store.Key{}, 0, false
}
func apiError(w http.ResponseWriter, err error) {
	status := 500
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, repos.ErrNotFound) {
		status = 404
	}
	http.Error(w, http.StatusText(status), status)
}

// defaultAgentDir is the directory of agent a run gets when the app chose
// none: agent_env's variable (CLAUDE_CONFIG_DIR, CODEX_HOME), else the
// daemon's own, else the default (~/.claude, ~/.codex).
func defaultAgentDir(cfg config.Config, agent agentdirs.Agent) string {
	for _, entry := range cfg.AgentEnviron() {
		if value, ok := strings.CutPrefix(entry, agent.Env+"="); ok && value != "" {
			// Cleaned as the known directories are: "~/.claude.personal"
			// expands to home + "/.claude.personal", which on Windows is not
			// the same string as the recorded directory.
			if dir, err := agentdirs.Normalize(value); err == nil {
				return dir
			}
			return value
		}
	}
	return agent.Current()
}

// userHome is the user's home directory, or "" when it is not known.
func userHome() string {
	home, _ := os.UserHomeDir()
	return home
}

// minutes is a time limit in whole minutes, rounded up.
func minutes(d config.Duration) int {
	return int((time.Duration(d) + time.Minute - 1) / time.Minute)
}

// RegisteredRepository resolves a registered clone ID, without allowing a
// request to use arbitrary repository names or local paths.
func RegisteredRepository(ctx context.Context, registry *repos.Registry, id string) (string, error) {
	clones, err := registry.List(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range clones {
		if c.ID == id {
			return strings.ToLower(c.Repository), nil
		}
	}
	return "", repos.ErrNotFound
}

// pickedRepository resolves a picked repository by owner/name, with or without
// a clone.
func pickedRepository(ctx context.Context, registry *repos.Registry, name string) (string, error) {
	list, err := registry.Repositories(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range list {
		if strings.EqualFold(r.Repository, name) {
			return strings.ToLower(r.Repository), nil
		}
	}
	return "", repos.ErrNotFound
}

// noStore forces Cache-Control: no-store on the response it wraps, keeping the
// ETag and status the handler chose. The header is set when the status is
// written, after the handler's own.
type noStore struct{ http.ResponseWriter }

func (w noStore) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(code)
}

func (w noStore) Write(b []byte) (int, error) {
	w.Header().Set("Cache-Control", "no-store")
	return w.ResponseWriter.Write(b)
}

func (w noStore) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// fixBotsBody is repos.FixBots as GET /api/settings reports it: both fields
// always there, an empty list as [].
type fixBotsBody struct {
	Mode   string   `json:"mode"`
	Logins []string `json:"logins"`
}
