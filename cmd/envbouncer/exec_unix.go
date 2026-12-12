//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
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
	// As PID 1 there is no default signal action, so a blocked validation would ignore TERM/INT.
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	go func() { os.Exit(128 + int((<-ch).(syscall.Signal))) }()

	res, code := validate(o, stderr, stderr) // JSON goes to stderr: stdout belongs to the app
	if code != 0 {
		return code
	}
	env := childEnv(os.Environ(), res.Set, res.Unset)
	signal.Reset()
	err = syscall.Exec(path, o.cmd, env) // returns only on error
	fmt.Fprintf(stderr, "envbouncer: exec %s: %v\n", name, err)
	return 126
}

// childEnv drops entries without "=", ENVBOUNCER_* and unset names, replaces set names in place, appends the rest sorted.
func childEnv(environ []string, set map[string]string, unset []string) []string {
	left := maps.Clone(set)
	out := make([]string, 0, len(environ)+len(set))
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.HasPrefix(k, "ENVBOUNCER_") || slices.Contains(unset, k) {
			continue
		}
		if v, ok := left[k]; ok {
			out = append(out, k+"="+v)
			delete(left, k)
			continue
		}
		out = append(out, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(left)) {
		if strings.HasPrefix(k, "ENVBOUNCER_") {
			continue
		}
		out = append(out, k+"="+left[k])
	}
	return out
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
