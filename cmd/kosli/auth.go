package main

import (
	"io"

	"github.com/spf13/cobra"
)

const authDesc = `All Kosli auth commands.`

func newAuthCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: authDesc,
		Long:  authDesc,
		// Hidden until short-lived tokens are announced, as its commands are.
		Hidden: true,
	}

	// Add subcommands
	cmd.AddCommand(
		newLoginCmd(out),
		newLogoutCmd(),
		newWhoamiCmd(),
	)

	return cmd
}
