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
func TestSnapshotCommandsCheckTheirFilters(t *testing.T) {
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
		run := func(flags string) string {
			return fmt.Sprintf("snapshot %s env %s %s --org acme --api-token test-token", tc.command, tc.args, flags)
		}
		cases = append(cases, cmdTestCase{
			wantError: true,
			name:      fmt.Sprintf("snapshot %s refuses --%s with --%s", tc.command, tc.includeRegex, tc.excludeRegex),
			cmd:       run(fmt.Sprintf("--%s a --%s b", tc.includeRegex, tc.excludeRegex)),
			golden:    fmt.Sprintf("Error: only one of --%s, --%s is allowed\n", tc.includeRegex, tc.excludeRegex),
		})
		for _, flag := range []string{tc.includeRegex, tc.excludeRegex} {
			cases = append(cases, cmdTestCase{
				wantError: true,
				name:      fmt.Sprintf("snapshot %s names --%s when its pattern is invalid", tc.command, flag),
				cmd:       run(fmt.Sprintf("--%s oops[", flag)),
				golden:    fmt.Sprintf("Error: invalid --%s pattern 'oops[': error parsing regexp: missing closing ]: `[`\n", flag),
			})
		}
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

func TestSnapshotECSServiceFlagsCombine(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{name: "services by name and by pattern", args: "--services a --services-regex b"},
		{name: "excluded services by name and by pattern", args: "--exclude-services a --exclude-services-regex b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := newRootCmd(io.Discard, io.Discard, nil)
			require.NoError(t, err)
			global.Org, global.ApiToken = "acme", "test-token"
			ecs, _, err := root.Find([]string{"snapshot", "ecs"})
			require.NoError(t, err)
			require.NoError(t, ecs.ParseFlags(strings.Fields(tc.args)))

			require.NoError(t, ecs.PreRunE(ecs, []string{"env"}))
		})
	}
}

func TestSnapshotECSRefusesServiceName(t *testing.T) {
	const golden = "Error: --service-name is no longer supported, use --services instead\n"
	runTestCmd(t, []cmdTestCase{
		{
			wantError: true,
			name:      "snapshot ecs refuses --service-name",
			cmd:       "snapshot ecs env --service-name a --org acme --api-token test-token",
			golden:    golden,
		},
		{
			wantError: true,
			name:      "snapshot ecs refuses -s, also beside --services",
			cmd:       "snapshot ecs env -s a --services b --org acme --api-token test-token",
			golden:    golden,
		},
	})
}
