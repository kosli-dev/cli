package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotReporterFallsBackToTheTypedRouteWhenTheGenericOneIsForbidden(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}
	reporter, _, out := newTestSnapshotReporter(t, server.URL, false)
	collections := 0

	err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", func() (snapshotReports, error) {
		collections++
		return billingReports()
	})

	require.NoError(t, err)
	require.Equal(t, 1, collections)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, "1", fake.recorded[0].body["schema_version"])
	require.Equal(t, "/api/v2/environments/acme/prod/report/ECS", fake.recorded[1].path)
	require.Len(t, fake.recorded[1].body["artifacts"], 2)
	require.Equal(t, "[2] containers were reported to environment prod\n", out.String())
}

func TestSnapshotReporterLogsTheTypedLineWhenTheGenericRouteAccepts(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	reporter, _, out := newTestSnapshotReporter(t, server.URL, false)

	err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", billingReports)

	require.NoError(t, err)
	require.Len(t, fake.recorded, 1)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, "[2] containers were reported to environment prod\n", out.String())
}

func TestSnapshotReporterFallsBackToTheTypedRouteOnAnyErrorAnswer(t *testing.T) {
	for _, status := range []int{
		http.StatusBadRequest,
		http.StatusNotFound,
		http.StatusInternalServerError,
		http.StatusServiceUnavailable,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server, fake := newFakeSnapshotServer(t)
			fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": status}
			reporter, _, _ := newTestSnapshotReporter(t, server.URL, false)

			err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", billingReports)

			require.NoError(t, err)
			require.Len(t, fake.recorded, 2)
			require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
			require.Equal(t, "/api/v2/environments/acme/prod/report/ECS", fake.recorded[1].path)
		})
	}
}

func TestSnapshotReporterDoesNotFallBackWhenTheServerCannotBeReached(t *testing.T) {
	server, _ := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, server.URL, false)
	server.Close()

	err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", billingReports)

	// The error is the last request's, and a typed one's URL ends in /ECS.
	require.ErrorContains(t, err, `/api/v2/environments/acme/prod/report": `)
	require.ErrorContains(t, err, "connection refused")
}

func TestSnapshotReporterPrintsOnlyTheTypedReportInDryRun(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	typedReporter, _, typedOut := newTestSnapshotReporter(t, server.URL, true)
	require.NoError(t, typedReporter.report(context.Background(), "prod", "ECS", twoContainers))
	reporter, _, out := newTestSnapshotReporter(t, server.URL, true)

	err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", billingReports)

	require.NoError(t, err)
	require.Empty(t, fake.recorded)
	require.Contains(t, out.String(), "/api/v2/environments/acme/prod/report/ECS")
	require.Equal(t, typedOut.String(), out.String())
}

func TestSnapshotReporterEnsuresTheEnvironmentBeforeCollectingBothReports(t *testing.T) {
	server, _ := newFakeSnapshotServer(t)
	reporter, ensured, _ := newTestSnapshotReporter(t, server.URL, false)
	var ensuredWhenCollecting []string

	err := reporter.reportGenericOrTyped(context.Background(), "prod", "ECS", func() (snapshotReports, error) {
		ensuredWhenCollecting = append([]string{}, ensured.calls...)
		return billingReports()
	})

	require.NoError(t, err)
	require.Equal(t, []string{"prod/ECS"}, ensuredWhenCollecting)
	require.Equal(t, []string{"prod/ECS"}, ensured.calls)
}

// A command that falls back tries the generic route on every run, so it has no
// flag to ask for it.
func TestSnapshotCommandsThatFallBackHaveNoGenericFlag(t *testing.T) {
	for _, name := range []string{"azure", "cloud-run", "docker", "ecs", "lambda", "path", "paths", "s3"} {
		t.Run(name, func(t *testing.T) {
			root, err := newRootCmd(io.Discard, io.Discard, nil)
			require.NoError(t, err)
			cmd, _, err := root.Find([]string{"snapshot", name})
			require.NoError(t, err)
			require.Equal(t, name, cmd.Name())

			require.Nil(t, cmd.Flags().Lookup("generic"))
		})
	}
}

// runAWSSnapshot runs kosli snapshot, with the args that follow it, against a
// Kosli at host, and returns what it printed.
func runAWSSnapshot(t *testing.T, host string, snapshotArgs ...string) (string, error) {
	t.Helper()
	return runSnapshot(t, host, append(snapshotArgs,
		"--aws-key-id", "key", "--aws-secret-key", "secret", "--aws-region", "eu-west-1")...)
}

// runSnapshot is runAWSSnapshot for a command that takes no AWS credentials.
func runSnapshot(t *testing.T, host string, snapshotArgs ...string) (string, error) {
	t.Helper()
	args := append([]string{"snapshot"}, snapshotArgs...)
	args = append(args, "--host", host, "--org", "acme", "--api-token", "secret")
	var out bytes.Buffer
	cmd, err := newRootCmd(&out, &out, args)
	require.NoError(t, err)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// sendTypedReport sends payload to envName by the typed route alone, at the
// Kosli that global names.
func sendTypedReport(t *testing.T, envName, envType string, payload any) {
	t.Helper()
	require.NoError(t, newGlobalSnapshotReporter(t).report(context.Background(), envName, envType, collected(payload, "")))
}

// sendGenericReport sends payload to envName by the generic route alone, at the
// Kosli that global names, so a server that refuses that route fails the test.
func sendGenericReport(t *testing.T, envName, envType string, payload any) {
	t.Helper()
	require.NoError(t, newGlobalSnapshotReporter(t).reportGeneric(context.Background(), envName, envType, collected(payload, "")))
}

// newGlobalSnapshotReporter is a reporter to the Kosli, and the Organization,
// that global names.
func newGlobalSnapshotReporter(t *testing.T) *snapshotReporter {
	t.Helper()
	reporter, _, _ := newTestSnapshotReporter(t, global.Host, false)
	reporter.org, reporter.token = global.Org, global.ApiToken
	return reporter
}

// genericReportOf is the body of a generic report whose one claim is workload.
func genericReportOf(workload map[string]any) map[string]any {
	return map[string]any{
		"schema_version": "1",
		"scope":          map[string]any{"all": true},
		"claims":         []any{map[string]any{"type": "workload.observed", "workload": workload}},
	}
}

// billingReports is one collection's generic and typed reports.
func billingReports() (snapshotReports, error) {
	generic, _, err := oneWorkload()
	if err != nil {
		return snapshotReports{}, err
	}
	typed, reported, err := twoContainers()
	return snapshotReports{generic: generic, typed: typed, reported: reported}, err
}
