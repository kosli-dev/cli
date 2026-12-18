package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	validator "github.com/go-playground/validator/v10"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const snapshotPathsShortDesc = `Report a snapshot of artifacts running in specific filesystem paths to Kosli.  `

const pathSpecFileDesc = `Paths files can be in YAML, JSON or TOML formats.
They specify a list of artifacts to fingerprint. For each artifact, the file specifies a base path to look for the artifact in (^path^)
and (optionally) a list of paths to exclude (^exclude^).  
^path^ is a literal path: glob patterns in it are not expanded.  
^exclude^ entries are relative to the artifact's ^path^ and can be literal paths or glob patterns.  
The glob pattern syntax supported by ^exclude^ is documented here: https://pkg.go.dev/path/filepath#Match ,
plus the ability to use recursive globs "**"

` + kosliIgnoreDesc + `

This is an example YAML paths spec file:
` +
	"```yaml\n" +
	`version: 1
artifacts:
  artifact_name_a:
    path: dir1
    exclude: [subdir1, **/log]` +
	"\n```"

const snapshotPathsLongDesc = snapshotPathsShortDesc + `
You can report directory or file artifacts in one or more filesystem paths. 
Artifacts names and the paths to include and exclude when fingerprinting them can be 
defined in a paths file which can be provided using ^--paths-file^.

` + pathsWatchDesc + `
- The paths file is read once at startup. Restart the command to pick up changes to it.
- A change under any watched path reports all artifacts in the paths file again.
- A failed report stops the watcher of the path that changed. The other watchers keep running, and the command exits without an error once no watcher is left. Use a supervisor that restarts it on any exit.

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
	pathSpecFile string
	watch        bool
	generic      bool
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
			return o.run(args)
		},
	}

	cmd.Flags().StringVar(&o.pathSpecFile, "paths-file", "", pathsSpecFileFlag)
	cmd.Flags().BoolVar(&o.watch, "watch", false, pathsWatchFlag)
	addDryRunFlag(cmd)
	addGenericFlag(cmd, &o.generic)

	if err := RequireFlags(cmd, []string{"paths-file"}); err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotPathsOptions) run(args []string) error {
	if o.generic {
		return o.runGeneric(args)
	}
	envName := args[0]

	// load path spec from file
	ps, err := processPathSpecFile(o.pathSpecFile)
	if err != nil {
		return err
	}

	reporter := newSnapshotReporter()
	err = reportArtifacts(reporter, ps, envName)
	if err != nil {
		return err
	}

	if o.watch {
		var wg sync.WaitGroup
		for _, artifactSpec := range ps.Artifacts {
			wg.Add(1)
			go func(path string) {
				defer wg.Done()
				err := watchPath(reporter, ps, path, envName)
				if err != nil {
					logger.Error("error watching path %s: %v", path, err)
				}
			}(artifactSpec.Path)
		}
		wg.Wait() // Wait for all watchers to complete before exiting
	}

	return nil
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
