package main

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/kosli-dev/cli/internal/testHelpers"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type SnapshotECSTestSuite struct {
	suite.Suite
	defaultKosliArguments string
	envName               string
}

type snapshotECSTestConfig struct {
	requireAuthToBeSet bool
}

func (suite *SnapshotECSTestSuite) SetupTest() {
	suite.envName = "snapshot-ecs-env"
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)

	CreateEnv(global.Org, suite.envName, "ECS", suite.T())
}

func (suite *SnapshotECSTestSuite) TestSnapshotECSCmd() {
	tests := []cmdTestCase{
		{
			wantError: true,
			name:      "snapshot ECS fails if 2 args are provided",
			cmd:       fmt.Sprintf(`snapshot ecs %s xxx --clusters sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: accepts 1 arg(s), received 2\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if no args are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s`, suite.defaultKosliArguments),
			golden:    "Error: accepts 1 arg(s), received 0\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --clusters and --exclude are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --clusters sss --exclude sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --cluster, --clusters, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --clusters-regex and --exclude are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --clusters-regex sss --exclude sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --clusters-regex, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --clusters-regex and --exclude-regex are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --clusters-regex sss --exclude-regex sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --clusters-regex, --exclude-regex is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --clusters and --exclude-regex are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --clusters sss --exclude-regex sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --cluster, --clusters, --exclude-regex is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --services and --exclude-services-regex are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --services sss --exclude-services-regex sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --services, --exclude-services-regex is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --services and --exclude-services are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --services sss --exclude-services sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --services, --exclude-services is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --services-regex and --exclude-services-regex are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --services-regex sss --exclude-services-regex sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --services-regex, --exclude-services-regex is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --services-regex and --exclude-services are set",
			cmd:       fmt.Sprintf(`snapshot ecs %s --services-regex sss --exclude-services sss %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: only one of --services-regex, --exclude-services is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --clusters-regex is an invalid regex",
			cmd:       fmt.Sprintf(`snapshot ecs %s --clusters-regex "[oops" %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: invalid --clusters-regex pattern '[oops': error parsing regexp: missing closing ]: `[oops`\n",
		},
		{
			wantError: true,
			name:      "snapshot ECS fails if --exclude-services-regex is an invalid regex",
			cmd:       fmt.Sprintf(`snapshot ecs %s --exclude-services-regex "[oops" %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: invalid --exclude-services-regex pattern '[oops': error parsing regexp: missing closing ]: `[oops`\n",
		},
		{
			name: "snapshot ECS works if no filtering flags are used",
			cmd:  fmt.Sprintf(`snapshot ecs %s %s`, suite.envName, suite.defaultKosliArguments),
			additionalConfig: snapshotECSTestConfig{
				requireAuthToBeSet: true,
			},
			goldenRegex: "\\[\\d+\\] containers were reported to environment snapshot-ecs-env\n",
		},
		{
			name: "snapshot ECS works with --clusters",
			cmd:  fmt.Sprintf(`snapshot ecs %s %s --clusters merkely`, suite.envName, suite.defaultKosliArguments),
			additionalConfig: snapshotECSTestConfig{
				requireAuthToBeSet: true,
			},
			goldenRegex: "\\[\\d+\\] containers were reported to environment snapshot-ecs-env\n",
		},
		{
			name: "snapshot ECS works with --clusters and --services",
			cmd:  fmt.Sprintf(`snapshot ecs %s %s --clusters merkely --services kosli`, suite.envName, suite.defaultKosliArguments),
			additionalConfig: snapshotECSTestConfig{
				requireAuthToBeSet: true,
			},
			goldenRegex: "\\[\\d+\\] containers were reported to environment snapshot-ecs-env\n",
		},
	}

	for _, t := range tests {
		if t.additionalConfig != nil && t.additionalConfig.(snapshotECSTestConfig).requireAuthToBeSet {
			testHelpers.SkipIfEnvVarUnset(suite.T(), []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"})
		}
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// the --*-regex flags compile their values as Go regexes, so every regex
// pattern shown in the help examples must actually compile
func TestSnapshotECSExampleRegexesAreValid(t *testing.T) {
	patterns := regexp.MustCompile(`--[a-z-]*regex "([^"]*)"`).FindAllStringSubmatch(snapshotECSExample, -1)
	require.NotEmpty(t, patterns, "expected the examples to contain regex patterns")

	for _, p := range patterns {
		_, err := regexp.Compile(p[1])
		require.NoError(t, err, "example regex %q does not compile", p[1])
	}
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestSnapshotECSTestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotECSTestSuite))
}
