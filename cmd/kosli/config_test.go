package main

import (
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/kosli-dev/cli/internal/security"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	keyring "github.com/zalando/go-keyring"
)

// MockConfigGetter is a mock implementation of the ConfigGetter interface
type MockConfigGetter struct {
	mock.Mock
}

// defaultConfigFilePath is a method that satisfies the ConfigGetter interface
func (m *MockConfigGetter) defaultConfigFilePath() string {
	args := m.Called()
	return args.String(0)
}

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type ConfigCommandTestSuite struct {
	suite.Suite
	tmpConfigFilePath string
}

func (suite *ConfigCommandTestSuite) SetupTest() {
	dir, err := os.MkdirTemp("", "tmp-config-file")
	require.NoError(suite.T(), err)
	suite.tmpConfigFilePath = filepath.Join(dir, defaultConfigFilename)
}

func (suite *ConfigCommandTestSuite) TearDownTest() {
	err := os.RemoveAll(suite.tmpConfigFilePath)
	require.NoError(suite.T(), err)
	defaultConfigFilePathFunc = (&RealConfigGetter{}).defaultConfigFilePath
	global = new(GlobalOpts)
}

func (suite *ConfigCommandTestSuite) TestConfigCmd() {
	// Create a new instance of the mock
	mockConfigGetter := new(MockConfigGetter)
	// Set up expectations
	mockConfigGetter.Mock.On("defaultConfigFilePath").Return(suite.tmpConfigFilePath)
	// Replace the original function with the mock
	defaultConfigFilePathFunc = mockConfigGetter.defaultConfigFilePath

	// mock keyring credentials store
	keyring.MockInit()

	tests := []cmdTestCase{
		{
			name:   "can configure org",
			cmd:    "config --org foo",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
		{
			name:   "can configure host",
			cmd:    "config --host https://foo.com",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
		{
			name:   "can configure max api retries",
			cmd:    "config --max-api-retries 1",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
		{
			name:   "can configure api token",
			cmd:    "config --api-token top-secret",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
		{
			name:   "can configure a non-global flag",
			cmd:    "config --set flow=bar",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
		{
			name:   "can unset a configured flag",
			cmd:    "config --unset flow",
			golden: fmt.Sprintf("default config file [%s] updated successfully.\n", defaultConfigFilePathFunc()),
		},
	}

	runTestCmd(suite.T(), tests)
}

// rawEncryptionKey is a key as the CLI stored it before it stored text: bytes
// that are not valid UTF-8 and are valid UTF-16LE.
var rawEncryptionKey = strings.Repeat("\x80\x81\xe9\x00", 8)

// readAsUTF16 is what go-keyring 0.2.9 returns on Windows for a credential
// it takes for UTF-16LE text.
func readAsUTF16(blob string) string {
	units := make([]uint16, len(blob)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16([]byte(blob[2*i:]))
	}
	return string(utf16.Decode(units))
}

func (suite *ConfigCommandTestSuite) useTmpConfigFile() {
	mockConfigGetter := new(MockConfigGetter)
	mockConfigGetter.Mock.On("defaultConfigFilePath").Return(suite.tmpConfigFilePath)
	defaultConfigFilePathFunc = mockConfigGetter.defaultConfigFilePath
	keyring.MockInit()
}

func (suite *ConfigCommandTestSuite) storedKey() string {
	key, err := security.GetSecretFromCredentialsStore(credentialsStoreKeySecretName)
	require.NoError(suite.T(), err)
	return key
}

func (suite *ConfigCommandTestSuite) storeKey(key string) {
	require.NoError(suite.T(), security.SetSecretInCredentialsStore(credentialsStoreKeySecretName, key))
}

func (suite *ConfigCommandTestSuite) configureToken(token string) {
	_, output, _, _, err := executeCommandC("config --api-token " + token)
	require.NoError(suite.T(), err, output)
}

// tokenSent is the Authorization header a command sends when its API token
// comes from the config file.
func (suite *ConfigCommandTestSuite) tokenSent() string {
	host := newFakeKosliHost(suite.T(), http.StatusOK)
	_, _, _, _, _ = executeCommandC("list environments --org foo --max-api-retries 0 --host " + host.url)
	require.Len(suite.T(), host.tokens, 1)
	return host.tokens[0]
}

func (suite *ConfigCommandTestSuite) TestConfigStoresNewEncryptionKeyAsText() {
	suite.useTmpConfigFile()

	suite.configureToken("top-secret")

	require.True(suite.T(), strings.HasPrefix(suite.storedKey(), "kosli-aes256:"))
	require.Equal(suite.T(), "Bearer top-secret", suite.tokenSent())
}

func (suite *ConfigCommandTestSuite) TestConfigKeepsRawEncryptionKey() {
	suite.useTmpConfigFile()
	suite.storeKey(rawEncryptionKey)

	suite.configureToken("top-secret")

	require.Equal(suite.T(), rawEncryptionKey, suite.storedKey())
	require.Equal(suite.T(), "Bearer top-secret", suite.tokenSent())
}

func (suite *ConfigCommandTestSuite) TestRawEncryptionKeyReadAsUTF16() {
	suite.useTmpConfigFile()
	suite.storeKey(rawEncryptionKey)
	suite.configureToken("top-secret")
	suite.storeKey(readAsUTF16(rawEncryptionKey))

	require.Equal(suite.T(), "Bearer top-secret", suite.tokenSent())

	suite.configureToken("new-secret")
	require.Equal(suite.T(), "Bearer new-secret", suite.tokenSent())
}

func (suite *ConfigCommandTestSuite) TestConfigFailsOnUnreadableEncryptionKey() {
	suite.useTmpConfigFile()
	suite.storeKey("not-a-key")

	_, output, _, _, err := executeCommandC("config --api-token top-secret")

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "Error: failed to get AES encryption key: the stored encryption key cannot be read\n", output)
}

func (suite *ConfigCommandTestSuite) TestConfigMakesAnExistingFilePrivate() {
	if runtime.GOOS == "windows" {
		suite.T().Skip("file modes do not carry access rights on Windows")
	}
	suite.useTmpConfigFile()
	require.NoError(suite.T(), os.WriteFile(suite.tmpConfigFilePath, []byte("org: foo\n"), 0644))
	require.NoError(suite.T(), os.Chmod(suite.tmpConfigFilePath, 0644))

	_, output, _, _, err := executeCommandC("config --set flow=bar")
	require.NoError(suite.T(), err, output)

	info, err := os.Stat(suite.tmpConfigFilePath)
	require.NoError(suite.T(), err)
	require.Equal(suite.T(), os.FileMode(0600), info.Mode().Perm())
}

func (suite *ConfigCommandTestSuite) TestConfigEncryptsATokenGivenWithSet() {
	for _, key := range []string{"api-token", "API-TOKEN"} {
		suite.Run(key, func() {
			suite.useTmpConfigFile()
			require.NoError(suite.T(), os.RemoveAll(suite.tmpConfigFilePath))

			_, output, _, _, err := executeCommandC("config --set " + key + "=top-secret")
			require.NoError(suite.T(), err, output)

			stored, err := os.ReadFile(suite.tmpConfigFilePath)
			require.NoError(suite.T(), err)
			require.NotContains(suite.T(), string(stored), "top-secret")
			require.Equal(suite.T(), "Bearer top-secret", suite.tokenSent())
		})
	}
}

func (suite *ConfigCommandTestSuite) TestConfigStoresNoTokenGivenWithSetWhenItCannotEncrypt() {
	suite.useTmpConfigFile()
	suite.storeKey("not-a-key")

	_, output, _, _, err := executeCommandC("config --set api-token=top-secret")

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "Error: failed to get AES encryption key: the stored encryption key cannot be read\n", output)
	stored, err := os.ReadFile(suite.tmpConfigFilePath)
	require.NoError(suite.T(), err)
	require.NotContains(suite.T(), string(stored), "top-secret")
}

func (suite *ConfigCommandTestSuite) TestConfigRefusesATokenGivenTwice() {
	suite.useTmpConfigFile()

	_, output, _, _, err := executeCommandC("config --api-token one --set api-token=two")

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "Error: the API token was given with both --api-token and --set api-token: use one of them\n", output)
}

func (suite *ConfigCommandTestSuite) TestConfigReplacesAStoredTokenGivenWithSet() {
	suite.useTmpConfigFile()
	suite.configureToken("one")

	_, output, _, _, err := executeCommandC("config --set api-token=two")

	require.NoError(suite.T(), err, output)
	require.Equal(suite.T(), "Bearer two", suite.tokenSent())
}

func (suite *ConfigCommandTestSuite) TestConfigRefusesAnEmptyTokenGivenWithSet() {
	suite.useTmpConfigFile()

	_, output, _, _, err := executeCommandC("config --set api-token=")

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "Error: --set api-token was given an empty value: use --unset api-token to remove the token\n", output)
}

func (suite *ConfigCommandTestSuite) TestConfigWritesACustomConfigFile() {
	suite.useTmpConfigFile()
	home := []byte("org: home-org\n")
	require.NoError(suite.T(), os.WriteFile(suite.tmpConfigFilePath, home, 0600))
	custom := filepath.Join(suite.T().TempDir(), "kosli.yml")

	_, output, _, _, err := executeCommandC("config --org foo --api-token top-secret --config-file " + custom)
	require.NoError(suite.T(), err, output)
	require.Equal(suite.T(), fmt.Sprintf("config file [%s] updated successfully.\n", custom), output)

	stored, err := os.ReadFile(custom)
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), string(stored), "org: foo")
	require.NotContains(suite.T(), string(stored), "top-secret")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(custom)
		require.NoError(suite.T(), err)
		require.Equal(suite.T(), os.FileMode(0600), info.Mode().Perm())
	}

	homeAfter, err := os.ReadFile(suite.tmpConfigFilePath)
	require.NoError(suite.T(), err)
	require.Equal(suite.T(), string(home), string(homeAfter))

	suite.T().Setenv("KOSLI_CONFIG_FILE", custom)
	require.Equal(suite.T(), "Bearer top-secret", suite.tokenSent())
}

