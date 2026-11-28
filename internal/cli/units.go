package cli

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/baum-ai/baum/internal/appdb"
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
			units, err := store.Units(cmd.Context(), args[0], scoper)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(units)
		}}
	cmd.Flags().String("scoper", "", "only the units this scoper made, such as session (default: every scoper's)")
	return cmd
}
