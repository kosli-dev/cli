package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	// stream is set in place of root and name for a policy handed over as an
	// open file.
	stream *os.File
}

// openPolicyPath opens ref below its boundary, so a link anywhere along it
// stays inside.
func openPolicyPath(ref string) (*policyPath, error) {
	if isHandedStream(ref) {
		stream, err := os.Open(ref)
		if err != nil {
			return nil, fmt.Errorf("failed to read policy file: %w", err)
		}
		return &policyPath{ref: ref, stream: stream}, nil
	}

	absolute := ref
	if !filepath.IsAbs(ref) {
		absolute = filepath.Join(physicalWorkingDir(), ref)
	}
	absolute = filepath.Clean(absolute)

	boundary, name := policyPathBoundary(absolute), "."
	if boundary != absolute {
		// Rel cannot fail: boundary is absolute and an ancestor of absolute.
		name, _ = filepath.Rel(boundary, absolute)
	}
	root, err := os.OpenRoot(boundary)
	if err != nil {
		return nil, readError(ref, err)
	}
	info, err := root.Stat(name)
	if err != nil {
		_ = root.Close()
		if _, unconfined := os.Stat(absolute); unconfined == nil {
			// The root's own error does not tell a refused path from a missing one.
			return nil, fmt.Errorf("policy path %s leads outside %s through a link, "+
				"so it is not read: give the path it leads to", ref, boundary)
		}
		return nil, readError(ref, err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		_ = root.Close()
		return nil, notAPolicyFile(ref)
	}
	return &policyPath{ref: ref, root: root, name: name, isDir: info.IsDir()}, nil
}

// isHandedStream reports whether ref names a file descriptor the caller
// passed in, as --policy /dev/stdin and a shell's <(...) do. It is asked of
// the path as typed, so a link in a checkout that leads to one does not count.
func isHandedStream(ref string) bool {
	clean := filepath.ToSlash(filepath.Clean(ref))
	return clean == "/dev/stdin" || strings.HasPrefix(clean, "/dev/fd/")
}

// physicalWorkingDir is the working directory with its links resolved. It is
// where the command was started, not something a checkout's author wrote, so
// a link on the way to it must not count as one along a policy path.
func physicalWorkingDir() string {
	workingDir, err := os.Getwd()
	if err != nil {
		return "."
	}
	if physical, err := filepath.EvalSymlinks(workingDir); err == nil {
		return physical
	}
	return workingDir
}

// policyPathBoundary is the directory a path must not leave: the git
// repository it sits in, as that is what a third party can have written, or
// else the working directory when the path lies below it, or else the
// directory the path is in.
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

	workingDir := physicalWorkingDir()
	if below, err := filepath.Rel(workingDir, absolute); err == nil && filepath.IsLocal(below) {
		return workingDir
	}
	return filepath.Dir(absolute)
}

// readError names the path as it was given: a root reports the name relative
// to itself, and the call it made, which mean nothing to the caller.
func readError(ref string, err error) error {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		err = &fs.PathError{Op: "open", Path: ref, Err: pathError.Err}
	}
	return fmt.Errorf("failed to read policy file: %w", err)
}

func notAPolicyFile(ref string) error {
	return fmt.Errorf("policy path %s is not a regular file or a directory, so it is not read", ref)
}

func (p *policyPath) Close() {
	if p.stream != nil {
		_ = p.stream.Close()
		return
	}
	_ = p.root.Close()
}

// directory opens the path as the root a policy directory is walked from.
func (p *policyPath) directory() (*os.Root, error) {
	root, err := p.root.OpenRoot(p.name)
	if err != nil {
		return nil, fmt.Errorf("failed to read policy directory: %w", err)
	}
	return root, nil
}

// read returns the path's contents when it is a regular file, or a stream, of
// at most limit bytes. tooBig is the error for one that is larger.
func (p *policyPath) read(limit int64, tooBig error) ([]byte, error) {
	file := p.stream
	if file == nil {
		opened, err := p.root.OpenFile(p.name, policyFileOpenFlags, 0)
		if err != nil {
			return nil, readError(p.ref, err)
		}
		defer func() { _ = opened.Close() }()

		// Asked of the open file, not of its name, so it describes what is
		// read even if the name is pointed elsewhere in the meantime.
		info, err := opened.Stat()
		if err != nil {
			return nil, readError(p.ref, err)
		}
		if !info.Mode().IsRegular() {
			return nil, notAPolicyFile(p.ref)
		}
		file = opened
	}

	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, readError(p.ref, err)
	}
	if int64(len(body)) > limit {
		return nil, tooBig
	}
	return body, nil
}
