package main

import (
	"context"
	"io"

	"github.com/spf13/cobra"
)

const fingerprintShortDesc = `Calculate the SHA256 fingerprint of an artifact.`

const fingerprintDirSynopsis = `When fingerprinting a 'dir' artifact, you can exclude certain paths from fingerprint calculation 
using the ^--exclude^ flag.
Excluded paths are relative to the DIR-PATH and can be literal paths or glob patterns.
With a directory structure like this ^foo/bar/zam/file.txt^ if you are calculating the fingerprint of ^foo/bar^ you need to
exclude ^zam/file.txt^ which is relative to the DIR-PATH.
The supported glob pattern syntax is what is documented here: https://pkg.go.dev/path/filepath#Match , 
plus the ability to use recursive globs "**"

If the directory structure contains a symbolic link to a *file* (for example, a link 'from/this/file' and a target of 'to/another/file') then:
- the name of the link ('from/this/file') *is* included in the fingerprint.
- the name of the link ('from/this/file') *is* subject to ^.kosli_ignore^ entries.
- the name of the target ('to/another/file') is *not* included in the fingerprint.
- the content of target *is* included in the fingerprint, even if the target is outside the root directory being fingerprinted.

If the directory structure contains a symbolic link to a *directory* (for example, a link 'from/this/dir' and a target of 'to/another/dir') then:
- the name of the link ('from/this/dir') *is* included in the fingerprint.
- the name of the link ('from/this/dir') *is* subject to ^.kosli_ignore^ entries.
- the name of the target ('to/another/dir') *is* included in the fingerprint, even if the target is outside the root directory being fingerprinted.
- the name of the target ('to/another/dir') is *not* subject to ^.kosli_ignore^ entries.
- the content of the target is *not* included in the fingerprint.


` + kosliIgnoreDesc

const fingerprintLongDesc = fingerprintShortDesc + `
Requires ^--artifact-type^ flag to be set.
Artifact type can be one of: "file" for files, "dir" for directories, "oci" for container
images in registries or "docker" for local docker images.

Fingerprinting container images can be done using the local docker daemon or the fingerprint can be fetched
from a remote registry.

Note: ^--artifact-type=docker^ reads the image's repo digest via the local Docker daemon, so
the image must have been pushed to or pulled from a registry. A freshly built image (just
^docker build^) does not have a repo digest. For images already in a registry, prefer
^--artifact-type=oci^ to fetch the digest directly from the registry.

` + fingerprintDirSynopsis

const fingerprintExamples = `
# fingerprint a file
kosli fingerprint --artifact-type file file.txt

# fingerprint a dir
kosli fingerprint --artifact-type dir mydir

# fingerprint a dir while excluding paths ` + "`" + `mydir/logs` + "`" + ` and ` + "`" + `mydir/*.exe` + "`" + `
kosli fingerprint --artifact-type dir --exclude logs --exclude *.exe mydir

# fingerprint a dir while excluding all ` + "`" + `.pyc` + "`" + ` files
kosli fingerprint --artifact-type dir  --exclude **/*.pyc mydir

# fingerprint a dir while excluding paths in ` + "`" + `.kosli_ignore` + "`" + ` file
echo bar/file.txt > mydir/.kosli_ignore
kosli fingerprint --artifact-type dir mydir

# fingerprint a locally available docker image (requires docker daemon running)
kosli fingerprint --artifact-type docker nginx:latest

# fingerprint a public image from a remote registry
kosli fingerprint --artifact-type oci nginx:latest

# fingerprint a private image from a remote registry
kosli fingerprint --artifact-type oci private:latest \\
  --registry-username YourUsername \\
  --registry-password YourPassword
`

type fingerprintOptions struct {
	artifactType     string
	registryProvider string
	registryUsername string
	registryPassword string
	excludePaths     []string
}

func newFingerprintCmd(out io.Writer) *cobra.Command {
	o := new(fingerprintOptions)
	cmd := &cobra.Command{
		Use:     "fingerprint {IMAGE-NAME | FILE-PATH | DIR-PATH}",
		Short:   fingerprintShortDesc,
		Long:    fingerprintLongDesc,
		Example: fingerprintExamples,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			return ValidateRegistryFlags(cmd, o)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args, out)
		},
	}

	addFingerprintFlags(cmd, o)
	cmd.Flags().StringSliceVarP(&o.excludePaths, "e", "e", []string{}, excludePathsFlag)
	err := RequireFlags(cmd, []string{"artifact-type"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	err = DeprecateFlags(cmd, map[string]string{
		"e": "use -x instead",
	})

	if err != nil {
		logger.Error("failed to configure deprecated flags: %v", err)
	}

	return cmd
}

func (o *fingerprintOptions) run(ctx context.Context, args []string, out io.Writer) error {
	fingerprint, err := GetSha256Digest(ctx, args[0], o, logger)
	if err != nil {
		return err
	}
	logger.Info("%s", fingerprint)
	return nil
}