func (suite *ConfigCommandTestSuite) TestConfigUpdatesACustomConfigFile() {
	suite.useTmpConfigFile()
	custom := filepath.Join(suite.T().TempDir(), "kosli.yaml")
	require.NoError(suite.T(), os.WriteFile(custom, []byte("org: foo\nflow: old\n"), 0600))

	_, output, _, _, err := executeCommandC("config --set flow=new --config-file " + custom)
	require.NoError(suite.T(), err, output)

	stored, err := os.ReadFile(custom)
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), string(stored), "org: foo")
	require.Contains(suite.T(), string(stored), "flow: new")
}

func (suite *ConfigCommandTestSuite) TestConfigWritesTheFileNamedByTheEnvironment() {
	suite.useTmpConfigFile()
	custom := filepath.Join(suite.T().TempDir(), "kosli.yml")
	suite.T().Setenv("KOSLI_CONFIG_FILE", custom)

	_, output, _, _, err := executeCommandC("config --org foo")
	require.NoError(suite.T(), err, output)

	require.FileExists(suite.T(), custom)
	require.NoFileExists(suite.T(), suite.tmpConfigFilePath)
}

func (suite *ConfigCommandTestSuite) TestConfigWritesACustomConfigFileWithoutHomeDirectory() {
	suite.tmpConfigFilePath = ""
	suite.useTmpConfigFile()
	suite.T().Chdir(suite.T().TempDir())

	_, output, _, _, err := executeCommandC("config --org foo --config-file kosli.yml")
	require.NoError(suite.T(), err, output)

	require.FileExists(suite.T(), "kosli.yml")
}

