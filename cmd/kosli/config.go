package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kosli-dev/cli/internal/security"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	keyring "github.com/zalando/go-keyring"
)

type configOptions struct {
	setKeys   map[string]string
	unSetKeys []string
}

const configShortDesc = `Config global Kosli flags values and store them in a config file, $HOME/.kosli.yml by default.  `

const configLongDesc = configShortDesc + `

Flag values are determined in the following order (highest precedence first):
- command line flags on each executed command.
- environment variables.
- custom config file provided with the --config-file flag or the KOSLI_CONFIG_FILE env var.
- default config file in $HOME/.kosli.yml

A config file in the directory a command runs from is never read unless it is named
with --config-file or KOSLI_CONFIG_FILE.

You can configure global Kosli flags (the ones that apply to all/most commands) using their dedicated
convenience flags (e.g. --org). 

The API token is stored encrypted in the config file, whether it is given with --api-token or with
--set API-TOKEN=value. Its encryption key is kept in the credentials manager on your machine.

Other Kosli flags can be configured using the --set flag which takes a comma-separated list of key=value pairs.
Keys correspond to the specific flag name, capitalized. For instance: --flow would be set using --set FLOW=value
Any other value given with --set is stored as given, in plain text.

Use --config-file or KOSLI_CONFIG_FILE to create or update a custom config file instead of the default
one. Its name must end in .yml or .yaml, and its directory must exist.

The config file is made readable by your user only each time this command writes it.
`

const configExample = `
# configure global flags in your default config file
kosli config --org=yourOrg \
	--api-token=yourAPIToken \
	--host=https://app.kosli.com \
	--debug=false \
	--max-api-retries=3 \
	--http-proxy=http://192.0.0.1:8080

# configure non-global flags in your default config file
kosli config --set FLOW=yourFlowName

# remove a key from the default config file
kosli config --unset FLOW

# create or update a custom config file
kosli config --config-file=/path/to/kosli.yml \
	--org=yourOrg \
	--api-token=yourAPIToken
`

func newConfigCmd(out io.Writer) *cobra.Command {
	o := new(configOptions)
	cmd := &cobra.Command{
		Use:     "config",
		Short:   configShortDesc,
		Long:    configLongDesc,
		Example: configExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run()
		},
	}

	cmd.Flags().StringToStringVar(&o.setKeys, "set", map[string]string{}, setConfigKeysFlag)
	cmd.Flags().StringSliceVar(&o.unSetKeys, "unset", []string{}, unsetConfigKeysFlag)

	return cmd
}

// checkSetAPIToken refuses a --set api-token that is empty, or that comes with
// a typed --api-token.
func (o *configOptions) checkSetAPIToken() error {
	for key, value := range o.setKeys {
		if !strings.EqualFold(key, "api-token") {
			continue
		}
		if value == "" {
			return errors.New("--set api-token was given an empty value: use --unset api-token to remove the token")
		}
		if global.ApiToken != "" && !flagCameFromConfig("api-token") {
			return errors.New("the API token was given with both --api-token and --set api-token: use one of them")
		}
	}
	return nil
}

func (o *configOptions) run() error {
	if err := o.checkSetAPIToken(); err != nil {
		return err
	}
	path := global.ConfigFile
	// An empty path means no home directory could be resolved. Continuing would
	// write the config into the current working directory, which is never where
	// the default config file belongs.
	if path == "" {
		return errors.New("setting config failed. Could not determine your home directory. Set HOME, or name a config file with --config-file")
	}
	description := "default config file"
	if path != defaultConfigFilePathFunc() {
		description = "config file"
		if err := checkCustomConfigFilePath(path); err != nil {
			return err
		}
	}
	permissions := os.FileMode(0600)

	if info, err := os.Stat(path); os.IsNotExist(err) {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, permissions)
		if err != nil {
			return fmt.Errorf("setting config failed. Error creating file: %s", err)
		}
		if err := file.Close(); err != nil {
			logger.Warn("failed to close config file %s: %v", path, err)
		}
		logger.Debug("%s created successfully with permissions: %s", description, permissions)
	} else if err != nil {
		return fmt.Errorf("setting config failed. Error checking file status: %s", err)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("setting config failed. [%s] is not a regular file", path)
	}

	// A file made by hand or by another tool keeps the mode it was made with,
	// and viper writes into it without changing that mode.
	if err := os.Chmod(path, permissions); err != nil {
		return fmt.Errorf("setting config failed. Error setting file permissions: %s", err)
	}

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		return fmt.Errorf("setting config failed. Error reading config file: %s", err)
	}

	if global.Org != "" {
		v.Set("org", global.Org)
	}
	if global.Host != defaultHost {
		v.Set("host", global.Host)
	}
	if global.MaxAPIRetries != defaultMaxAPIRetries {
		v.Set("max-api-retries", global.MaxAPIRetries)
	}
	if global.HttpProxy != "" {
		v.Set("http-proxy", global.HttpProxy)
	}

	v.Set("debug", global.Debug)
	v.Set("dry-run", global.DryRun)

	if global.ApiToken != "" {
		encrypted, err := encryptedAPIToken(global.ApiToken)
		if err != nil {
			return err
		}
		v.Set("api-token", encrypted)
	}

	for key, value := range o.setKeys {
		if strings.EqualFold(key, "api-token") {
			encrypted, err := encryptedAPIToken(value)
			if err != nil {
				return err
			}
			value = encrypted
		}
		v.Set(key, value)
	}

	for _, key := range o.unSetKeys {
		v.Set(key, nil)
	}

	if err := v.WriteConfig(); err != nil {
		return fmt.Errorf("setting config failed. Error writing config file: %s", err)
	}

	logger.Info("%s [%s] updated successfully.", description, path)
	return nil
}

// checkCustomConfigFilePath refuses a path that could not be written, or that
// other commands would not load: they look a config file up by its base name and
// the extensions viper knows, and this command writes YAML.
func checkCustomConfigFilePath(path string) error {
	if ext := filepath.Ext(path); ext != ".yml" && ext != ".yaml" {
		return fmt.Errorf("config file [%s] must have a .yml or .yaml extension", path)
	}
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return fmt.Errorf("setting config failed. Directory [%s] does not exist", dir)
	}
	return nil
}

// encryptedAPIToken returns the token as the config file stores it.
func encryptedAPIToken(token string) (string, error) {
	key, err := apiTokenEncryptionKey()
	if err != nil {
		return "", err
	}
	encrypted, err := security.AESEncrypt(token, key)
	if err != nil {
		return "", err
	}
	return string(encrypted), nil
}

// apiTokenEncryptionKey returns the key that encrypts the API token in the
// config file, making and storing one when the credentials store has none.
func apiTokenEncryptionKey() ([]byte, error) {
	stored, err := security.GetSecretFromCredentialsStore(credentialsStoreKeySecretName)
	if err == keyring.ErrNotFound {
		key, err := security.GenerateRandomAESKey()
		if err != nil {
			return nil, fmt.Errorf("failed to generate a new AES encryption key: %s", err)
		}
		err = security.SetSecretInCredentialsStore(credentialsStoreKeySecretName, security.EncodeAESKey(key))
		if err != nil {
			return nil, fmt.Errorf("failed to save AES encryption key in credentials store: %s", err)
		}
		return key, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get AES encryption key: %s", err)
	}
	key, err := security.DecodeAESKey(stored)
	if err != nil {
		return nil, fmt.Errorf("failed to get AES encryption key: %s", err)
	}
	return key, nil
}
