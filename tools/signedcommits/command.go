// Package signedcommits reminds pull request authors to sign their commits.
package signedcommits

import (
	"github.com/spf13/cobra"
)

func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "signedcommits",
		Short: "Check that the commits of a pull request are signed",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Usage()
		},
	}
	cmd.AddCommand(checkCommand())
	return cmd
}