func (suite *ConfigCommandTestSuite) TestConfigRefusesACustomConfigFileThatIsNotNamedAsYAML() {
	suite.useTmpConfigFile()
	for _, name := range []string{"kosli", "kosli.conf", "kosli.json"} {
		suite.Run(name, func() {
			custom := filepath.Join(suite.T().TempDir(), name)

			_, output, _, _, err := executeCommandC("config --org foo --config-file " + custom)

			require.Error(suite.T(), err)
			require.Equal(suite.T(), fmt.Sprintf("Error: config file [%s] must have a .yml or .yaml extension\n", custom), output)
			require.NoFileExists(suite.T(), custom)
		})
	}
}

func (suite *ConfigCommandTestSuite) TestConfigRefusesACustomConfigFileInAMissingDirectory() {
	suite.useTmpConfigFile()
	dir := filepath.Join(suite.T().TempDir(), "missing")

	_, output, _, _, err := executeCommandC("config --org foo --config-file " + filepath.Join(dir, "kosli.yml"))

	require.Error(suite.T(), err)
	require.Equal(suite.T(), fmt.Sprintf("Error: setting config failed. Directory [%s] does not exist\n", dir), output)
	require.NoDirExists(suite.T(), dir)
}

func (suite *ConfigCommandTestSuite) TestConfigRefusesADirectoryAndKeepsItsMode() {
	suite.useTmpConfigFile()
	dir := filepath.Join(suite.T().TempDir(), "kosli.yml")
	require.NoError(suite.T(), os.Mkdir(dir, 0755))
	before, err := os.Stat(dir)
	require.NoError(suite.T(), err)

	_, output, _, _, err := executeCommandC("config --org foo --config-file " + dir)

	require.Error(suite.T(), err)
	require.Equal(suite.T(), fmt.Sprintf("Error: setting config failed. [%s] is not a regular file\n", dir), output)
	after, err := os.Stat(dir)
	require.NoError(suite.T(), err)
	require.Equal(suite.T(), before.Mode(), after.Mode())
}

func (suite *ConfigCommandTestSuite) TestConfigHelpSaysHowValuesAreStored() {
	_, output, _, _, err := executeCommandC("config --help")
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), output, "readable by your user only")
	require.Contains(suite.T(), output, "stored as given")
}

func (suite *ConfigCommandTestSuite) TestConfigHelpDescribesSetAndUnsetAsConfigKeys() {
	_, output, _, _, err := executeCommandC("config --help")
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), output, "key-value pairs to store in the config file")
	require.Contains(suite.T(), output, "keys to remove from the config file")
	require.NotContains(suite.T(), output, "resource")
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestConfigCommandTestSuite(t *testing.T) {
	suite.Run(t, new(ConfigCommandTestSuite))
}
