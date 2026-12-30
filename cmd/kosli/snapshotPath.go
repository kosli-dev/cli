package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/spf13/cobra"
)

const snapshotPathShortDesc = `Report a snapshot of a single artifact running in a specific filesystem path to Kosli.  `

// pathsWatchDesc is shared by snapshot path and snapshot paths.
const pathsWatchDesc = `With ^--watch^, the command reports a snapshot once and then again after each change under a watched path.
A burst of changes is one report: it is sent once nothing has changed for the time set by ^--watch-debounce^ (2 seconds by default).
If the changes do not stop, a report is sent anyway once the first of them is ten times that old.

- It runs in the foreground and blocks until it is stopped with Ctrl+C or SIGTERM. It does not start a background process.
- Each invocation is independent. Running the command twice on the same path gives two watchers.
- The watcher does not survive a reboot. To keep it running, run it under a process supervisor such as systemd (see the examples).
- A change to a path that is left out of the fingerprint does not trigger a report. That covers the excluded paths and the paths a ^.kosli_ignore^ file lists.
- A failed report is logged and tried again after the next change, or after a wait that starts at 5 seconds and doubles on each further failure up to 5 minutes. The watcher keeps running.
- If the first report fails, the command exits with an error before it starts watching.
- A path that is, or goes through, a symbolic link is followed when the link is pointed at another target, as some deployments do with a ^current^ link: the new target is reported and from then on watched. The paths are checked for this every second. While a link is missing, the report fails and is tried again.`

const snapshotPathLongDesc = snapshotPathShortDesc + `
You can report a directory or file artifact. For reporting multiple artifacts in one go, use "kosli snapshot paths".
^--path^ is a literal path: glob patterns in it are not expanded.
You can exclude certain paths from the artifact fingerprint using ^--exclude^, which takes literal paths or glob patterns.
The glob pattern syntax supported by ^--exclude^ is documented here: https://pkg.go.dev/path/filepath#Match ,
plus the ability to use recursive globs "**"

` + pathsWatchDesc + `

` + kosliIgnoreDesc

const snapshotPathExample = `
# report one artifact running in a specific path in a filesystem:
kosli snapshot path yourEnvironmentName \
	--path path/to/your/artifact/dir/or/file \
	--name yourArtifactDisplayName \
	--api-token yourAPIToken \
	--org yourOrgName

# report one artifact running in a specific path in a filesystem AND exclude certain path patterns:
kosli snapshot path yourEnvironmentName \
	--path path/to/your/artifact/dir \
	--name yourArtifactDisplayName \
	--exclude **/log,unwanted.txt,path/**/output.txt \
	--api-token yourAPIToken \
	--org yourOrgName

# report one artifact, then report again on every change until interrupted:
kosli snapshot path yourEnvironmentName \
	--path path/to/your/artifact/dir \
	--name yourArtifactDisplayName \
	--watch \
	--api-token yourAPIToken \
	--org yourOrgName

# keep the watcher running with a systemd unit (KOSLI_API_TOKEN and KOSLI_ORG are set in the EnvironmentFile):
[Unit]
Description=Kosli snapshot path watcher
Wants=network-online.target
After=network-online.target

[Service]
EnvironmentFile=/etc/kosli/kosli.env
ExecStart=/usr/local/bin/kosli snapshot path yourEnvironmentName --path /path/to/your/artifact/dir --name yourArtifactDisplayName --watch
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`

type snapshotPathOptions struct {
	path          string
	artifactName  string
	exclude       []string
	watch         bool
	watchDebounce time.Duration
}

func newSnapshotPathCmd(out io.Writer) *cobra.Command {
	o := new(snapshotPathOptions)
	cmd := &cobra.Command{
		Use:     "path ENVIRONMENT-NAME",
		Short:   snapshotPathShortDesc,
		Long:    snapshotPathLongDesc,
		Args:    cobra.ExactArgs(1),
		Example: snapshotPathExample,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVar(&o.path, "path", "", snapshotPathPathFlag)
	cmd.Flags().StringVar(&o.artifactName, "name", "", snapshotPathArtifactNameFlag)
	cmd.Flags().StringSliceVarP(&o.exclude, "exclude", "x", []string{}, snapshotPathExcludeFlag)
	cmd.Flags().BoolVar(&o.watch, "watch", false, pathsWatchFlag)
	cmd.Flags().DurationVar(&o.watchDebounce, "watch-debounce", defaultWatchDebounce, pathsWatchDebounceFlag)
	addDryRunFlag(cmd)

	if err := RequireFlags(cmd, []string{"path", "name"}); err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotPathOptions) run(ctx context.Context, args []string) error {
	return o.runWith(ctx, newSnapshotReporter(), args)
}

// runWith is run through reporter; with --watch it watches until ctx is
// cancelled. It is separate from run so a test can pass a reporter for a fake
// server.
func (o *snapshotPathOptions) runWith(ctx context.Context, reporter *snapshotReporter, args []string) error {
	envName := args[0]
	reporter.newConnectionPerReport = o.watch
	if err := validateWatchDebounce(o.watchDebounce); err != nil {
		return err
	}

	ps := &server.PathsSpec{
		Version: 1,
		Artifacts: map[string]server.ArtifactPathSpec{
			o.artifactName: {
				Path:    o.path,
				Exclude: o.exclude,
			},
		},
	}

	report := pathsReport(ctx, reporter, envName)
	if o.watch {
		return watchPaths(ctx, watchedPaths{spec: ps}, nil, report, defaultWatchTiming(o.watchDebounce))
	}

	return report(ps)
}

// pathsReport is reportArtifacts to envName as a function of the spec alone,
// which a watch calls for each report.
func pathsReport(ctx context.Context, reporter *snapshotReporter, envName string) func(*server.PathsSpec) error {
	return func(ps *server.PathsSpec) error { return reportArtifacts(ctx, reporter, ps, envName) }
}

// reportArtifacts reports the spec's named paths, fingerprinted once, to the
// generic route, or to the typed one if Kosli answers that with an error.
func reportArtifacts(ctx context.Context, reporter *snapshotReporter, ps *server.PathsSpec, envName string) error {
	return reporter.reportGenericOrTyped(ctx, envName, "server", func() (snapshotReports, error) {
		artifacts, err := server.CreatePathsArtifactsData(ps, logger)
		if err != nil {
			return snapshotReports{}, err
		}
		return snapshotReports{
			generic:  envreport.FullReport(pathsWorkloads(ps, artifacts)),
			typed:    &server.ServerEnvRequest{Artifacts: artifacts},
			reported: fmt.Sprintf("[%d] artifacts were reported to environment %s", len(artifacts), envName),
		}, nil
	})
}

// pathsWorkloads is the workloads of the spec's fingerprinted paths, as found
// on this host from the current directory.
func pathsWorkloads(ps *server.PathsSpec, artifacts []*server.ServerData) []envreport.Workload {
	return server.PathsWorkloads(ps, artifacts, os.Hostname, os.Getwd)
}
