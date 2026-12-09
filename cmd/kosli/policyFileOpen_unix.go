//go:build unix

package main

import (
	"os"
	"syscall"
)

// Opening a named pipe for reading blocks until it has a writer, unless the
// open is non-blocking. A regular file reads the same either way.
const policyFileOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
