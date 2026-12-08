package main

import (
	"os"
	"testing"

	keyring "github.com/zalando/go-keyring"
)

// TestMain keeps every test away from the system credentials store: a command
// run with no API token reads the login stored for its host, and a login the
// developer made to the test server must not change what a test sees.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}
