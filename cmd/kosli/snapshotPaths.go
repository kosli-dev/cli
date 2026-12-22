package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	validator "github.com/go-playground/validator/v10"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const snapshotPathsShortDesc = `Report a snapshot of artifacts running in specific filesystem paths to Kosli.  `

const pathSpecFileDesc = `Paths files can be in YAML, JSON or TOML formats.
They specify a list of artifacts to fingerprint. For each artifact, the file specifies a base path to look for the artifact in (^path^)
and (optionally) a list of paths to exclude (^exclude^).  
^path^ is a literal path or a glob pattern.  
^exclude^ entries are relative to the artifact's ^path^ and can be literal paths or glob patterns.  
The glob pattern syntax supported by ^path^ and ^exclude^ is documented here: https://pkg.go.dev/path/filepath#Match ,
plus the ability to use recursive globs "**"

When ^path^ is a glob pattern:
- Each match of a pattern is reported as its own artifact, named after the base name of the match. The entry's name is then only a label.
- ^exclude^ applies to each match.
- Two artifacts with the same name are an error, whether they come from patterns or from entries with a literal path. A pattern whose matches share a base name, such as ^/opt/*/current^, is not supported for that reason.
- A pattern matches a hidden path only when it names the leading dot, as in a shell: ^/opt/apps/*^ does not report ^/opt/apps/.git^, and ^/opt/*/app^ reports nothing inside ^/opt/.cache^. With ^**^, hidden directories are skipped unless the pattern names one. With ^--debug^, each hidden match that is left out is logged.
- A pattern that matches nothing is an error.
- A path that exists exactly as written is used as it is, even if its name contains pattern characters.

` + kosliIgnoreDesc + `

This is an example YAML paths spec file:
` +
	"```yaml\n" +
	`version: 1
artifacts:
  artifact_name_a:
    path: dir1
    exclude: [subdir1, **/log]` +
	"\n```" + `

This paths spec file reports each directory in ^/opt/apps^ as an artifact, such as ^billing^ for ^/opt/apps/billing^:
` +
	"```yaml\n" +
	`version: 1
artifacts:
  apps:
    path: /opt/apps/*
    exclude: [logs]` +
	"\n```"

const snapshotPathsLongDesc = snapshotPathsShortDesc + `
You can report directory or file artifacts in one or more filesystem paths. 
Artifacts names and the paths to include and exclude when fingerprinting them can be 
defined in a paths file which can be provided using ^--paths-file^.

` + pathsWatchDesc + `
- A change to the paths file is picked up without a restart: the file is read again, added artifacts are watched and reported, and removed ones are dropped.
- If the changed paths file is invalid or names a path that does not exist, a warning is logged and the artifacts of the last valid paths file are still reported.
- A change under any watched path reports all artifacts in the paths file again.
- A new match of a glob pattern is reported and watched, and a match that is removed is dropped. For this, the directory the pattern is expanded under (^/opt/apps^ for ^/opt/apps/*^) is watched with everything below it, so keep the fixed part of a pattern as long as possible.
- While watching, a pattern that matches nothing is a warning: the match is reported once it appears. The directory the pattern is expanded under has to exist. If that directory is removed while watching, new matches are not noticed after it is created again: save the paths file again or restart the command. Two artifacts with the same name are a warning too, and the artifacts found before are still reported.

` + pathSpecFileDesc

const snapshotPathsExample = `
# report one or more artifacts running in a filesystem using a path spec file:
kosli snapshot paths yourEnvironmentName \
	--paths-file path/to/your/paths/file \
	--api-token yourAPIToken \
	--org yourOrgName

# report the artifacts, then report again on every change until interrupted:
kosli snapshot paths yourEnvironmentName \
	--paths-file path/to/your/paths/file \
	--watch \
	--api-token yourAPIToken \
	--org yourOrgName

# keep the watcher running with a systemd unit (KOSLI_API_TOKEN and KOSLI_ORG are set in the EnvironmentFile):
[Unit]
Description=Kosli snapshot paths watcher
Wants=network-online.target
After=network-online.target

[Service]
EnvironmentFile=/etc/kosli/kosli.env
ExecStart=/usr/local/bin/kosli snapshot paths yourEnvironmentName --paths-file /etc/kosli/paths.yml --watch
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`

type snapshotPathsOptions struct {
	pathSpecFile  string
	watch         bool
	watchDebounce time.Duration
	generic       bool
}

