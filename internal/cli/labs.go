package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/baum-ai/baum/internal/repos"
)

// newLabsCommand shows and sets the labs that have no switch in the app.
func newLabsCommand() *cobra.Command {
	root := &cobra.Command{Use: "labs", Short: "Show or change hidden experimental features"}
	show := &cobra.Command{Use: "show", Short: "Print the labs as JSON", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		r, e := repos.Open("")
		if e != nil {
			return e
		}
		defer func() { _ = r.Close() }()
		prefs, e := r.Preferences(cmd.Context())
		if e != nil {
			return e
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
			TileReviews bool `json:"tile_reviews"`
			Sync        bool `json:"sync"`
		}{prefs.Labs.TileReviewsOn(), prefs.Labs.SyncOn()})
	}}
	set := &cobra.Command{Use: "set sync on|off", Short: "Turn desktop sync on or off", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if args[0] != "sync" {
			return fmt.Errorf("unknown lab %q: only sync can be set here", args[0])
		}
		var on bool
		switch args[1] {
		case "on":
			on = true
		case "off":
		default:
			return fmt.Errorf("choose on or off, not %q", args[1])
		}
		r, e := repos.Open("")
		if e != nil {
			return e
		}
		defer func() { _ = r.Close() }()
		if _, e = r.UpdatePreferences(cmd.Context(), func(p repos.Preferences) repos.Preferences {
			p.Labs.Sync = &on
			return p
		}); e != nil {
			return e
		}
		_, e = fmt.Fprintf(cmd.OutOrStdout(), "Saved sync %s. Restart a running daemon (baum daemon stop, then baum daemon ensure) for it to apply.\n", args[1])
		return e
	}}
	root.AddCommand(show, set)
	return root
}
