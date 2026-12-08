package login

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"

	"github.com/rogpeppe/go-internal/lockedfile"
)

// lockDir is the directory that holds a lock file for each host. It is in the
// user's own cache directory, where nobody else can take the lock first.
var lockDir = func() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "kosli", "login"), nil
}

// lockHost waits until no other kosli process on this machine is refreshing
// the login for host, and returns the function that lets the next one in. The
// lock is the operating system's, so a process that dies lets go of it.
func lockHost(host string) (unlock func(), err error) {
	dir, err := lockDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Hashed, because a host key holds characters a file name cannot.
	sum := sha256.Sum256([]byte(HostKey(host)))
	mutex := lockedfile.MutexAt(filepath.Join(dir, hex.EncodeToString(sum[:8])+".lock"))
	return mutex.Lock()
}
