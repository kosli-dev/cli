package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type CliUtilsTestSuite struct {
	suite.Suite
}

// All methods that begin with "Test" are run as tests within a
// suite.
func (suite *CliUtilsTestSuite) TestStyle() {
	// every defined ANSI code
	allCodes := []string{
		ansiReset, ansiBold,
		ansiBlack, ansiRed, ansiGreen, ansiYellow, ansiBlue, ansiMagenta, ansiCyan, ansiWhite,
		ansiBrightBlack, ansiBrightRed, ansiBrightGreen, ansiBrightYellow, ansiBrightBlue,
		ansiBrightMagenta, ansiBrightCyan, ansiBrightWhite,
	}

	// A bytes.Buffer is not a terminal, so styling must never be applied,
	// regardless of which/how many codes are passed.
	buf := new(bytes.Buffer)
	require.False(suite.T(), styleEnabled(buf), "a non-*os.File writer is never a terminal")
	for _, code := range allCodes {
		require.Equal(suite.T(), "text", style(buf, "text", code),
			"non-terminal output should never be styled")
	}
	require.Equal(suite.T(), "text", style(buf, "text"), "no codes returns the input unchanged")
	require.Equal(suite.T(), "text", style(buf, "text", ansiBold, ansiYellow),
		"combined codes are still plain on a non-terminal")
}

func (suite *CliUtilsTestSuite) TestWhichCI() {
	for _, t := range []struct {
		name    string
		envVars map[string]string
		want    string
	}{
		{
			name:    "Github actions is detected.",
			envVars: map[string]string{"GITHUB_RUN_NUMBER": "50"},
			want:    github,
		},
		{
			name:    "Bitbucket actions is detected.",
			envVars: map[string]string{"BITBUCKET_BUILD_NUMBER": "50"},
			want:    bitbucket,
		},
		{
			name:    "Teamcity actions is detected.",
			envVars: map[string]string{"TEAMCITY_VERSION": "50"},
			want:    teamcity,
		},
		{
			name:    "No env vars returns unknown",
			envVars: map[string]string{},
			want:    unknown,
		},
	} {
		suite.Run(t.name, func() {
			// WhichCI() uses os.LookupEnv (presence, not value), so these must be
			// unset outright rather than set to "" - clearing them before each case
			// keeps the test deterministic even when the developer's shell has one
			// exported ambiently (e.g. TF_BUILD, from manually simulating Azure
			// Pipelines).
			for _, envVar := range whichCIEnvVars {
				require.NoError(suite.T(), os.Unsetenv(envVar))
			}
			suite.setEnvVars(t.envVars)
			actual := WhichCI()
			// clean up
			suite.unsetEnvVars(t.envVars)
			assert.Equal(suite.T(), t.want, actual, fmt.Sprintf("TestWhichCI: %s , got: %v -- want: %v", t.name, actual, t.want))
		})
	}
}

// whichCIEnvVars lists every env var WhichCI() checks, so tests can clear
// ambient values from the developer's shell before asserting on its result.
var whichCIEnvVars = []string{
	"BITBUCKET_BUILD_NUMBER", "GITHUB_RUN_NUMBER", "TEAMCITY_VERSION",
	"GITLAB_CI", "TF_BUILD", "CIRCLECI", "CODEBUILD_CI", "JENKINS_URL",
}

