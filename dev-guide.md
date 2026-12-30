[![codecov](https://codecov.io/gh/kosli-dev/cli/branch/main/graph/badge.svg?token=Z4Y53XIOKJ)](https://codecov.io/gh/kosli-dev/cli)
![Static Badge](https://img.shields.io/badge/provenance-blue?style=plastic)

# Kosli Reporter

This CLI is used to record and query software delivery events to [Kosli](www.kosli.com).

## Usage

See the [docs](https://docs.kosli.com/)

## Linting the code

`make lint`

## Building the code (Mac/Linux)

`make build`

Then to run Kosli commands:
`./kosli [COMMAND]`

## Building the code (Windows)

Windows will not allow building using the makefile, so we need to run the commands directly in the terminal.

`set GOFLAGS=""`
`go mod download`
`go mod tidy`
`go vet ./...`
`go build -o kosli.exe -ldflags '-extldflags "-static"' ./cmd/kosli/`

Then to run Kosli commands:
`./kosli.exe [COMMAND]` or `.\kosli.exe [COMMAND]`

## Generating CLI reference docs

To generate docs for all commands into `client_reference/`:
`make docs`

To generate docs for a specific command:
`make docs CMD="attest snyk"`

## Running the tests

To run the tests you need to set the env-var `KOSLI_API_TOKEN_PROD`
to an api-token (with reader rights), for the `kosli` Org on https://app.kosli.com

To run all tests except the too slow ones:
`make test_integration`

To run all the tests"
`make test_integration_full`

To run only the tests in a single test suite, eg TestAttestJunitCommandTestSuite
`make test_integration_single TARGET=TestAttestJunitCommandTestSuite`

CI splits the tests into shards, one job for each, and its `Test` job then checks that every test
ran. When `Test` fails, the failed test's output is in the log of its `Test shard` job. New tests
are put in a shard automatically.

## Releasing

See the [release guide](/release-guide.md) for details on CI/CD pipelines and the release process.
