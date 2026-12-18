package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/baum-ai/baum/internal/automatic"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/repos"
)

// reviewSettings is what "reviews show" prints: the effective choices, the
// app's preferences over the config file.
type reviewSettings struct {
	Backend      config.Backend `json:"backend"`
	Model        string         `json:"model"`
	Automatic    bool           `json:"automatic"`
	PullRequests string         `json:"pull_requests"`
	// Updates is how automatic reviews follow later pushes: always,
	// on_open or on_change.
	Updates string `json:"updates"`
	// MaxLines is the largest pull request, in changed lines, reviewed
	// automatically; 0 is no limit.
	MaxLines int `json:"max_lines"`
	// Effort is the reviews' reasoning effort, empty for the agent's own.
	Effort string `json:"effort"`
	// FixBackend, FixModel and FixEffort are empty when fixes follow the
	// reviews.
	FixBackend string `json:"fix_backend"`
	FixModel   string `json:"fix_model"`
	FixEffort  string `json:"fix_effort"`
	// FixNetwork is whether the fix agent's commands get network access.
	FixNetwork bool `json:"fix_network"`
	// UnitBackend, UnitModel and UnitEffort are the agent of unit reviews,
	// a review unit's or a group's: empty when they follow the reviews. An
	// empty UnitModel with a UnitBackend is that agent's default.
	UnitBackend string `json:"unit_backend"`
	UnitModel   string `json:"unit_model"`
	UnitEffort  string `json:"unit_effort"`
	// DecisionsChosenBackend and DecisionsModel are the data extraction
	// backend and model the app chose, decision capture's and the feature
	// log's: empty for the reviews' backend and its default model.
	DecisionsChosenBackend string `json:"decisions_chosen_backend"`
	DecisionsModel         string `json:"decisions_model"`
	// DecisionsEffort is data extraction's reasoning effort, empty for the
	// agent's own.
	DecisionsEffort string `json:"decisions_effort"`
	// DecisionsBackend and DecisionsEffectiveModel are the backend and model
	// extraction uses (decisionlog.EffectiveModel; empty when unknown), and
	// DecisionsModelIgnored says it does not use DecisionsModel.
	DecisionsBackend        string `json:"decisions_backend"`
	DecisionsEffectiveModel string `json:"decisions_effective_model"`
	DecisionsModelIgnored   bool   `json:"decisions_model_ignored"`
	// SessionScope is whether the scope of agent sessions is extracted.
	SessionScope bool `json:"session_scope"`
}

const pullRequestsBoth = "both"

