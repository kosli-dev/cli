package main

import (
	"context"
	"errors"

	"github.com/kosli-dev/cli/internal/requests"
)

// snapshotReports are the version 1 payload and the typed payload of one
// collection, and the line to log once Kosli has recorded either.
type snapshotReports struct {
	generic  any
	typed    any
	reported string
}

// reportGenericOrTyped sends the version 1 report, and sends the typed one
// when Kosli answers with an error. Any error will do: one that is not about
// the generic route comes back from the typed route too, and one that is must
// not cost the snapshot. A dry run prints only the typed report, which every
// Organization's Kosli accepts.
func (r *snapshotReporter) reportGenericOrTyped(ctx context.Context, envName, envType string, collect func() (snapshotReports, error)) error {
	if err := r.ensureOnce(ctx, envName, envType); err != nil {
		return err
	}

	reports, err := collect()
	if err != nil {
		return err
	}

	if !r.dryRun {
		err = r.reportGeneric(ctx, envName, envType, collected(reports.generic, reports.reported))
		if !isErrorAnswer(err) {
			return err
		}
	}
	return r.report(ctx, envName, envType, collected(reports.typed, reports.reported))
}

// collected is a collector of a Snapshot that is already gathered.
func collected(payload any, reported string) snapshotCollector {
	return func() (any, string, error) {
		return payload, reported, nil
	}
}

// isErrorAnswer says whether err is an error status Kosli answered with, given
// at once or on the last of several attempts.
func isErrorAnswer(err error) bool {
	var apiErr *requests.APIError
	var gaveUp *requests.GaveUpError
	return errors.As(err, &apiErr) || (errors.As(err, &gaveUp) && gaveUp.Status != 0)
}
