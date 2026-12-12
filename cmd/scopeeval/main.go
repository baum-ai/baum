// Command scopeeval runs the session scoper over a labelled set of real
// sessions and writes the units it proposes beside the expected ones, as an
// attempt file the prompt evaluation viewer opens. Its review subcommand
// writes the set's units' reviews beside their members' reviews (README.md).
package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/baum-ai/agentsessions/session"

	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// scopeSessions proposes the units of one case's root sessions: it extracts
// each session's scope, as the app does once the session is idle, then runs
// the session scoper over the database copy, limited to these sessions. A
// session whose scope could not be extracted is in no unit.
func scopeSessions(ctx context.Context, scoper *decisionlog.SessionScoper, repository string, sessions []decisionlog.ScopeSignals) ([]reviewgroups.Unit, error) {
	inCase := map[string]bool{}
	for _, s := range sessions {
		inCase[s.Agent+":"+s.SessionID] = true
		report, err := scoper.Scopes.Extract(ctx, decisionlog.Target{Agent: s.Agent, ID: s.SessionID, Repository: repository})
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			fmt.Fprintf(os.Stderr, "scopeeval: session %s: %s %s: %v\n", s.SessionID, report.Outcome, report.Reason, err)
		}
	}
	scoper.Filter = func(agent, id string) bool { return inCase[agent+":"+id] }
	return scoper.Scope(ctx, repository, nil)
}

// registry turns session scope on for every repository, with the backend's
// default data extraction model unless model is set.
type registry struct{ prefs repos.Preferences }

func (r registry) Preferences(context.Context) (repos.Preferences, error) { return r.prefs, nil }
func (r registry) RepositorySettings(context.Context, string) (repos.Settings, bool, error) {
	return repos.Settings{}, true, nil
}
func (r registry) ResolvePrompts(context.Context, string) (prompt.Overrides, map[prompt.ID]repos.PromptSource, error) {
	return prompt.Overrides{}, nil, nil
}

// attempt is a prompt evaluation job attempt: the viewer opens View in the
// feature log, and Output keeps what each case gave the scoper and got back.
type attempt struct {
	Job        string       `json:"job"`
	Repository string       `json:"repository"`
	Prompt     named        `json:"prompt"`
	Model      named        `json:"model"`
	Repeat     int          `json:"repeat"`
	Output     []caseResult `json:"output"`
	View       *logView     `json:"view"`
}

type named struct {
	Name string `json:"name"`
}

