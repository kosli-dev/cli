package main

import (
	"context"
	"net/http"
	"net/url"

	"github.com/kosli-dev/cli/internal/requests"
)

// reportGeneric reports a version 1 environment report, sent by a snapshot
// command's hidden --generic flag, to the route every environment type
// shares. It prepares the Environment as report does, but leaves report and
// the typed routes untouched.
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
