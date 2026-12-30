package main

import (
	"context"
	"net/http"
	"net/url"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

const genericFlag = "[optional] Report a version 1 environment report, with every workload the command sees, to the route every environment type shares."

// addGenericFlag adds the hidden --generic flag, which a snapshot command with
// no fallback reads to send a version 1 report instead of its typed one.
func addGenericFlag(cmd *cobra.Command, generic *bool) {
	cmd.Flags().BoolVar(generic, "generic", false, genericFlag)
	if err := cmd.Flags().MarkHidden("generic"); err != nil {
		logger.Error("failed to hide the generic flag: %v", err)
	}
}

// reportGeneric reports a version 1 environment report to the route every
// environment type shares, and never to a typed route. It prepares the
// Environment as report does.
func (r *snapshotReporter) reportGeneric(ctx context.Context, envName, envType string, collect snapshotCollector) error {
	if err := r.ensureOnce(ctx, envName, envType); err != nil {
		return err
	}

	endpoint, err := url.JoinPath(r.host, "api/v2/environments", r.org, envName, "report")
	if err != nil {
		return err
	}

	payload, reported, err := collect()
	if err != nil {
		return err
	}

	err = r.send(&requests.RequestParams{
		Context: ctx,
		Method:  http.MethodPut,
		URL:     endpoint,
		Payload: payload,
		DryRun:  r.dryRun,
		Token:   r.token,
	})
	if err == nil && !r.dryRun {
		r.logger.Info("%s", reported)
	}
	return err
}
