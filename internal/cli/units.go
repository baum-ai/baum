package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// newUnitsCommand lists a repository's review units, for debugging scopers.
func newUnitsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "units <owner/name>", Short: "Print a repository's review units as JSON", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := appdb.Path()
			if err != nil {
				return err
			}
			store, err := reviewgroups.Open(path)
			if err != nil {
				return err
			}
			defer func() { _ = store.Close() }()
			scoper, _ := cmd.Flags().GetString("scoper")
			if scoper != "" {
				scoper = repos.CurrentUnitScoper(scoper)
			}
			if run, _ := cmd.Flags().GetString("run"); run != "" {
				if err := runScoper(cmd.Context(), path, store, run, args[0]); err != nil {
					return err
				}
			}
			// The decision log's pull request states leave out a unit whose
			// pull requests closed unmerged, as the daemon does. Which merged
			// ones have a saved review needs the review index, which reads
			// GitHub, so every merged one counts here (Store.Reviewed).
			decisions, err := decisionlog.Open(path, decisionlog.OpenOptions{})
			if err != nil {
				return err
			}
			defer func() { _ = decisions.Close() }()
			store.Facts = decisions.UnitFacts
			units, err := store.Units(cmd.Context(), args[0], scoper)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(units)
		}}
	cmd.Flags().String("scoper", "", "only the units this scoper made, chosen or not, such as session (default: every scoper's chosen units of two or more open or merged pull requests; unlike the app, a merged one counts without a saved review)")
	cmd.Flags().String("run", "", "first run this scoper (session, issue, project, time_window or feature) through this computer's Linear connection and clones, and save its units, keeping the other scopers' units, then choose among them")
	return cmd
}

// linearLookup is the CLI's Linear connection: the OS credential store's, as
// the daemon's. A credential it rotates is saved there, where the daemon
// reads it again (linear.Provider). Tests replace it.
var linearLookup = func(ctx context.Context) linearConnection {
	return linear.New(ctx, os.Getenv("BAUM_LINEAR_CLIENT_ID"))
}

// linearConnection reads Linear issues and cycles; *linear.Provider is one.
type linearConnection interface {
	linearIssues
	decisionlog.CycleLookup
}

// runScoper runs the session, issue, project, time-window or feature scoper name for
// repository, as the daemon would with it turned on in the repository's
// settings; the other scopers' units stay (decisionlog.UnitScopers.RunScoper).
func runScoper(ctx context.Context, path string, units *reviewgroups.Store, name, repository string) error {
	var runner decisionlog.UnitRunner
	store, err := decisionlog.Open(path, decisionlog.OpenOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	name = repos.CurrentUnitScoper(name)
	switch name {
	case decisionlog.SessionScoperName:
		registry, err := repos.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = registry.Close() }()
		cfg, err := config.Load(config.Overrides{})
		if err != nil {
			return err
		}
		runner = &decisionlog.SessionScoper{Scopes: &decisionlog.Scopes{Store: store, Registry: registry, Config: cfg}, Units: units}
	case decisionlog.IssueScoperName, decisionlog.ProjectScoperName:
		runner = &decisionlog.IssueScoper{Project: name == decisionlog.ProjectScoperName, Store: store, Units: units, Tracker: linearTracker{linearLookup(ctx)}}
	case decisionlog.WindowScoperName:
		registry, err := repos.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = registry.Close() }()
		lookup := linearLookup(ctx)
		runner = &decisionlog.WindowScoper{Store: store, Units: units, Registry: registry, Cycles: lookup, Issues: linearTracker{lookup}, Mainline: decisionlog.LocalMainline(registry)}
	case decisionlog.FeatureScoperName:
		runner = &decisionlog.FeatureScoper{Store: store, Units: units}
	default:
		return fmt.Errorf("--run takes %s, %s, %s, %s or %s", decisionlog.SessionScoperName, decisionlog.IssueScoperName, decisionlog.ProjectScoperName, decisionlog.WindowScoperName, decisionlog.FeatureScoperName)
	}
	scopers := &decisionlog.UnitScopers{Store: store, Units: units, Others: map[string]decisionlog.UnitRunner{name: runner}}
	return scopers.RunScoper(ctx, repository, name)
}