func (suite *CliUtilsTestSuite) TestDefaultValue() {
	type args struct {
		ci               string
		flag             string
		envVars          map[string]string
		unsetTestsEnvVar bool
	}
	for _, t := range []struct {
		name string
		args args
		want string
	}{
		{
			name: "Lookup an existing default for Github.",
			args: args{
				ci:               github,
				flag:             "git-commit",
				envVars:          map[string]string{"GITHUB_SHA": "some-sha"},
				unsetTestsEnvVar: true,
			},
			want: "some-sha",
		},
		{
			name: "Lookup default org for Github.",
			args: args{
				ci:               github,
				flag:             "org",
				envVars:          map[string]string{"GITHUB_REPOSITORY_OWNER": "cyber-dojo"},
				unsetTestsEnvVar: true,
			},
			want: "cyber-dojo",
		},
		{
			name: "Lookup default repository for Github.",
			args: args{
				ci:               github,
				flag:             "repository",
				envVars:          map[string]string{"GITHUB_REPOSITORY": "cyber-dojo/dashboard"},
				unsetTestsEnvVar: true,
			},
			want: "cyber-dojo/dashboard",
		},
		{
			name: "Lookup an existing default for Bitbucket.",
			args: args{
				ci:   bitbucket,
				flag: "commit-url",
				envVars: map[string]string{
					"BITBUCKET_WORKSPACE": "example_space",
					"BITBUCKET_REPO_SLUG": "example_slug",
					"BITBUCKET_COMMIT":    "example_commit",
				},
				unsetTestsEnvVar: true,
			},
			want: "https://bitbucket.org/example_space/example_slug/commits/example_commit",
		},
		{
			name: "Lookup an existing default for Teamcity.",
			args: args{
				ci:   teamcity,
				flag: "git-commit",
				envVars: map[string]string{
					"BUILD_VCS_NUMBER": "example_commit",
				},
				unsetTestsEnvVar: true,
			},
			want: "example_commit",
		},
		{
			name: "Lookup a non-existing default for Github.",
			args: args{
				ci:               github,
				flag:             "non-existing",
				envVars:          map[string]string{},
				unsetTestsEnvVar: true,
			},
			want: "",
		},
		{
			name: "Lookup a default for unknown ci.",
			args: args{
				ci:               unknown,
				flag:             "non-existing",
				envVars:          map[string]string{},
				unsetTestsEnvVar: true,
			},
			want: "",
		},
		{
			name: "Lookup a default when DOCS env var is set returns empty string.",
			args: args{
				ci:               github,
				flag:             "git-commit",
				envVars:          map[string]string{"DOCS": "True", "GITHUB_SHA": "some-sha"},
				unsetTestsEnvVar: true,
			},
			want: "",
		},
		{
			name: "Lookup a default when KOSLI_TESTS env var is set returns empty string.",
			args: args{
				ci:      github,
				flag:    "git-commit",
				envVars: map[string]string{"KOSLI_TESTS": "True", "GITHUB_SHA": "some-sha"},
			},
			want: "",
		},
		{
			name: "Lookup commit-url for CircleCI with a repo from bitbucket returns correct url (with '/commits/')",
			args: args{
				ci:               circleci,
				flag:             "commit-url",
				unsetTestsEnvVar: true,
				envVars:          map[string]string{"CIRCLE_REPOSITORY_URL": "git@bitbucket.org:kosli-dev/cli-test.git", "CIRCLE_SHA1": "fd54040fc90e7e83f7b152619bfa18917b72c34f"},
			},
			want: "https://bitbucket.org/kosli-dev/cli-test/commits/fd54040fc90e7e83f7b152619bfa18917b72c34f",
		},
		{
			name: "Lookup commit-url for CircleCI with a repo that is not from bitbucket returns correct url (with '/commit/')",
			args: args{
				ci:               circleci,
				flag:             "commit-url",
				unsetTestsEnvVar: true,
				envVars:          map[string]string{"CIRCLE_REPOSITORY_URL": "git@github.com:cyber-dojo/kosli-environment-reporter.git", "CIRCLE_SHA1": "84d80cd07ef86c1a5afbe69af491e5b3836a3f42"},
			},
			want: "https://github.com/cyber-dojo/kosli-environment-reporter/commit/84d80cd07ef86c1a5afbe69af491e5b3836a3f42",
		},
		{
			name: "Lookup commit-url for Jenkins returns a correct url with HTTPS repo URL.",
			args: args{
				ci:   jenkins,
				flag: "commit-url",
				envVars: map[string]string{"GIT_URL": "https://github.com/example/foo.git",
					"GIT_COMMIT": "8eb22db889202e4e23892665dbcc691217f500f8"},
				unsetTestsEnvVar: true,
			},
			want: "https://github.com/example/foo/commit/8eb22db889202e4e23892665dbcc691217f500f8",
		},
		{
			name: "Lookup commit-url for Jenkins returns a correct url with SSH repo URL.",
			args: args{
				ci:   jenkins,
				flag: "commit-url",
				envVars: map[string]string{"GIT_URL": "https://github.com/example/foo.git",
					"GIT_COMMIT": "8eb22db889202e4e23892665dbcc691217f500f8"},
				unsetTestsEnvVar: true,
			},
			want: "https://github.com/example/foo/commit/8eb22db889202e4e23892665dbcc691217f500f8",
		},
		{
			name: "Lookup commit-url for Jenkins returns a correct url when it is bitbucket.",
			args: args{
				ci:   jenkins,
				flag: "commit-url",
				envVars: map[string]string{"GIT_URL": "https://bitbucket.org/example/foo.git",
					"GIT_COMMIT": "8eb22db889202e4e23892665dbcc691217f500f8"},
				unsetTestsEnvVar: true,
			},
			want: "https://bitbucket.org/example/foo/commits/8eb22db889202e4e23892665dbcc691217f500f8",
		},
		{
			name: "Lookup repo-provider for Bitbucket always returns the cloud-specific value (Pipelines is cloud-only).",
			args: args{
				ci:               bitbucket,
				flag:             "repo-provider",
				unsetTestsEnvVar: true,
			},
			want: "bitbucket_cloud",
		},
		{
			name: "Lookup repo-provider for Azure DevOps on dev.azure.com refines to the Services value.",
			args: args{
				ci:   azureDevops,
				flag: "repo-provider",
				// BUILD_REPOSITORY_PROVIDER is explicitly cleared (not just SYSTEM_COLLECTIONURI
				// set) so this is deterministic even if the developer's shell has it exported
				// ambiently, e.g. BUILD_REPOSITORY_PROVIDER=Svn from manual Azure Pipelines testing.
				envVars:          map[string]string{"SYSTEM_COLLECTIONURI": "https://dev.azure.com/MyOrg/", "BUILD_REPOSITORY_PROVIDER": ""},
				unsetTestsEnvVar: true,
			},
			want: "azure_devops_services",
		},
		{
			name: "Lookup repo-provider for Azure DevOps on an on-prem host refines to the Server value.",
			args: args{
				ci:               azureDevops,
				flag:             "repo-provider",
				envVars:          map[string]string{"SYSTEM_COLLECTIONURI": "https://tfs.corp.local/tfs/PRDCollection/", "BUILD_REPOSITORY_PROVIDER": ""},
				unsetTestsEnvVar: true,
			},
			want: "azure_devops_server",
		},
		{
			name: "Lookup repo-provider for Azure DevOps without SYSTEM_COLLECTIONURI falls back to the coarse value.",
			args: args{
				ci:               azureDevops,
				flag:             "repo-provider",
				envVars:          map[string]string{"BUILD_REPOSITORY_PROVIDER": "", "SYSTEM_COLLECTIONURI": ""},
				unsetTestsEnvVar: true,
			},
			want: "azure-devops",
		},
	} {
		suite.Run(t.name, func() {
			value, testMode := os.LookupEnv("KOSLI_TESTS")
			if t.args.unsetTestsEnvVar && testMode {
				err := os.Unsetenv("KOSLI_TESTS")
				require.NoError(suite.T(), err, "should have unset KOSLI_TESTS env var without error")
			}
			suite.setEnvVars(t.args.envVars)
			actual := DefaultValue(t.args.ci, t.args.flag)
			// clean up any env vars we set from the test case
			suite.unsetEnvVars(t.args.envVars)
			// recover KOSLI_TESTS env variable to its original state before the test
			if testMode {
				if err := os.Setenv("KOSLI_TESTS", value); err != nil {
					suite.T().Logf("failed to set KOSLI_TESTS env var: %v", err)
				}
			}
			assert.Equal(suite.T(), t.want, actual, fmt.Sprintf("TestDefaultValue: %s , got: %v -- want: %v", t.name, actual, t.want))
		})
	}
}

