package main

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type SnapshotPathsTestSuite struct {
	suite.Suite
	defaultKosliArguments string
	envName               string
}

func (suite *SnapshotPathsTestSuite) SetupSuite() {
	suite.envName = "snapshot-paths-env"
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)

	CreateEnv(global.Org, suite.envName, "server", suite.T())
}

func (suite *SnapshotPathsTestSuite) TestSnapshotPathsCmd() {
	tests := []cmdTestCase{
		{
			wantError: true,
			name:      "fails when paths spec file does not exist",
			cmd:       fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/does-not-exist.yml %s %s`, suite.envName, suite.defaultKosliArguments),
			// Anchored at both ends; the only loose part is the absolute path
			// prefix of the search dir, which varies by checkout location.
			goldenRegex: `\AError: failed to parse path spec file \[testdata/paths-files/does-not-exist\.yml\] : Config File "does-not-exist" Not Found in "\[[^"\]]*/cmd/kosli/testdata/paths-files\]"\n\z`,
		},
		{
			wantError: true,
			name:      "fails when paths spec file is invalid (fails to unmarshal)",
			cmd:       fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/invalid-pathsfile.yml %s %s`, suite.envName, suite.defaultKosliArguments),
			// Quoted decode-path name is '' at the root today, but varies across
			// viper/mapstructure versions — match it loosely and pin everything else
			goldenRegex: `\AError: failed to unmarshal path spec file \[testdata/paths-files/invalid-pathsfile\.yml\] : decoding failed due to the following error\(s\):\n\n'[^']*' has invalid keys: foo, versionnn\n\z`,
		},
		{
			wantError: true,
			name:      "fails when paths spec file is invalid (fails to validate)",
			cmd:       fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/invalid-values-pathsfile.yml %s %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: path spec file [testdata/paths-files/invalid-values-pathsfile.yml] is invalid: Key: 'PathsSpec.Version' Error:Field validation for 'Version' failed on the 'oneof' tag\n",
		},
		{
			name:   "can report artifact data with YAML path spec file",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.yml %s %s`, suite.envName, suite.defaultKosliArguments),
			golden: fmt.Sprintf("[1] artifacts were reported to environment %s\n", suite.envName),
		},
		{
			name:   "can report artifact data with JSON path spec file",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.json %s %s`, suite.envName, suite.defaultKosliArguments),
			golden: fmt.Sprintf("[1] artifacts were reported to environment %s\n", suite.envName),
		},
		{
			name:   "can report artifact data with TOML path spec file",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.toml %s %s`, suite.envName, suite.defaultKosliArguments),
			golden: fmt.Sprintf("[1] artifacts were reported to environment %s\n", suite.envName),
		},
	}

	runTestCmd(suite.T(), tests)

}

// The server stores the named path a generic report sends as one artifact named by the spec.
func (suite *SnapshotPathsTestSuite) TestSnapshotPathsGenericCmd() {
	envName := "snapshot-paths-generic-only-env"
	CreateEnv(global.Org, envName, "server", suite.T())

	tests := []cmdTestCase{
		{
			name:   "snapshot paths --generic reports the named path as one workload",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.yml %s %s --generic`, envName, suite.defaultKosliArguments),
			golden: "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			name: "the snapshot holds one artifact, named by the spec",
			cmd:  fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{
				{"artifacts", "length:1"},
				{"artifacts.[0].name", "differ"},
			},
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// The generic report of the named path a typed report has just recorded has the same
// fingerprint, so the server records no second snapshot. --generic never falls back, so
// its success shows that the server takes the generic route.
func (suite *SnapshotPathsTestSuite) TestSnapshotPathsCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-paths-after-typed-env"
	CreateEnv(global.Org, envName, "server", suite.T())
	specFile := "testdata/paths-files/valid-pathsfile.yml"
	paths, err := loadPaths(specFile, failOnUnmatched(specFile))
	suite.Require().NoError(err)
	reportTypedPaths(suite.T(), envName, paths.spec)

	tests := []cmdTestCase{
		{
			name:   "snapshot paths reports the same named path",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.yml %s %s`, envName, suite.defaultKosliArguments),
			golden: "[1] artifacts were reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot paths --generic reports the same named path",
			cmd:    fmt.Sprintf(`snapshot paths --paths-file testdata/paths-files/valid-pathsfile.yml %s %s --generic`, envName, suite.defaultKosliArguments),
			golden: "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestSnapshotPathsTestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotPathsTestSuite))
}
