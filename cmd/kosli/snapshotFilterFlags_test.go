package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

// Runs the real commands, because a PreRunE assigned after the filter flags are
// added would drop their checks without an error.
func TestSnapshotCommandsRefuseConflictingFilters(t *testing.T) {
	tests := []struct {
		command      string
		args         string
		includeRegex string
		excludeRegex string
	}{
		{command: "azure", includeRegex: "include-regex", excludeRegex: "exclude-regex"},
		{command: "cloud-run", includeRegex: "include-regex", excludeRegex: "exclude-regex"},
		{command: "ecs", includeRegex: "clusters-regex", excludeRegex: "exclude-regex"},
		{command: "ecs", includeRegex: "services-regex", excludeRegex: "exclude-services-regex"},
		{command: "gke", args: "--project p", includeRegex: "namespaces-regex", excludeRegex: "exclude-namespaces-regex"},
		{command: "k8s", includeRegex: "namespaces-regex", excludeRegex: "exclude-namespaces-regex"},
		{command: "lambda", includeRegex: "function-names-regex", excludeRegex: "exclude-regex"},
		{command: "s3", includeRegex: "include-regex", excludeRegex: "exclude-regex"},
	}

	covered := []string{}
	cases := []cmdTestCase{}
	for _, tc := range tests {
		covered = append(covered, tc.command+" --"+tc.excludeRegex)
		cases = append(cases, cmdTestCase{
			wantError: true,
			name:      fmt.Sprintf("snapshot %s refuses --%s with --%s", tc.command, tc.includeRegex, tc.excludeRegex),
			cmd: fmt.Sprintf("snapshot %s env %s --%s a --%s b --org acme --api-token test-token",
				tc.command, tc.args, tc.includeRegex, tc.excludeRegex),
			golden: fmt.Sprintf("Error: only one of --%s, --%s is allowed\n", tc.includeRegex, tc.excludeRegex),
		})
	}
	require.ElementsMatch(t, snapshotExcludeRegexFlags(t), covered, "every snapshot command with a filter needs a case")

	runTestCmd(t, cases)
}

// snapshotExcludeRegexFlags lists the filters of the snapshot commands, each as
// its command and the flag that excludes by pattern.
func snapshotExcludeRegexFlags(t *testing.T) []string {
	t.Helper()
	root, err := newRootCmd(io.Discard, io.Discard, nil)
	require.NoError(t, err)
	snapshot, _, err := root.Find([]string{"snapshot"})
	require.NoError(t, err)

	found := []string{}
	for _, cmd := range snapshot.Commands() {
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			if strings.HasPrefix(flag.Name, "exclude") && strings.HasSuffix(flag.Name, "-regex") {
				found = append(found, cmd.Name()+" --"+flag.Name)
			}
		})
	}
	return found
}

func TestSnapshotECSServiceFlags(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    string
		wantErr string
	}{
		{name: "services by name and by pattern", args: "--services a --services-regex b"},
		{name: "excluded services by name and by pattern", args: "--exclude-services a --exclude-services-regex b"},
		{name: "the deprecated service name with services", args: "--service-name a --services b", wantErr: "only one of --service-name, --services is allowed"},
		{name: "the deprecated service name with a pattern", args: "--service-name a --services-regex b", wantErr: "only one of --service-name, --services-regex is allowed"},
		{name: "the deprecated service name with excluded services", args: "--service-name a --exclude-services b", wantErr: "only one of --service-name, --exclude-services is allowed"},
		{name: "the deprecated service name with an excluded pattern", args: "--service-name a --exclude-services-regex b", wantErr: "only one of --service-name, --exclude-services-regex is allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := newRootCmd(io.Discard, io.Discard, nil)
			require.NoError(t, err)
			global.Org, global.ApiToken = "acme", "test-token"
			ecs, _, err := root.Find([]string{"snapshot", "ecs"})
			require.NoError(t, err)
			require.NoError(t, ecs.ParseFlags(strings.Fields(tc.args)))

			err = ecs.PreRunE(ecs, []string{"env"})
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
