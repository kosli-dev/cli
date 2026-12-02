# NPM Packaging

This directory contains the npm package structure for distributing the Kosli CLI via npm, following the same pattern used by [esbuild](https://github.com/evanw/esbuild).

## Structure

```text
npm/
├── wrapper/              # @kosli/cli — the package users install
│   ├── bin/kosli         # JS shim that detects the platform and runs the binary
│   ├── install.js        # postinstall script that validates the binary
│   └── package.json      # declares optionalDependencies for all platforms
├── cli-darwin-arm64/     # @kosli/cli-darwin-arm64
│   ├── bin/kosli         # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
├── cli-darwin-x64/       # @kosli/cli-darwin-x64
│   ├── bin/kosli         # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
├── cli-linux-arm/        # @kosli/cli-linux-arm
│   ├── bin/kosli         # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
├── cli-linux-arm64/      # @kosli/cli-linux-arm64
│   ├── bin/kosli         # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
├── cli-linux-x64/        # @kosli/cli-linux-x64
│   ├── bin/kosli         # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
├── cli-win32-arm64/      # @kosli/cli-win32-arm64
│   ├── bin/kosli.exe     # the native binary — see below
│   └── package.json      # declares os/cpu fields for platform filtering
└── cli-win32-x64/        # @kosli/cli-win32-x64
    ├── bin/kosli.exe     # the native binary — see below
    └── package.json      # declares os/cpu fields for platform filtering
```

## How it works

Users install a single package:

```sh
npm install @kosli/cli
```

or if using in continuous integration you can install globally:

```sh
npm install -g @kosli/cli
```

npm resolves the `optionalDependencies` declared in the wrapper's `package.json` and installs only the platform-specific package that matches the current OS and CPU architecture — all non-matching packages are silently skipped. The wrapper's `bin/kosli` JS shim then locates the binary inside the installed platform package and executes it.

> **`npx` is not supported.** `npx @kosli/cli` does not install optional dependencies, so the platform binary is never fetched and the command fails. Always install the package before running it.

## The `bin/` directories are populated by goreleaser

The platform package `bin/` directories are **not committed to git**. They are populated automatically during the release process by a post-build hook in [`.goreleaser.yml`](../.goreleaser.yml):

```yaml
hooks:
  post:
    - cmd: >-
        bash -c '
        ARCH="{{ .Arch }}";
        if [ "$ARCH" = "s390x" ]; then exit 0; fi;
        OS="{{ .Os }}";
        [ "$OS" = "windows" ] && OS="win32";
        [ "$ARCH" = "amd64" ] && ARCH="x64";
        EXT="";
        [ "{{ .Os }}" = "windows" ] && EXT=".exe";
        mkdir -p npm/cli-${OS}-${ARCH}/bin &&
        cp "{{ .Path }}" npm/cli-${OS}-${ARCH}/bin/kosli${EXT} &&
        chmod +x npm/cli-${OS}-${ARCH}/bin/kosli${EXT}'
```

This hook runs once per build target immediately after goreleaser compiles the binary. It applies the following naming conventions:

| goreleaser | npm package dir |
|------------|-----------------|
| `linux`    | `linux`         |
| `darwin`   | `darwin`        |
| `windows`  | `win32`         |
| `amd64`    | `x64`           |
| `arm64`    | `arm64`         |
| `arm`      | `arm`           |

Windows binaries are copied as `kosli.exe`; all others as `kosli`. The `windows/arm` combination is excluded from builds, and `s390x` binaries are built but have no npm package.

The `before` hooks in `.goreleaser.yml` clean up stale artifacts before each build run:

```yaml
before:
  hooks:
    - rm -rf npm/cli-*/bin
    - find npm -name "*.tgz" -delete
```

## Publishing

Packages are published to the [npm public registry](https://registry.npmjs.org). Platform packages must be published before the wrapper, since the wrapper's `optionalDependencies` references them by version. After a goreleaser build has populated the `bin/` directories:

```sh
# Publish platform packages first
(cd npm/cli-linux-x64    && npm publish)
(cd npm/cli-linux-arm64  && npm publish)
(cd npm/cli-linux-arm    && npm publish)
(cd npm/cli-darwin-x64   && npm publish)
(cd npm/cli-darwin-arm64 && npm publish)
(cd npm/cli-win32-x64    && npm publish)
(cd npm/cli-win32-arm64  && npm publish)

# Then publish the wrapper
(cd npm/wrapper && npm publish)
```

The package publishing expects the package is configured for [Trusted publishing](https://docs.npmjs.com/trusted-publishers) - so if more platforms are added you must configure the new packages accordingly.

## Automated Publishing with npm-publish.sh

The `scripts/npm-publish.sh` script automates the npm packaging and publishing process. It injects the version into all `package.json` files, packs each package into a `.tgz`, and optionally publishes them.

### Usage

```bash
scripts/npm-publish.sh <version> [--dry-run]
```

### Arguments

- `<version>`: Required. A SemVer string — either `X.Y.Z` (stable) or `X.Y.Z-TAG` (pre-release).
- `--dry-run` (optional second argument): Pack packages but skip publishing.

### Behavior

1. Injects `<version>` into the `version` field of all `package.json` files.
2. Updates the `optionalDependencies` version references in `npm/wrapper/package.json` to match.
3. Runs `npm pack` on each platform package, then on the wrapper.
4. Unless `--dry-run` is set, runs `npm publish --tag <tag>` on each package.

The dist-tag is determined by the version format:

| Version format | npm dist-tag |
|----------------|--------------|
| `X.Y.Z`        | `latest`     |
| `X.Y.Z-*`      | `snapshot`   |

### Integration with the release workflow

The `goreleaser` job in [`.github/workflows/release.yml`](../.github/workflows/release.yml) runs this script in a step right after GoReleaser, once all platform binaries have been built and copied into the `bin/` directories:

```yaml
- name: Pack and publish npm packages
  run: bash scripts/npm-publish.sh "${GITHUB_REF_NAME#v}"
```

The step runs in the same job as GoReleaser, so it inherits the `id-token: write` permission needed for trusted publishing and `--provenance`.

To check the packaging locally without publishing, `make build_release` runs the script with `--dry-run` after a local GoReleaser build.

## Versioning

All packages share the same version number. When releasing, `npm-publish.sh` updates it automatically in all eight `package.json` files — the seven platform packages and the wrapper — as well as the `optionalDependencies` version pins in `npm/wrapper/package.json`. There is no need to edit these files manually.