type caseResult struct {
	labelledCase
	Signals []decisionlog.ScopeSignals `json:"signals"`
	// Scopes are the sessions' extracted scopes the scoper read.
	Scopes   []*decisionlog.SessionScope `json:"scopes"`
	Proposed []reviewgroups.Unit         `json:"proposed"`
	Failure  string                      `json:"failure,omitempty"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "review" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := runReview(ctx, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "scopeeval review:", err)
			os.Exit(1)
		}
		return
	}
	cases := flag.String("cases", "", "the labelled set (JSON)")
	db := flag.String("db", "", "the app's database, opened read-only (default: this computer's)")
	home := flag.String("home", "", "the home directory holding the agents' sessions (default: yours)")
	out := flag.String("out", "", "the attempt file to write")
	backend := flag.String("backend", "claude", "the agent that makes the model calls: claude or codex")
	model := flag.String("model", "", "the data extraction model (default: the backend's)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *cases, *db, *home, *out, config.Backend(*backend), *model); err != nil {
		fmt.Fprintln(os.Stderr, "scopeeval:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, casesPath, dbPath, home, out string, backend config.Backend, model string) error {
	if casesPath == "" || out == "" {
		return errors.New("-cases and -out are required")
	}
	set, err := loadSet(casesPath)
	if err != nil {
		return err
	}
	if dbPath == "" {
		if dbPath, err = appdb.Path(); err != nil {
			return err
		}
	}
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return err
		}
	}
	db, err := appdb.Open(dbPath, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	// The scopes and the calls' ledger are written to a private copy; the
	// app's database stays as it was.
	private, err := os.MkdirTemp("", "scopeeval-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(private) }()
	copyPath := filepath.Join(private, "app.sqlite")
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, copyPath); err != nil {
		return fmt.Errorf("copying the database: %w", err)
	}
	if err := os.Chmod(copyPath, 0o600); err != nil {
		return err
	}
	store, err := decisionlog.Open(copyPath, decisionlog.OpenOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	// Scopes and unit replies the app already made would stand for the
	// chosen backend and model, and its ledger would count in the run's
	// spend: every run makes its own.
	scratch, err := appdb.Open(copyPath, false)
	if err != nil {
		return err
	}
	defer func() { _ = scratch.Close() }()
	for _, table := range []string{"session_scope", "session_unit_call", "capture_attempt"} {
		if _, err := scratch.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return err
		}
	}
	prefs := repos.DefaultPreferences()
	if model != "" {
		prefs.Decisions.Model = &model
	}
	scoper := &decisionlog.SessionScoper{Scopes: &decisionlog.Scopes{Store: store, Registry: registry{prefs}, Config: config.Config{Backend: backend}, Home: home}}

	a := attempt{Job: "session_scope", Repository: set.Repository, Prompt: named{decisionlog.UnitPromptVersion}, Model: named{cmp.Or(model, string(backend))}, Repeat: 1}
	v := newViewBuilder(func(number int) (viewPullRequest, error) { return describePull(ctx, db, set.Repository, number) })
	for _, c := range set.Cases {
		result := caseResult{labelledCase: c}
		for _, s := range c.Sessions {
			signals, err := store.ScopeSignals(ctx, s.Agent, s.ID, set.Repository, sessionGraph(home, s))
			if err != nil {
				return fmt.Errorf("case %s, session %s: %w", c.ID, s.ID, err)
			}
			result.Signals = append(result.Signals, signals)
		}
		if result.Proposed, err = scopeSessions(ctx, scoper, set.Repository, result.Signals); err != nil {
			result.Failure = err.Error()
		}
		for _, sig := range result.Signals {
			scope, err := store.SessionScope(ctx, sig.Agent, sig.SessionID)
			if err != nil {
				return err
			}
			result.Scopes = append(result.Scopes, scope)
		}
		if err := v.addCase(result); err != nil {
			return fmt.Errorf("case %s: %w", c.ID, err)
		}
		a.Output = append(a.Output, result)
	}
	a.View = v.view()
	var calls int
	var spent float64
	if err := scratch.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(cost_usd),0) FROM capture_attempt WHERE stage IN (?,?)`,
		decisionlog.StageSessionScope, decisionlog.StageSessionUnit).Scan(&calls, &spent); err == nil {
		fmt.Fprintf(os.Stderr, "scopeeval: %d model calls, $%.4f\n", calls, spent)
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	// The signals hold the sessions' prompts.
	return os.WriteFile(out, append(data, '\n'), 0o600)
}

// sessionGraph is the session's mapped tree with its subagents, or nil when
// its transcript cannot be read, which ScopeSignals reports as missing.
func sessionGraph(home string, s caseSession) *session.Graph {
	loc, err := livesessions.LocateTree(home, "", s.Agent, s.ID, "")
	if err != nil {
		return nil
	}
	graph, err := loc.Graph()
	if err != nil {
		return nil
	}
	return graph
}

func describePull(ctx context.Context, db *sql.DB, repository string, number int) (viewPullRequest, error) {
	var title, state string
	var merged bool
	err := db.QueryRowContext(ctx, `SELECT title, state, merged_at IS NOT NULL FROM pull_request WHERE repository=? AND number=?`,
		repository, number).Scan(&title, &state, &merged)
	if errors.Is(err, sql.ErrNoRows) {
		title, state, err = fmt.Sprintf("#%d (not in the local store)", number), "closed", nil
	}
	return viewPull(number, title, state, merged), err
}
