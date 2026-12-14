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
	}

	// Add subcommands
	cmd.AddCommand(
		newLoginCmd(out),
		newLogoutCmd(),
		newWhoamiCmd(),
	)

	return cmd
}
