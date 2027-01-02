# Releasing

This document describes the CI/CD pipelines and release process for the Kosli CLI.

## CI pipelines overview

### On every push to any branch (`main.yml`)

Runs on every push to every branch:

1. **Test** — lint (golangci-lint), integration tests (full suite), Snyk code and dependency scans
2. **Docker** — builds and pushes `ghcr.io/kosli-dev/cli:<short-sha>` (linux/amd64 only), runs Snyk container scan and smoke test
3. **Kosli trail** — attestations are reported to the `cli` flow (on `main` and tags only)
4. **Slack** — notifies `#ci-failures` on failure (main branch only)

### On push to `main` with Helm chart changes (`helm-chart.yml`)

Triggers when files under `charts/` change on `main`:

1. Lints the Helm chart
2. Generates Helm docs (chart README)
3. Packages and uploads the chart to the S3-hosted Helm repo (`charts.kosli.com`)
4. Opens a PR to merge the generated Helm docs back into `main`

### Every night (`inspector-rescan.yml`)

Rescans the newest released image with Amazon Inspector, on `linux/amd64` and `linux/arm64`:

1. Fails when the release has a Critical or High finding that `.inspector-ignore` does not list
2. **Slack** — notifies `#ci-failures` on failure

A finding on the newest release is fixed by a new release, or accepted in `.inspector-ignore` with a reason and an expiry. A manual run takes a `count` input to rescan more releases. To scan one specific tag and download its reports, run the `Inspector Scan` workflow (`inspector-scan.yml`).

## Release process

### Default: interactive release (AI version and changelog)

Run:

```bash
make release
```

**Prerequisites:** 

 You need:

- **jq**, **curl** installed.
- An Anthropic API key, provided in one of the following ways:
  - **Via 1Password**: The **1Password CLI** (`op`), access to the shared vault, and the **1Password desktop app** linked to the CLI so `op` can read secrets. In the 1Password app: **Settings → Developer → Integrate with 1Password CLI**. See [Turn on the 1Password desktop app integration](https://developer.1password.com/docs/cli/get-started#step-2-turn-on-the-1password-desktop-app-integration).
  - **Via environment variable**: Set `ANTHROPIC_API_KEY` directly in your environment (no 1Password required).

**What happens:**

1. A script uses Claude to suggest the next semver and draft release notes from the **git diff** (no commit messages). It reads the API key from 1Password via `op` using a default secret reference (vault/item/field); you can override with `OP_ANTHROPIC_API_KEY_REF` if your item lives elsewhere.
2. You see the suggested tag and release notes. You can press Enter to open your editor and edit `dist/release_notes.md`, or Enter to skip.
3. You are prompted: **Create tag vX.Y.Z and push? [y/N]**. On **y**, an annotated tag is created with the release notes as the tag body and pushed. The `release.yml` workflow runs on GitHub; it reads the notes from the tag body and passes them to GoReleaser, which puts them at the top of the GitHub Release. On **n**, nothing is pushed.

### Release body layout

The release body has two parts:

1. The notes carried in the tag body — AI-drafted, edited by you, describing user-facing CLI changes.
2. GitHub's **What's Changed** list of merged PRs and the **Full Changelog** compare link, from GoReleaser's `github-native` changelog. Dependency bumps are filtered out by `.github/release.yml`.

A tag with no notes gets part 2 only.

### Fallback: release with an explicit tag

If you don’t want the AI flow (e.g. 1Password/`op` not available or the suggest step failed), run:

```bash
make release tag=v2.x.y
```

This checks the branch is up to date, creates an annotated tag (using `dist/release_notes.md` as the tag body if that file exists, otherwise the version string), and pushes it. No prompt. The release workflow runs as above; if the tag has no notes, the release body is the auto-generated **What's Changed** list alone.

### 1. Pre-build

Extracts the tag version and prepares Kosli trail metadata.

### 2. Kosli init

Creates a trail on the `cli-release` flow with the release version as the trail name.

### 3. Never-alone trail

Verifies the "never alone" policy — ensures commits had peer review.

It reads the `never-alone-data` attestation that each commit's `Main` run sends to the `cli` flow. A commit without one, for example because its run was cancelled early, makes `never-alone-trail` non-compliant, but the release is still published.

- **Before the release:** re-run the commit's `Main` run. GitHub allows this for 30 days after the original run.
- **After the release:** `bin/never_alone/add_pr_to_release.sh -r <release> -c <commit>` adds the missing evidence, one commit at a time. It needs the `kosli` CLI, `jq`, an authenticated `gh`, `KOSLI_ORG=kosli-public` and a `KOSLI_API_TOKEN` that can write to it. It adds nothing for a commit without a pull request, and the script is rarely used, so check the result in Kosli.

### 4. Test

Full test suite (same as the `main` pipeline): lint, integration tests, Snyk code and dependency scans.

### 5. GoReleaser

Builds multi-platform binaries (darwin/linux/windows x amd64/arm64/arm) and creates a GitHub Release with:
- Archive files (`.tar.gz`, `.zip` for Windows)
- Linux packages (`.deb`, `.rpm`)
- Publishes packages to [Gemfury](https://gemfury.com/) (`push.fury.io/kosli/`)

### 6. Binary provenance (per-platform matrix)

For each binary artifact:
- Generates GitHub Sigstore build provenance attestation
- Generates SBOM (both SPDX and CycloneDX formats)
- Reports artifact + SBOM attestations to Kosli

### 7. Docker

Builds and pushes `ghcr.io/kosli-dev/cli:<tag>` (linux/amd64 + linux/arm64):
- GitHub Sigstore build provenance attestation
- SBOM generation and attestation
- Snyk container scan
- Smoke test (verifies the image can connect to Kosli)
- All results attested to Kosli

### 8. Homebrew

Opens a PR to `Homebrew/homebrew-core` to update the `kosli-cli` formula (skipped for pre-releases).

### 9. Docs repo dispatch

Sends a `cli-release` event to `kosli-dev/docs` so the Mintlify docs site can regenerate CLI reference pages.

### 10. Reporter dispatches

Triggers downstream repository workflows to update:
- `kosli-dev/terraform-aws-kosli-reporter` — environment reporter package
- Uploads a new CLI Lambda layer to AWS

### 11. Failure notification

Sends a Slack notification to `#ci-failures` if any job fails.

## Pre-release tags

Tags containing a hyphen (e.g., `v2.12.0-rc1`) are treated as pre-releases:
- The Homebrew formula PR is skipped
- GoReleaser marks the GitHub Release as a pre-release

## Docs hosting

Documentation is maintained in the [kosli-dev/docs](https://github.com/kosli-dev/docs) repo and served via Mintlify. CLI reference pages are regenerated automatically when a `cli-release` dispatch event is received.
