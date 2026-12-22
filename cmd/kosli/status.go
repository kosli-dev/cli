package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

const statusShortDesc = `Check the status of a Kosli server.  `

const statusLongDesc = statusShortDesc + `
The status is logged and the command always exits with 0 exit code.  
If you like to assert the Kosli server status, you can use the ^--assert^ flag or the "kosli assert status" command.`

type statusOptions struct {
	assert bool
}

func newStatusCmd(out io.Writer) *cobra.Command {
	o := new(statusOptions)
	cmd := &cobra.Command{
		Use:     "status",
		Aliases: []string{"st"},
		Short:   statusShortDesc,
		Long:    statusLongDesc,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), out)
		},
	}

	cmd.Flags().BoolVar(&o.assert, "assert", false, assertStatusFlag)

	return cmd
}

func (o *statusOptions) run(ctx context.Context, out io.Writer) error {
	url, err := url.JoinPath(global.Host, "ready")
	if err != nil {
		return err
	}
	reqParams := &requests.RequestParams{
		Context: ctx,
		Method:  http.MethodGet,
		URL:     url,
		Token:   global.ApiToken,
	}

	response, err := kosliClient.Do(reqParams)
	if err != nil {
		logger.Debug("failed to check Kosli's readiness: %s", err.Error())
		if o.assert {
			return fmt.Errorf("kosli server %s is unresponsive", global.Host)
		}
		logger.Info("Kosli is Down")
	} else {
		logger.Info("%s", response.Body)
	}
	return nil
}
