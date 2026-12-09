//go:build !unix

package main

import "os"

const policyFileOpenFlags = os.O_RDONLY