func newReviewsCommand() *cobra.Command {
	root := &cobra.Command{Use: "reviews", Short: "Show or change how the app generates reviews"}
	open := func() (*repos.Registry, error) { return repos.Open("") }
	show := &cobra.Command{Use: "show", Short: "Print the effective review settings as JSON", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		r, e := open()
		if e != nil {
			return e
		}
		defer func() { _ = r.Close() }()
		prefs, e := r.Preferences(cmd.Context())
		if e != nil {
			return e
		}
		cfg, e := config.Load(config.Overrides{})
		if e != nil {
			return e
		}
		effective := decisionlog.EffectiveModel(cmd.Context(), cfg, prefs, generate.Backends{}, nil)
		cfg = prefs.Resolve(cfg)
		settings := reviewSettings{
			Backend:      cfg.Backend,
			Model:        cfg.Model,
			Effort:       cfg.Effort,
			Automatic:    prefs.Automatic,
			PullRequests: cmp.Or(prefs.PullRequests, pullRequestsBoth),
			Updates:      prefs.ReviewUpdates(),
			SessionScope: prefs.Decisions.Scope == nil || *prefs.Decisions.Scope,
			MaxLines:     prefs.AutomaticLineLimit(),
		}
		settings.FixNetwork = prefs.FixNetworkAllowed()
		if prefs.FixBackend != nil {
			settings.FixBackend = string(*prefs.FixBackend)
		}
		if prefs.FixModel != nil {
			settings.FixModel = *prefs.FixModel
		}
		if prefs.FixEffort != nil {
			settings.FixEffort = *prefs.FixEffort
		}
		if prefs.UnitBackend != nil {
			settings.UnitBackend = string(*prefs.UnitBackend)
		}
		if prefs.UnitModel != nil {
			settings.UnitModel = *prefs.UnitModel
		}
		if prefs.UnitEffort != nil {
			settings.UnitEffort = *prefs.UnitEffort
		}
		if prefs.Decisions.Effort != nil {
			settings.DecisionsEffort = *prefs.Decisions.Effort
		}
		if prefs.Decisions.Backend != nil {
			settings.DecisionsChosenBackend = string(*prefs.Decisions.Backend)
		}
		if prefs.Decisions.Model != nil {
			settings.DecisionsModel = *prefs.Decisions.Model
		}
		settings.DecisionsBackend, settings.DecisionsEffectiveModel, settings.DecisionsModelIgnored = effective.Backend, effective.Model, effective.Ignored
		return json.NewEncoder(cmd.OutOrStdout()).Encode(settings)
	}}
	set := &cobra.Command{Use: "set", Short: "Change the backend, model and reasoning effort of reviews, fixes, unit reviews and data extraction, automatic generation or which pull requests it covers", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		flags := cmd.Flags()
		var backend *config.Backend
		if flags.Changed("backend") {
			v, _ := flags.GetString("backend")
			b, e := config.ParseBackend(v)
			if e != nil {
				return e
			}
			backend = &b
		}
		var decisionsBackend *config.Backend
		if flags.Changed("decisions-backend") {
			if v, _ := flags.GetString("decisions-backend"); strings.TrimSpace(v) != "" {
				b, e := config.ParseBackend(v)
				if e != nil {
					return e
				}
				decisionsBackend = &b
			}
		}
		// The agents of fixes and unit reviews change as PUT /api/automatic
		// changes them: another backend drops the model and effort chosen
		// for the last one, unless they are given too.
		var agents automatic.PreferencesInput
		for _, f := range []struct {
			flag   string
			target **string
		}{{"fix-backend", &agents.FixBackend}, {"fix-model", &agents.FixModel}, {"fix-effort", &agents.FixEffort},
			{"unit-backend", &agents.UnitBackend}, {"unit-model", &agents.UnitModel}, {"unit-effort", &agents.UnitEffort}} {
			if flags.Changed(f.flag) {
				v, _ := flags.GetString(f.flag)
				*f.target = &v
			}
		}
		var pullRequests *string
		if flags.Changed("pull-requests") {
			v, _ := flags.GetString("pull-requests")
			v = strings.ToLower(strings.TrimSpace(v))
			if v == pullRequestsBoth {
				v = ""
			}
			pullRequests = &v
		}
		cfg, e := config.Load(config.Overrides{})
		if e != nil {
			return e
		}
		r, e := open()
		if e != nil {
			return e
		}
		defer func() { _ = r.Close() }()
		var invalid error
		_, e = r.UpdatePreferences(cmd.Context(), func(p repos.Preferences) repos.Preferences {
			next := p
			if backend != nil {
				next.Backend = backend
			}
			if flags.Changed("model") {
				v, _ := flags.GetString("model")
				v = strings.TrimSpace(v)
				next.Model = &v
			}
			if flags.Changed("fix-network") {
				v, _ := flags.GetBool("fix-network")
				next.FixNetwork = &v
			}
			for _, f := range []struct {
				flag   string
				target **string
			}{{"effort", &next.Effort}, {"decisions-effort", &next.Decisions.Effort}} {
				if flags.Changed(f.flag) {
					v, _ := flags.GetString(f.flag)
					if *f.target, invalid = config.ParseEffort(v); invalid != nil {
						return p
					}
				}
			}
			if flags.Changed("automatic") {
				next.Automatic, _ = flags.GetBool("automatic")
			}
			if pullRequests != nil {
				next.PullRequests = *pullRequests
			}
			if flags.Changed("updates") {
				v, _ := flags.GetString("updates")
				if next.Updates = strings.ToLower(strings.TrimSpace(v)); next.Updates == repos.UpdatesAlways {
					next.Updates = ""
				}
			}
			if flags.Changed("max-lines") {
				v, _ := flags.GetInt("max-lines")
				if invalid = next.SetAutomaticLineLimit(v); invalid != nil {
					return p
				}
			}
			if flags.Changed("decisions-backend") {
				next.Decisions.Backend = decisionsBackend
			}
			if flags.Changed("session-scope") {
				next.Decisions.Scope = nil
				if on, _ := flags.GetBool("session-scope"); !on {
					next.Decisions.Scope = new(false)
				}
			}
			if flags.Changed("decisions-model") {
				v, _ := flags.GetString("decisions-model")
				next.Decisions.Model = nil
				if v = strings.TrimSpace(v); v != "" {
					next.Decisions.Model = &v
				}
			}
			if invalid = next.ValidateChange(p); invalid != nil {
				return p
			}
			if agents != (automatic.PreferencesInput{}) {
				if next, invalid = automatic.EditPreferences(next, agents); invalid != nil {
					return p
				}
			}
			if invalid = checkEfforts(flags.Changed, next, cfg); invalid != nil {
				return p
			}
			return next
		})
		if e != nil {
			return e
		}
		if invalid != nil {
			return invalid
		}
		_, e = fmt.Fprintln(cmd.OutOrStdout(), "Saved review settings.")
		return e
	}}
	set.Flags().String("backend", "", "backend for reviews the app generates: "+strings.Join(backendNames(), ", "))
	set.Flags().String("model", "", "model for reviews the app generates (empty uses the backend's default)")
	set.Flags().String("fix-backend", "", "agent that fixes pull requests: claude or codex (empty follows reviews again)")
	set.Flags().String("fix-model", "", "model for fixes (empty uses the fix agent's default)")
	efforts := strings.Join(config.Efforts, ", ") + " (ultra with Codex's delegating models only)"
	set.Flags().String("effort", "", "reasoning effort for reviews: "+efforts+" (empty uses the agent's own)")
	set.Flags().Bool("fix-network", true, "whether the fix agent's commands get network access")
	set.Flags().String("fix-effort", "", "reasoning effort for fixes: "+efforts+" (empty uses the fix agent's own)")
	set.Flags().String("unit-backend", "", "agent of unit reviews, a review unit's or a group's: claude or codex (empty follows reviews again)")
	set.Flags().String("unit-model", "", "model for unit reviews (empty uses the unit agent's default)")
	set.Flags().String("unit-effort", "", "reasoning effort for unit reviews: "+efforts+" (empty uses the unit agent's own)")
	set.Flags().String("decisions-effort", "", "reasoning effort for data extraction: "+efforts+" (empty uses the agent's own)")
	set.Flags().Bool("automatic", true, "generate reviews automatically (--automatic=false turns it off)")
	set.Flags().String("pull-requests", "", "which pull requests get automatic reviews: authored, requested, both, all, or inboxes (those in a saved inbox with automatic reviews on)")
	set.Flags().String("updates", "", "how automatic reviews follow later pushes: always, on_open (review once) or on_change (review again only when the agent finds the push changes the review)")
	set.Flags().Int("max-lines", 0, "largest pull request, in changed lines, reviewed automatically (0 for no limit; the default is 10000)")
	set.Flags().String("decisions-backend", "", "backend for data extraction, the decisions of agent sessions and grouping pull requests into changes: claude or codex (empty follows reviews again)")
	set.Flags().String("decisions-model", "", "model for data extraction (empty uses the backend's default)")
	set.Flags().Bool("session-scope", true, "extract what each agent session set out to do, for review units (--session-scope=false turns it off)")
	root.AddCommand(show, set)
	return root
}

// checkEfforts refuses an effort a flag gives that its agent's model is not
// offered (config.ModelEfforts), as the app's selectors offer them.
func checkEfforts(changed func(flag string) bool, p repos.Preferences, cfg config.Config) error {
	review := p.Resolve(cfg)
	extraction := p.ResolveExtraction(review)
	if p.Decisions.Backend != nil {
		extraction.Backend = *p.Decisions.Backend
	}
	extraction.Model = ""
	if p.Decisions.Model != nil {
		extraction.Model = *p.Decisions.Model
	}
	for _, c := range []struct {
		flag string
		cfg  config.Config
	}{{"effort", review}, {"fix-effort", p.ResolveFix(review)}, {"unit-effort", p.ResolveUnit(review)}, {"decisions-effort", extraction}} {
		if !changed(c.flag) {
			continue
		}
		if err := config.CheckModelEffort(c.cfg.Backend, c.cfg.Model, c.cfg.Effort); err != nil {
			return fmt.Errorf("--%s: %w", c.flag, err)
		}
	}
	return nil
}

func backendNames() []string {
	var names []string
	for _, b := range config.Backends {
		if b.Desktop() {
			names = append(names, string(b))
		}
	}
	return names
}
