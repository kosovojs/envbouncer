//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// execMode validates, then replaces this process with the command. It returns only on failure.
func execMode(o options, stderr io.Writer) int {
	name := o.cmd[0]
	path, err := exec.LookPath(name)
	switch {
	case errors.Is(err, exec.ErrDot):
		fmt.Fprintf(stderr, "envbouncer: %s: refusing to run a program found in the current directory via PATH\n", name)
		return 127
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EISDIR): // LookPath reports directories as EISDIR
		fmt.Fprintf(stderr, "envbouncer: %s: not executable\n", name)
		return 126
	case err != nil:
		if pathHas(name) {
			fmt.Fprintf(stderr, "envbouncer: %s: permission denied\n", name)
			return 126
		}
		fmt.Fprintf(stderr, "envbouncer: %s: not found\n", name)
		return 127
	}
	res, code := validate(o, stderr, stderr) // JSON goes to stderr: stdout belongs to the app
	if code != 0 {
		return code
	}
	for _, k := range res.Unset {
		os.Unsetenv(k)
	}
	for k, v := range res.Set {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintf(stderr, "envbouncer: %s: %v\n", k, err)
			return 126
		}
	}
	err = syscall.Exec(path, o.cmd, os.Environ()) // returns only on error
	fmt.Fprintf(stderr, "envbouncer: exec %s: %v\n", name, err)
	return 126
}

// pathHas reports whether a file or directory called name exists in an absolute PATH entry:
// LookPath folds "exists but not executable" into not-found, but the spec wants 126 for it.
func pathHas(name string) bool {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") { // not real file names: always not found
		return false
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) { // empty and relative entries: refused like ErrDot
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}