func newSnapshotPathsCmd(out io.Writer) *cobra.Command {
	o := new(snapshotPathsOptions)
	cmd := &cobra.Command{
		Use:     "paths ENVIRONMENT-NAME",
		Short:   snapshotPathsShortDesc,
		Long:    snapshotPathsLongDesc,
		Args:    cobra.ExactArgs(1),
		Example: snapshotPathsExample,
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

	cmd.Flags().StringVar(&o.pathSpecFile, "paths-file", "", pathsSpecFileFlag)
	cmd.Flags().BoolVar(&o.watch, "watch", false, pathsWatchFlag)
	cmd.Flags().DurationVar(&o.watchDebounce, "watch-debounce", defaultWatchDebounce, pathsWatchDebounceFlag)
	addDryRunFlag(cmd)
	addGenericFlag(cmd, &o.generic)

	if err := RequireFlags(cmd, []string{"paths-file"}); err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotPathsOptions) run(ctx context.Context, args []string) error {
	return o.runUntil(ctx, newSnapshotReporter(), args, interrupted)
}

// runUntil is run through reporter; with --watch it watches until the channel
// stopWhen makes is closed. It is separate from run so a test can pass a
// reporter for a fake server and a stop channel it controls.
// stopWhen is called only when watching, as listening for Ctrl+C turns off its
// default exit.
func (o *snapshotPathsOptions) runUntil(ctx context.Context, reporter *snapshotReporter, args []string, stopWhen func() <-chan struct{}) error {
	envName := args[0]
	reporter.newConnectionPerReport = o.watch
	if err := validateWatchDebounce(o.watchDebounce); err != nil {
		return err
	}

	unmatched := failOnUnmatched(o.pathSpecFile)
	if o.watch {
		unmatched = warnOnNewlyUnmatched(o.pathSpecFile)
	}
	paths, err := loadPaths(o.pathSpecFile, unmatched)
	if err != nil {
		return err
	}

	report := pathsReport(ctx, reporter, envName, o.generic)
	if o.watch {
		source := &pathsSource{specFile: o.pathSpecFile, load: func() (watchedPaths, error) { return loadPaths(o.pathSpecFile, unmatched) }}
		return watchPaths(paths, source, stopWhen(), report, defaultWatchTiming(o.watchDebounce))
	}

	return report(paths.spec)
}

// failOnUnmatched makes a pattern that matches nothing an error, as a mistyped
// one would otherwise report that nothing is running.
func failOnUnmatched(pathsSpecFile string) func([]string) error {
	return func(patterns []string) error {
		if len(patterns) == 0 {
			return nil
		}
		return fmt.Errorf("no matches found for path %s in path spec file [%s]", patterns[0], pathsSpecFile)
	}
}

// warnOnNewlyUnmatched makes a pattern that matches nothing a warning, for a
// watch, which reports the match once it appears. The paths are loaded again
// after every change near a pattern, so a pattern is warned about when it
// stops matching, not at every load.
func warnOnNewlyUnmatched(pathsSpecFile string) func([]string) error {
	seen := &unmatchedPatterns{}
	return func(patterns []string) error {
		for _, pattern := range seen.newIn(patterns) {
			logger.Warn("no matches found for path %s in path spec file [%s]", pattern, pathsSpecFile)
		}
		return nil
	}
}

// unmatchedPatterns is the patterns that matched nothing at the last load.
type unmatchedPatterns struct {
	last []string
}

// newIn returns the patterns of now that were not unmatched at the last load.
func (u *unmatchedPatterns) newIn(now []string) []string {
	added := []string{}
	for _, pattern := range now {
		if !slices.Contains(u.last, pattern) {
			added = append(added, pattern)
		}
	}
	u.last = slices.Clone(now)
	return added
}

// loadPaths reads a paths file and expands the glob patterns in it. unmatched
// is given the patterns that matched nothing, and an error from it fails the
// load.
func loadPaths(pathsSpecFile string, unmatched func(patterns []string) error) (watchedPaths, error) {
	ps, err := processPathSpecFile(pathsSpecFile)
	if err != nil {
		return watchedPaths{}, err
	}
	expansion, err := ps.Expand()
	if err != nil {
		return watchedPaths{}, fmt.Errorf("path spec file [%s] is invalid: %v", pathsSpecFile, err)
	}
	for _, path := range expansion.SkippedHidden {
		logger.Debug("not reporting %s: it is hidden, and the pattern that matches it in path spec file [%s] does not name the leading dot", path, pathsSpecFile)
	}
	if err := unmatched(expansion.Unmatched); err != nil {
		return watchedPaths{}, err
	}
	return watchedPaths{spec: expansion.Spec, globDirs: expansion.GlobDirs}, nil
}

func processPathSpecFile(pathsSpecFile string) (*server.PathsSpec, error) {
	var ps *server.PathsSpec
	v := viper.New()
	dir, file := filepath.Split(pathsSpecFile)
	file = strings.TrimSuffix(file, filepath.Ext(file))

	// Set the base name of the pathspec file, without the file extension.
	v.SetConfigName(file)

	// Set the dir path where viper should look for the
	// pathspec file. By default, we are looking in the current working directory.
	if dir == "" {
		dir = "."
	}
	v.AddConfigPath(dir)

	if err := v.ReadInConfig(); err != nil {
		return ps, fmt.Errorf("failed to parse path spec file [%s] : %v", pathsSpecFile, err)
	}

	if err := v.UnmarshalExact(&ps); err != nil {
		return ps, fmt.Errorf("failed to unmarshal path spec file [%s] : %v", pathsSpecFile, err)
	}

	validate := validator.New(validator.WithRequiredStructEnabled())
	if err := validate.Struct(ps); err != nil {
		return ps, fmt.Errorf("path spec file [%s] is invalid: %v", pathsSpecFile, err)
	}

	return ps, nil
}