func (suite *CliUtilsTestSuite) TestRequireGlobalFlags() {
	type args struct {
		global *GlobalOpts
		fields []string
	}
	for _, t := range []struct {
		name        string
		args        args
		expectError bool
	}{
		{
			name: "Required fields are set.",
			args: args{
				global: &GlobalOpts{
					ApiToken: "secret",
					Org:      "test",
				},
				fields: []string{"ApiToken", "Org"},
			},
			expectError: false,
		},
		{
			name: "Required fields are not set.",
			args: args{
				global: &GlobalOpts{
					Org: "test",
				},
				fields: []string{"ApiToken", "Org"},
			},
			expectError: true,
		},
	} {
		suite.Run(t.name, func() {
			err := RequireGlobalFlags(t.args.global, t.args.fields)
			if t.expectError {
				require.Errorf(suite.T(), err, "TestRequireGlobalFlags: error was expected but got none.")
			} else {
				require.NoErrorf(suite.T(), err, "TestRequireGlobalFlags: got an error but was not expecting one:  %v", err)
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestGetFlagFromVarName() {
	for _, t := range []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "camel case var name is converted to a cmd flag name.",
			input: "ApiToken",
			want:  "--api-token",
		},
		{
			name:  "empty string returns empty string.",
			input: "",
			want:  "",
		},
		{
			name:  "one letter input returns --<letter>.",
			input: "A",
			want:  "--a",
		},
	} {
		suite.Run(t.name, func() {
			actual := GetFlagFromVarName(t.input)
			assert.Equal(suite.T(), t.want, actual, fmt.Sprintf("TestGetFlagFromVarName: %s , got: %v -- want: %v", t.name, actual, t.want))
		})
	}
}

func (suite *CliUtilsTestSuite) TestGetCIDefaultsTemplates() {
	text := GetCIDefaultsTemplates(supportedCIs, []string{"git-commit"})
	require.NotEmpty(suite.T(), text, "TestGetCIDefaultsTemplates: returned string should not be empty")
}

func (suite *CliUtilsTestSuite) TestGetSha256Digest() {
	type args struct {
		fingerprintOptions *fingerprintOptions
		artifactName       string
	}
	for _, t := range []struct {
		name        string
		args        args
		expectError bool
		want        string
	}{
		{
			name: "not supported artifact type returns an error.",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType: "unknown",
				},
				artifactName: "",
			},
			expectError: true,
		},
		{
			name: "non-existing dir returns an error.",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType: "dir",
				},
				artifactName: "non-existing",
			},
			expectError: true,
		},
		{
			name: "non-existing file returns an error.",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType: "file",
				},
				artifactName: "non-existing.txt",
			},
			expectError: true,
		},
		{
			name: "non-existing docker image returns an error.",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType: "docker",
				},
				artifactName: "registry/non-existing",
			},
			expectError: true,
		},
		{
			name: "getting digest from docker registry fails when credentials are invalid",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType:     "docker",
					registryProvider: "dockerhub",
					registryUsername: "user",
					registryPassword: "pass",
				},
				artifactName: "merkely/change",
			},
			expectError: true,
		},
		{
			name: "getting digest from docker registry fails when provider is not supported",
			args: args{
				fingerprintOptions: &fingerprintOptions{
					artifactType:     "docker",
					registryProvider: "unknown",
					registryUsername: "user",
					registryPassword: "pass",
				},
				artifactName: "merkely/change",
			},
			expectError: true,
		},
	} {
		suite.Run(t.name, func() {
			fingerprint, err := GetSha256Digest(context.Background(), t.args.artifactName, t.args.fingerprintOptions,
				log.NewStandardLogger())
			if t.expectError {
				require.Errorf(suite.T(), err, "TestGetSha256Digest: error was expected but got none.")
			} else {
				require.NoErrorf(suite.T(), err, "TestGetSha256Digest: got an error but was not expecting one:  %v", err)
				assert.Equal(suite.T(), t.want, fingerprint, fmt.Sprintf("TestGetSha256Digest: %s , got: %v -- want: %v", t.name, fingerprint, t.want))
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestLoadUserData() {
	type args struct {
		filename string
		content  string
		create   bool
	}
	for _, t := range []struct {
		name        string
		args        args
		expectError bool
	}{
		{
			name: "a valid JSON file with an object.",
			args: args{
				filename: "test1.json",
				content:  "{\"key\": \"value\"}",
				create:   true,
			},
			expectError: false,
		},
		{
			name: "a valid JSON file with a list.",
			args: args{
				filename: "test_list.json",
				content:  "[{\"key\": \"value\"}]",
				create:   true,
			},
			expectError: false,
		},
		{
			name: "a not valid JSON file.",
			args: args{
				filename: "test2.json",
				content:  "No json",
				create:   true,
			},
			expectError: true,
		},
		{
			name: "a non existing file returns an error.",
			args: args{
				filename: "test2.json",
				content:  "No json",
				create:   false,
			},
			expectError: true,
		},
	} {
		suite.Run(t.name, func() {
			tmpDir, err := os.MkdirTemp("", "testDir")
			require.NoError(suite.T(), err, "error creating a temporary test directory")
			defer func() {
				if err := os.RemoveAll(tmpDir); err != nil {
					require.NoError(suite.T(), err, "failed to remove temp dir %s", tmpDir)
				}
			}()

			if t.args.create {
				testFile, err := os.Create(filepath.Join(tmpDir, t.args.filename))
				require.NoErrorf(suite.T(), err, "error creating test file %s", t.args.filename)

				_, err = testFile.Write([]byte(t.args.content))
				require.NoErrorf(suite.T(), err, "error writing content to test file %s", t.args.filename)
			}

			_, err = LoadJsonData(filepath.Join(tmpDir, t.args.filename))
			if t.expectError {
				require.Errorf(suite.T(), err, "TestLoadUserData: error was expected but got none.")
			} else {
				require.NoErrorf(suite.T(), err, "TestLoadUserData: got an error but was not expecting one:  %v", err)
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestLoadJsonDataNumbers() {
	for _, t := range []struct {
		name    string
		content string
		want    string
		wantErr string
	}{
		{
			name:    "an integer beyond 2^53 is sent exactly",
			content: `{"i": 12345678901234567890}`,
			want:    `{"i":12345678901234567890}`,
		},
		{
			name:    "a negative integer beyond 2^53 nested in a list is sent exactly",
			content: `[{"i": [-9007199254740993]}]`,
			want:    `[{"i":[-9007199254740993]}]`,
		},
		{
			name:    "an integer beyond 64 bits is sent exactly",
			content: `{"i": 123456789012345678901234567890}`,
			want:    `{"i":123456789012345678901234567890}`,
		},
		{
			name:    "a whole-number decimal is sent as an integer",
			content: `{"f": 1.0}`,
			want:    `{"f":1}`,
		},
		{
			name:    "an exponent is sent expanded",
			content: `{"e": 1e2}`,
			want:    `{"e":100}`,
		},
		{
			name:    "a decimal is sent with float64 precision",
			content: `{"f": 0.12345678901234567890}`,
			want:    `{"f":0.12345678901234568}`,
		},
		{
			name:    "a decimal keeps its value",
			content: `{"f": -1.50}`,
			want:    `{"f":-1.5}`,
		},
		{
			name:    "a number beyond float64 is an error",
			content: `{"a": [{"f": 1e400}]}`,
			wantErr: "data.json: number 1e400 does not fit in a float64",
		},
	} {
		suite.Run(t.name, func() {
			path := filepath.Join(suite.T().TempDir(), "data.json")
			require.NoError(suite.T(), os.WriteFile(path, []byte(t.content), 0o600))

			data, err := LoadJsonData(path)
			if t.wantErr != "" {
				require.ErrorContains(suite.T(), err, t.wantErr)
				return
			}
			require.NoError(suite.T(), err)

			got, err := json.Marshal(data)
			require.NoError(suite.T(), err)
			require.Equal(suite.T(), t.want, string(got))
		})
	}
}

// No filepath means the caller has nothing to send. Returning nil is what lets
// omitempty keep the key out of the payload, so the CLI behaves like an API
// client that omits the field rather than one that sends an empty object.
func (suite *CliUtilsTestSuite) TestLoadOptionalJsonDataWithNoFilepath() {
	data, err := LoadOptionalJsonData("")

	require.NoError(suite.T(), err)
	require.Nil(suite.T(), data)
}

// A file holding JSON null carries no document to send, so it unmarshals to
// nil and omitempty keeps the key out of the payload. The trail's stored
// user_data is left alone, which is what the API does with an explicit null
// too: the server excludes a None before it looks for the field.
func (suite *CliUtilsTestSuite) TestLoadOptionalJsonDataWithANullDocument() {
	data, err := LoadOptionalJsonData("testdata/user-data-null.json")

	require.NoError(suite.T(), err)
	require.Nil(suite.T(), data)
}

func (suite *CliUtilsTestSuite) TestValidateArtifactArg() {
	for _, t := range []struct {
		name                      string
		args                      []string
		artifactType              string
		inputSha256               string
		alwaysRequireArtifactName bool
		expectError               bool
	}{
		{
			name:         "two args are not allowed",
			args:         []string{"arg1", "arg2"},
			artifactType: "dir",
			expectError:  true,
		},
		{
			name:         "no args are not allowed",
			args:         []string{},
			artifactType: "dir",
			expectError:  true,
		},
		{
			name:         "empty args is not allowed",
			args:         []string{""},
			artifactType: "dir",
			expectError:  true,
		},
		{
			name:        "missing both artifact type and sha is not allowed",
			args:        []string{"arg1"},
			expectError: true,
		},
		{
			name:        "invalid sha256 is not allowed",
			args:        []string{"arg1"},
			inputSha256: "12345",
			expectError: true,
		},
		{
			name:         "happy case with artifact type",
			args:         []string{"arg1"},
			artifactType: "dir",
			expectError:  false,
		},
		{
			name:        "happy case with artifact sha",
			args:        []string{"arg1"},
			inputSha256: "8b4fd747df6882b897aa514af7b40571a7508cc78a8d48ae2c12f9f4bcb1598f",
			expectError: false,
		},
		{
			name:                      "throws an error when sha256 is provided and arg(filename) is not and it is expected",
			args:                      []string{""},
			inputSha256:               "8b4fd747df6882b897aa514af7b40571a7508cc78a8d48ae2c12f9f4bcb1598f",
			expectError:               true,
			alwaysRequireArtifactName: true,
		},
		{
			name:                      "does not throw an error when sha256 is provided and arg(filename) is not and it is NOT expected",
			args:                      []string{""},
			inputSha256:               "8b4fd747df6882b897aa514af7b40571a7508cc78a8d48ae2c12f9f4bcb1598f",
			expectError:               false,
			alwaysRequireArtifactName: false,
		},
		{
			name:                      "arguments with leading space cause a more detailed error message",
			args:                      []string{"/tmp", " "},
			inputSha256:               "8b4fd747df6882b897aa514af7b40571a7508cc78a8d48ae2c12f9f4bcb1598f",
			expectError:               true,
			alwaysRequireArtifactName: true,
		},
	} {
		suite.Run(t.name, func() {
			err := ValidateArtifactArg(t.args, t.artifactType, t.inputSha256, t.alwaysRequireArtifactName)
			if t.expectError {
				require.Errorf(suite.T(), err, "error was expected but got none")
			} else {
				require.NoErrorf(suite.T(), err, "error was NOT expected but got %v", err)
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestValidateRegistryFlags() {
	for _, t := range []struct {
		name        string
		options     *fingerprintOptions
		expectError bool
	}{
		{
			name: "registry flags are valid",
			options: &fingerprintOptions{
				artifactType:     "docker",
				registryUsername: "user",
				registryPassword: "pass",
			},
		},
		{
			name: "non-docker type with registry flags set causes an error",
			options: &fingerprintOptions{
				artifactType:     "file",
				registryUsername: "user",
				registryPassword: "pass",
			},
			expectError: true,
		},
		{
			name: "missing username causes an error",
			options: &fingerprintOptions{
				artifactType:     "docker",
				registryPassword: "pass",
			},
			expectError: true,
		},
		{
			name: "missing password causes an error",
			options: &fingerprintOptions{
				artifactType:     "docker",
				registryUsername: "user",
			},
			expectError: true,
		},
	} {
		suite.Run(t.name, func() {
			err := ValidateRegistryFlags(&cobra.Command{}, t.options)
			if t.expectError {
				require.Errorf(suite.T(), err, "error was expected but got none")
			} else {
				require.NoErrorf(suite.T(), err, "error was NOT expected but got %v", err)
			}
		})
	}
}

// setEnvVars sets env variables
func (suite *CliUtilsTestSuite) setEnvVars(envVars map[string]string) {
	for key, value := range envVars {
		err := os.Setenv(key, value)
		require.NoErrorf(suite.T(), err, "error setting env variable %s", key)
	}
}

// unsetEnvVars unsets env variables
func (suite *CliUtilsTestSuite) unsetEnvVars(envVars map[string]string) {
	for key := range envVars {
		err := os.Unsetenv(key)
		require.NoErrorf(suite.T(), err, "error unsetting env variable %s", key)
	}
}

func (suite *CliUtilsTestSuite) TestMuXRequiredFlags() {
	tests := []struct {
		name       string
		flagNames  []string
		atLeastOne bool
		wantErr    bool
		setFlags   int
	}{
		{
			name:      "you can't set both mutually exclusive flags",
			flagNames: []string{"flag1", "flag2"},
			wantErr:   true,
			setFlags:  2,
		},
		{
			name:       "you can set one of TWO mutually exclusive flags when one is strictly required",
			flagNames:  []string{"flag1", "flag2", "flag3"},
			setFlags:   1,
			atLeastOne: true,
		},
		{
			name:       "it is okay to not set any of TWO mutually exclusive flags when atLeastOne is false",
			flagNames:  []string{"flag1", "flag2"},
			setFlags:   0,
			atLeastOne: false,
		},
		{
			name:      "you can set one of THREE mutually exclusive flags",
			flagNames: []string{"flag1", "flag2", "flag3"},
			setFlags:  1,
		},
		{
			name:      "you can't set all mutually exclusive flags",
			flagNames: []string{"flag1", "flag2", "flag3"},
			wantErr:   true,
			setFlags:  3,
		},
		{
			name:      "you can't set more than one of mutually exclusive flags",
			flagNames: []string{"flag1", "flag2", "flag3"},
			wantErr:   true,
			setFlags:  2,
		},
		{
			name:       "an error is returned when none of the mutually exclusive flags are set",
			flagNames:  []string{"flag1", "flag2"},
			wantErr:    true,
			setFlags:   0,
			atLeastOne: true,
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			cmd := &cobra.Command{}
			var var1, var2, var3 string
			cmd.Flags().StringVar(&var1, "flag1", "", "")
			cmd.Flags().StringVar(&var2, "flag2", "", "")
			cmd.Flags().StringVar(&var3, "flag3", "", "")

			for i := 0; i < t.setFlags; i++ {
				cmd.Flags().Lookup(t.flagNames[i]).Changed = true
			}
			err := MuXRequiredFlags(cmd, t.flagNames, t.atLeastOne)
			if t.wantErr {
				require.Error(suite.T(), err)
			} else {
				require.NoError(suite.T(), err)
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestConditionallyRequiredFlags() {
	tests := []struct {
		name     string
		wantErr  bool
		setFlags []string
	}{
		{
			name:     "okay when required and condition are set",
			setFlags: []string{"required", "condition"},
		},
		{
			name:     "okay when NEITHER required nor condition are set",
			setFlags: []string{},
		},
		{
			name:     "fails when required is NOT set and condition is set",
			setFlags: []string{"condition"},
			wantErr:  true,
		},
		{
			name:     "fails when required is set and condition is NOT set",
			setFlags: []string{"required"},
			wantErr:  true,
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			cmd := &cobra.Command{}
			var var1, var2 string
			cmd.Flags().StringVar(&var1, "required", "", "")
			cmd.Flags().StringVar(&var2, "condition", "", "")

			for _, flagName := range t.setFlags {
				cmd.Flags().Lookup(flagName).Changed = true
			}
			err := ConditionallyRequiredFlags(cmd, "required", "condition")
			if t.wantErr {
				require.Error(suite.T(), err)
			} else {
				require.NoError(suite.T(), err)
			}
		})
	}
}

func (suite *CliUtilsTestSuite) TestFormattedTimestamp() {
	tests := []struct {
		name      string
		timestamp any
		short     bool
		expected  string
		wantErr   bool
	}{
		{
			name:      "can format int64 timestamp",
			timestamp: int64(1679652243),
			short:     true,
			expected:  "Fri, 24 Mar 2023 10:04:03 UTC",
		},
		{
			name:      "can format float64 timestamp",
			timestamp: float64(1679652243),
			short:     true,
			expected:  "Fri, 24 Mar 2023 10:04:03 UTC",
		},
		{
			name:      "can format string timestamp",
			timestamp: "1679652243",
			short:     true,
			expected:  "Fri, 24 Mar 2023 10:04:03 UTC",
		},
		{
			name:      "invalid string format for timestamp fails",
			timestamp: "not-a-timestamp",
			short:     true,
			wantErr:   true,
		},
		{
			name:      "nil value for timestamp returns N/A",
			timestamp: nil,
			short:     true,
			expected:  "N/A",
		},
		{
			name:      "unsupported format returns an error",
			timestamp: true,
			short:     true,
			wantErr:   true,
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			if err := os.Setenv("KOSLI_TESTS_FORMATTED_TIMESTAMP", "True"); err != nil {
				suite.T().Logf("failed to set env var: %v", err)
			}
			defer func() {
				if err := os.Unsetenv("KOSLI_TESTS_FORMATTED_TIMESTAMP"); err != nil {
					suite.T().Logf("failed to unset env var: %v", err)
				}
			}()
			ts, err := formattedTimestamp(t.timestamp, t.short)
			require.True(suite.T(), t.wantErr == (err != nil))
			require.Equal(suite.T(), t.expected, ts)
		})
	}
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestCliUtilsTestSuite(t *testing.T) {
	suite.Run(t, new(CliUtilsTestSuite))
}

func (suite *CliUtilsTestSuite) TestHandleExpressions() {
	tests := []struct {
		name       string
		expression string
		wantName   string
		wantId     int
		wantErr    bool
	}{
		{
			name:       "valid expression without special characters works",
			expression: "hadron",
			wantName:   "hadron",
			wantId:     -1,
		},
		{
			name:       "valid expression with # works",
			expression: "hadron#12",
			wantName:   "hadron",
			wantId:     12,
		},
		{
			name:       "valid expression with ~ works 1",
			expression: "hadron~1",
			wantName:   "hadron",
			wantId:     -2,
		},
		{
			name:       "valid expression with ~ works 2",
			expression: "hadron~2",
			wantName:   "hadron",
			wantId:     -3,
		},
		{
			name:       "invalid expression causes an error",
			expression: "hadron#abc",
			wantErr:    true,
		},
		{
			name:       "missing flow name with # causes an error",
			expression: "#12",
			wantErr:    true,
		},
		{
			name:       "missing flow name with ~ causes an error",
			expression: "~12",
			wantErr:    true,
		},
		{
			name:       "invalid expression containing ~ and # causes an error",
			expression: "hadron#2~12",
			wantErr:    true,
		},
		{
			name:       "invalid expression containing multiple #s causes an error",
			expression: "hadron#2#3",
			wantErr:    true,
		},
		{
			name:       "invalid expression containing multiple ~s causes an error",
			expression: "hadron~2~1",
			wantErr:    true,
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			name, id, err := handleExpressions(t.expression)
			require.True(suite.T(), err != nil == t.wantErr)
			require.Equal(suite.T(), t.wantName, name)
			require.Equal(suite.T(), t.wantId, id)
		})
	}
}

func (suite *CliUtilsTestSuite) TestHandleSnapshotExpressions() {
	tests := []struct {
		name         string
		expression   string
		wantName     string
		wantFragment string
		wantErr      bool
	}{
		{
			name:         "valid expression without special characters works",
			expression:   "hadron",
			wantName:     "hadron",
			wantFragment: "-1",
		},
		{
			name:         "valid expression with # works",
			expression:   "hadron#12",
			wantName:     "hadron",
			wantFragment: "%2312",
		},
		{
			name:         "valid expression with ~ works 1",
			expression:   "hadron~1",
			wantName:     "hadron",
			wantFragment: "~1",
		},
		{
			name:         "valid expression with ~ works 2",
			expression:   "hadron~2",
			wantName:     "hadron",
			wantFragment: "~2",
		},
		{
			name:         "valid expression with @ works",
			expression:   "hadron@{2023-07-04T11:04:02}",
			wantName:     "hadron",
			wantFragment: "@%7B2023-07-04T11:04:02%7D",
		},
		{
			name:         "invalid expression still parsed and sent to server to handle",
			expression:   "hadron#abc",
			wantName:     "hadron",
			wantFragment: "%23abc",
		},
		{
			name:       "missing environment name with # causes an error",
			expression: "#12",
			wantErr:    true,
		},
		{
			name:       "missing environment name with ~ causes an error",
			expression: "~12",
			wantErr:    true,
		},
		{
			name:       "missing environment name with @ causes an error",
			expression: "@12",
			wantErr:    true,
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			name, id, err := handleSnapshotExpressions(t.expression)
			require.True(suite.T(), err != nil == t.wantErr)
			require.Equal(suite.T(), t.wantName, name)
			require.Equal(suite.T(), t.wantFragment, id)
		})
	}
}

func (suite *CliUtilsTestSuite) TestHandleArtifactExpression() {
	tests := []struct {
		name       string
		expression string
		wantName   string
		wantId     string
		wantSep    string
		wantErr    bool
	}{
		{
			name:       "expressions without fingerprint/commit sha are invalid",
			expression: "hadron",
			wantErr:    true,
		},
		{
			name:       "valid expression with @ works",
			expression: "hadron@bd0de77b3b982927eab0bdfcc82ff2cf3dc023e0e6a5375aad7f185baa28bd30",
			wantName:   "hadron",
			wantId:     "bd0de77b3b982927eab0bdfcc82ff2cf3dc023e0e6a5375aad7f185baa28bd30",
			wantSep:    "@",
		},
		{
			name:       "valid expression with : works",
			expression: "hadron:5146ebd",
			wantName:   "hadron",
			wantId:     "5146ebd",
			wantSep:    ":",
		},
		{
			name:       "missing flow name with @ causes an error",
			expression: "@12",
			wantErr:    true,
		},
		{
			name:       "missing flow name with : causes an error",
			expression: ":12",
			wantErr:    true,
		},
		{
			name:       "invalid expression containing @ and : causes an error",
			expression: "hadron@xxx:yyy",
			wantErr:    true,
		},
		{
			name:       "invalid expression containing multiple @s does not cause an error", // fails on the server
			expression: "hadron@xxx@yyy",
			wantName:   "hadron",
			wantId:     "xxx@yyy",
			wantSep:    "@",
		},
		{
			name:       "invalid expression containing multiple :s causes an error", // fails on the server
			expression: "hadron:xxx:yyy",
			wantName:   "hadron",
			wantId:     "xxx:yyy",
			wantSep:    ":",
		},
	}
	for _, t := range tests {
		suite.Run(t.name, func() {
			name, id, sep, err := handleArtifactExpression(t.expression)
			require.True(suite.T(), err != nil == t.wantErr)
			require.Equal(suite.T(), t.wantName, name)
			require.Equal(suite.T(), t.wantId, id)
			require.Equal(suite.T(), t.wantSep, sep)
		})
	}
}

// TestConfirmDeletion covers the confirmation prompt used by the delete
// commands. The critical case is an unanswerable prompt (stdin at EOF with
// nothing typed): it must be an error, not a refusal, so the command exits
// non-zero instead of reporting success without deleting (issue #1056).
func (suite *CliUtilsTestSuite) TestConfirmDeletion() {
	for _, t := range []struct {
		name          string
		input         string
		wantConfirmed bool
		wantErr       bool
	}{
		{
			name:    "EOF with nothing typed is not a refusal but an error",
			input:   "",
			wantErr: true,
		},
		{
			// the two blank-looking inputs below split on whether an answer was
			// submitted at all, not on what it contains
			name:    "blank input ending at EOF was never submitted, so it errors",
			input:   " ",
			wantErr: true,
		},
		{
			name:  "a blank line ending in a newline was submitted, so it refuses",
			input: " \n",
		},
		{
			name:          "an answer without a trailing newline is still honoured",
			input:         "y",
			wantConfirmed: true,
		},
		{
			name:          "y confirms",
			input:         "y\n",
			wantConfirmed: true,
		},
		{
			name:          "yes confirms",
			input:         "yes\n",
			wantConfirmed: true,
		},
		{
			name:          "the answer is case-insensitive",
			input:         "  YES  \n",
			wantConfirmed: true,
		},
		{
			name:  "n refuses",
			input: "n\n",
		},
		{
			name:  "a bare newline refuses",
			input: "\n",
		},
		{
			name:  "anything else refuses",
			input: "maybe\n",
		},
	} {
		suite.Run(t.name, func() {
			infoBuf := new(bytes.Buffer)
			defer restoreLogger(newTestLoggerWithInfo(infoBuf))()

			confirmed, err := confirmDeletion("Are you sure? [y/N] ", strings.NewReader(t.input))

			require.Equal(suite.T(), t.wantErr, err != nil, "unexpected error: %v", err)
			if t.wantErr {
				require.Contains(suite.T(), err.Error(), "--assume-yes",
					"the error must tell the user how to delete non-interactively")
			}
			require.Equal(suite.T(), t.wantConfirmed, confirmed)
			require.Equal(suite.T(), "Are you sure? [y/N] ", infoBuf.String(),
				"the prompt is printed without a trailing newline")
		})
	}
}

// evidenceFixture builds a temp tree under root containing a directory with two
// files plus a standalone file, and returns the directory path and the file path.
func evidenceFixture(t require.TestingT, root string) (dir string, file string) {
	dir = filepath.Join(root, "results")
	require.NoError(t, os.MkdirAll(dir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "junit.xml"), []byte("<testsuite/>"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "coverage.txt"), []byte("100%"), 0644))

	file = filepath.Join(root, "extra.txt")
	require.NoError(t, os.WriteFile(file, []byte("hello"), 0644))

	return dir, file
}

// readTarHeaders opens the gzipped tarball at path and returns every header in it.
func readTarHeaders(t require.TestingT, path string) []*tar.Header {
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	gzr, err := gzip.NewReader(f)
	require.NoError(t, err)
	defer func() { _ = gzr.Close() }()

	headers := []*tar.Header{}
	tr := tar.NewReader(gzr)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		headers = append(headers, header)
	}
	return headers
}

// TestGetPathOfEvidenceFileToUploadMultiplePaths checks that every file under
// every provided path ends up in the tarball that gets uploaded.
func (suite *CliUtilsTestSuite) TestGetPathOfEvidenceFileToUploadMultiplePaths() {
	defer restoreLogger(newTestLoggerWithInfo(new(bytes.Buffer)))()

	root := suite.T().TempDir()
	dir, file := evidenceFixture(suite.T(), root)

	tarPath, cleanupNeeded, err := getPathOfEvidenceFileToUpload([]string{dir, file}, logger)
	require.NoError(suite.T(), err)
	require.True(suite.T(), cleanupNeeded, "a generated tarball must be cleaned up by the caller")
	defer func() { _ = os.RemoveAll(filepath.Dir(tarPath)) }()

	names := []string{}
	for _, header := range readTarHeaders(suite.T(), tarPath) {
		names = append(names, filepath.Base(header.Name))
	}
	require.ElementsMatch(suite.T(), []string{"junit.xml", "coverage.txt", "extra.txt"}, names,
		"the tarball must contain the files from all provided evidence paths")
}

// TestGetPathOfEvidenceFileToUploadDoesNotPreserveOwnership guards against the
// regression in https://github.com/kosli-dev/cli/issues/1075: packaging multiple
// evidence paths used to ask github.com/otiai10/copy to preserve uid/gid, which
// it implements with Lchown. A non-root process cannot chown a file to a foreign
// uid, so `kosli attest` aborted with "operation not permitted" whenever any
// attachment was written by a docker container rather than by the CLI user.
//
// The failure cannot be reproduced head-on: only root can create a
// foreign-owned fixture, and only non-root gets the EPERM. So the assertion is
// inverted - as root, own a fixture file to a foreign uid and require that the
// packaged copy is owned by us, proving no chown to a foreign uid is attempted.
func (suite *CliUtilsTestSuite) TestGetPathOfEvidenceFileToUploadDoesNotPreserveOwnership() {
	if os.Geteuid() != 0 {
		suite.T().Skip("needs root to create a fixture owned by a foreign uid")
	}
	defer restoreLogger(newTestLoggerWithInfo(new(bytes.Buffer)))()

	const foreignUID, foreignGID = 12345, 12345

	root := suite.T().TempDir()
	dir, file := evidenceFixture(suite.T(), root)
	require.NoError(suite.T(), os.Chown(filepath.Join(dir, "junit.xml"), foreignUID, foreignGID),
		"the fixture stands in for evidence written by a docker container")

	tarPath, _, err := getPathOfEvidenceFileToUpload([]string{dir, file}, logger)
	require.NoError(suite.T(), err,
		"evidence owned by another user must still be packaged")
	defer func() { _ = os.RemoveAll(filepath.Dir(tarPath)) }()

	for _, header := range readTarHeaders(suite.T(), tarPath) {
		require.Equal(suite.T(), os.Getuid(), header.Uid,
			"%s must be owned by the packaging user, not by the source file's owner", header.Name)
	}
}

// TestGetPathOfEvidenceFileToUploadNamesTheFailingPath checks that when staging
// an evidence path fails, the error names the path the user actually passed.
// The raw copy error talks about a temp directory the user never created, which
// gives them nothing to act on.
func (suite *CliUtilsTestSuite) TestGetPathOfEvidenceFileToUploadNamesTheFailingPath() {
	defer restoreLogger(newTestLoggerWithInfo(new(bytes.Buffer)))()

	root := suite.T().TempDir()
	_, file := evidenceFixture(suite.T(), root)
	missing := filepath.Join(root, "does-not-exist")

	_, _, err := getPathOfEvidenceFileToUpload([]string{file, missing}, logger)

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), missing,
		"the error must name the evidence path the user provided")
	require.Contains(suite.T(), err.Error(), "failed to package attachment",
		"the error must say which step failed, not just surface a bare syscall error")
	require.ErrorIs(suite.T(), err, os.ErrNotExist,
		"the underlying error must stay wrapped with %w so callers can still inspect it")
}

// restoreLogger swaps the package-level logger for l and returns a function
// that puts the original back.
func restoreLogger(l *log.Logger) func() {
	original := logger
	logger = l
	return func() { logger = original }
}

func Test_prefixEachLine(t *testing.T) {
	tests := []struct {
		name            string
		multilineString string
		prefix          string
		want            string
	}{
		{
			name:            "first line is skipped",
			multilineString: "This a line and no more lines",
			prefix:          "**",
			want:            "This a line and no more lines",
		},
		{
			name:            "prefix is added correctly",
			multilineString: "This a line\nand this is another",
			prefix:          "**",
			want:            "This a line\n**and this is another",
		},
		{
			name:            "empty lines are skipped",
			multilineString: "This a line\n\nand this\n is another",
			prefix:          "**",
			want:            "This a line\n\n**and this\n** is another",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := prefixEachLine(tt.multilineString, tt.prefix); got != tt.want {
				t.Errorf("prefixEachLine() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateSliceValues(t *testing.T) {
	tests := []struct {
		name          string
		values        []string
		allowedValues map[string]struct{}
		wantErr       bool
	}{
		{
			name:          "allowed values do not cause an error",
			values:        []string{"author", "branch"},
			allowedValues: allowedCommitRedactionValues,
		},
		{
			name:          "not allowed values cause an error",
			values:        []string{"author", "foo"},
			allowedValues: allowedCommitRedactionValues,
			wantErr:       true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateSliceValues(tt.values, tt.allowedValues); (err != nil) != tt.wantErr {
				t.Errorf("ValidateSliceValues() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFormattedTimestampTreatsEmptyJSONNumberAsMissing(t *testing.T) {
	got, err := formattedTimestamp(json.Number(""), false)
	require.NoError(t, err)
	require.Equal(t, "N/A", got)

	got, err = formattedTimestamp(json.Number("1452902400.5"), false)
	require.NoError(t, err)
	require.NotEqual(t, "N/A", got)

	_, err = formattedTimestamp(json.Number("not-a-number"), false)
	require.Error(t, err)
}
