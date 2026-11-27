// Command scopeeval runs the session scoper over a labelled set of real
// sessions and writes the units it proposes beside the expected ones, as an
// attempt file the prompt evaluation viewer opens (README.md).
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/livesessions"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/sessions/session"
)

// scopeSessions proposes the units of one case's root sessions from their
// scope signals. The session scoper sets it; until then a run shows the
// expected units alone.
var scopeSessions func(ctx context.Context, repository string, sessions []decisionlog.ScopeSignals) ([]reviewgroups.Unit, error)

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
	Signals  []decisionlog.ScopeSignals `json:"signals"`
	Proposed []reviewgroups.Unit        `json:"proposed"`
	Failure  string                     `json:"failure,omitempty"`
}

func main() {
	cases := flag.String("cases", "", "the labelled set (JSON)")
	db := flag.String("db", "", "the app's database, opened read-only (default: this computer's)")
	home := flag.String("home", "", "the home directory holding the agents' sessions (default: yours)")
	out := flag.String("out", "", "the attempt file to write")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *cases, *db, *home, *out); err != nil {
		fmt.Fprintln(os.Stderr, "scopeeval:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, casesPath, dbPath, home, out string) error {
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
	store, err := decisionlog.Open(dbPath, decisionlog.OpenOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	db, err := appdb.Open(dbPath, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	a := attempt{Job: "session_scope", Repository: set.Repository, Prompt: named{"expected only"}, Model: named{"none"}, Repeat: 1}
	if scopeSessions != nil {
		a.Prompt.Name = "session scoper"
	}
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
		if scopeSessions != nil {
			if result.Proposed, err = scopeSessions(ctx, set.Repository, result.Signals); err != nil {
				result.Failure = err.Error()
			}
		}
		if err := v.addCase(result); err != nil {
			return fmt.Errorf("case %s: %w", c.ID, err)
		}
		a.Output = append(a.Output, result)
	}
	a.View = v.view()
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
