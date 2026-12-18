package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// policyPath is a local --path or --policy opened for reading. A policy path
// can come from a checkout its reader did not write, so a link is followed
// only where it cannot lead elsewhere: reads go through root, which refuses a
// name that resolves outside it.
type policyPath struct {
	ref   string
	root  *os.Root
	name  string
	isDir bool
}

// openPolicyPath opens ref below its boundary when it has one, so a link
// anywhere along it stays inside. A ref with no boundary is the caller's own
// choice of place, and only a link standing in for it is refused.
func openPolicyPath(ref string) (*policyPath, error) {
	absolute, err := filepath.Abs(ref)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}

	if boundary := policyPathBoundary(absolute); boundary != "" {
		root, err := os.OpenRoot(boundary)
		if err != nil {
			return nil, fmt.Errorf("failed to read policy file: %w", err)
		}
		// Rel cannot fail: boundary is absolute and an ancestor of absolute.
		name, _ := filepath.Rel(boundary, absolute)
		info, err := root.Stat(name)
		if err != nil {
			_ = root.Close()
			if _, unconfined := os.Stat(absolute); unconfined == nil {
				// The root's own error does not tell a refused path from a missing one.
				return nil, fmt.Errorf("policy path %s leads outside %s through a link, "+
					"so it is not read: give the path it leads to", ref, boundary)
			}
			return nil, fmt.Errorf("failed to read policy file: %w", err)
		}
		return &policyPath{ref: ref, root: root, name: name, isDir: info.IsDir()}, nil
	}

	info, err := os.Lstat(absolute)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("policy path %s is a link, so it is not read: give the path it leads to", ref)
	case info.IsDir():
		root, err := os.OpenRoot(absolute)
		if err != nil {
			return nil, fmt.Errorf("failed to read policy directory: %w", err)
		}
		return &policyPath{ref: ref, root: root, name: ".", isDir: true}, nil
	case !info.Mode().IsRegular():
		return nil, notAPolicyFile(ref)
	}
	root, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}
	return &policyPath{ref: ref, root: root, name: filepath.Base(absolute)}, nil
}

// policyPathBoundary is the directory a path must not leave: the git
// repository it sits in, as that is what a third party can have written, or
// else the working directory when the path lies below it.
//
// A repository reached through a link is the boundary only when no repository
// holds that link. One that does is where the link was written, so it is the
// boundary, and the path is then refused if the link leads out of it. A link
// with no repository above it, such as a linked home directory, is the
// machine's own.
func policyPathBoundary(absolute string) string {
	boundary, belowLink := "", false
	for dir := absolute; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		switch {
		case err != nil:
		case info.Mode()&fs.ModeSymlink != 0:
			belowLink = boundary != ""
		case info.IsDir() && (boundary == "" || belowLink):
			if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
				boundary, belowLink = dir, false
			}
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if boundary != "" {
		return boundary
	}

	workingDir, err := os.Getwd()
	if err != nil {
		return ""
	}
	if below, err := filepath.Rel(workingDir, absolute); err == nil && filepath.IsLocal(below) {
		return workingDir
	}
	return ""
}

func notAPolicyFile(ref string) error {
	return fmt.Errorf("policy path %s is not a regular file or a directory, so it is not read", ref)
}

func (p *policyPath) Close() { _ = p.root.Close() }

// directory opens the path as the root a policy directory is walked from.
func (p *policyPath) directory() (*os.Root, error) {
	root, err := p.root.OpenRoot(p.name)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy directory: %w", err)
	}
	return root, nil
}

// read returns the path's contents when it is a regular file of at most
// policyMaxBytes.
func (p *policyPath) read() ([]byte, error) {
	file, err := p.root.OpenFile(p.name, policyFileOpenFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}
	defer func() { _ = file.Close() }()

	// Asked of the open file, not of its name, so it describes what is read
	// even if the name is pointed elsewhere in the meantime.
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, notAPolicyFile(p.ref)
	}

	body, err := io.ReadAll(io.LimitReader(file, policyMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read policy file: %w", err)
	}
	if int64(len(body)) > policyMaxBytes {
		return nil, fmt.Errorf("policy file %s exceeds %d-byte limit", p.ref, policyMaxBytes)
	}
	return body, nil
}
