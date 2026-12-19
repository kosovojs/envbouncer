//go:build unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "envbouncer-test")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(dir, "envbouncer")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// runBin runs the binary in a fresh cwd with PATH plus env; returns exit code, stdout, stderr.
func runBin(t *testing.T, dir string, env []string, args ...string) (int, string, string) {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), o.String(), e.String()
}

func TestExecReplacesProcess(t *testing.T) {
	cmd := exec.Command(bin, "-q", "PORT: port", "--", "/bin/sh", "-c", "echo $$")
	cmd.Dir, cmd.Env = t.TempDir(), []string{"PORT=8080"}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != strconv.Itoa(cmd.Process.Pid) {
		t.Errorf("pid %q vs %d (%v)", out, cmd.Process.Pid, err)
	}
}

func TestExec(t *testing.T) {
	sh := func(script string) []string { return []string{"--", "/bin/sh", "-c", script} }
	tests := []struct {
		name   string
		env    []string
		args   []string
		code   int
		stdout string
		stderr string // substring
	}{
		{"app exit code", []string{"PORT=8080"}, append([]string{"-q", "PORT: port"}, sh("exit 7")...), 7, "", ""},
		{"validation failure stops exec", []string{"PORT=banana"}, append([]string{"PORT: port"}, sh("echo RAN")...), 1, "", `"banana" not an integer`},
		{"warn-only execs", []string{"PORT=banana"}, append([]string{"--warn-only", "PORT: port"}, sh("echo RAN")...), 0, "RAN\n", "warn-only, continuing"},
		{"json to stderr", []string{"PORT=banana"}, append([]string{"--warn-only", "--format", "json", "PORT: port"}, sh("echo APP")...), 0, "APP\n", `"ok":false`},
		{"normalize", []string{"FLAG=YES", "LEVEL=INFO"}, append([]string{"-q", "--normalize", "FLAG: bool", "LEVEL: enum(debug, info, ci=true)"}, sh(`echo "$FLAG $LEVEL"`)...), 0, "true info\n", ""},
		{"no normalize by default", []string{"FLAG=YES", "LEVEL=INFO"}, append([]string{"-q", "FLAG: bool", "LEVEL: enum(debug, info, ci=true)"}, sh(`echo "$FLAG $LEVEL"`)...), 0, "YES INFO\n", ""},
		{"not found before schema load", nil, []string{"--", "no-such-cmd-xyz"}, 127, "", "envbouncer: no-such-cmd-xyz: not found\n"},
		{"-- without command", nil, []string{"PORT?: port", "--"}, 2, "", "needs a command"},
		{"env-file with exec", nil, []string{"--env-file", ".env", "PORT?: port", "--", "/bin/true"}, 2, "", "--env-file"},
		{"normalize without exec", nil, []string{"--normalize", "PORT?: port"}, 2, "", "--normalize"},
	}
	for _, tt := range tests {
		code, out, errs := runBin(t, "", tt.env, tt.args...)
		if code != tt.code || out != tt.stdout || !strings.Contains(errs, tt.stderr) {
			t.Errorf("%s: %d %q %q", tt.name, code, out, errs)
		}
	}
}

// A malformed "PORT" entry (no '=') must not mask the invalid PORT=abc, in either order.
func TestExecMalformedEntryDoesNotMask(t *testing.T) {
	for _, env := range [][]string{{"PORT=abc", "PORT"}, {"PORT", "PORT=abc"}} {
		code, out, errs := runBin(t, "", env, "PORT?: port", "--", "/bin/sh", "-c", "echo RAN")
		if code != 1 || out != "" {
			t.Errorf("%q: %d %q %q", env, code, out, errs)
		}
	}
}

func TestExecNotExecutable(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "plain")
	os.WriteFile(f, []byte("#!/bin/sh\necho RAN\n"), 0o644)
	for _, target := range []string{f, dir} {
		if code, out, _ := runBin(t, "", nil, "--", target); code != 126 || out != "" {
			t.Errorf("%s: %d", target, code)
		}
	}
	os.WriteFile(filepath.Join(dir, "app"), []byte("#!/bin/sh\necho RAN\n"), 0o644)
	if code, out, errs := runBin(t, "", []string{"PATH=" + dir}, "--", "app"); code != 126 || out != "" || !strings.Contains(errs, "app: permission denied") {
		t.Errorf("PATH non-executable: %d %q %q", code, out, errs)
	}
	os.Chmod(filepath.Join(dir, "app"), 0o755)
	code, out, _ := runBin(t, dir, []string{"PATH=."}, "--", "app") // later PATH= overrides the default
	if code != 127 || out != "" {
		t.Errorf("ErrDot: %d %q", code, out)
	}
}

func TestExecResolveFiles(t *testing.T) {
	pw := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(pw, []byte("hunter2\n"), 0o600)
	code, out, _ := runBin(t, "", []string{"DB_PASSWORD_FILE=" + pw}, "--resolve-files", "-q", "DB_PASSWORD: string",
		"--", "/bin/sh", "-c", `echo "$DB_PASSWORD|${DB_PASSWORD_FILE-unset}"`)
	if code != 0 || out != "hunter2|unset\n" {
		t.Errorf("%d %q", code, out)
	}
	code, out, errs := runBin(t, "", []string{"X=a", "X_FILE=/nonexistent"}, "--warn-only", "--resolve-files", "X: string",
		"--", "/bin/sh", "-c", `echo "$X|$X_FILE"`)
	if code != 0 || out != "a|/nonexistent\n" || !strings.Contains(errs, "both X and X_FILE set") {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestExecArgv0AsTyped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses /proc")
	}
	// the optional inline rule keeps envbouncer from exiting 2 with "no schema"
	code, out, errs := runBin(t, "", nil, "X?: string", "--", "sh", "-c", `tr "\0" " " < /proc/$$/cmdline`)
	if code != 0 || !strings.HasPrefix(out, "sh -c ") {
		t.Errorf("exit %d, argv = %q, stderr %q", code, out, errs)
	}
}

func TestExecEmptyAndDotNamesNotFound(t *testing.T) {
	for _, name := range []string{"", ".", ".."} {
		if code, out, errs := runBin(t, "", nil, "X?: int", "--", name); code != 127 || out != "" || !strings.Contains(errs, "not found") {
			t.Errorf("%q: %d %q %q", name, code, out, errs)
		}
	}
}

func TestSchemaDiscoveryStopsOnDanglingSymlink(t *testing.T) {
	setup(t)
	if err := os.Symlink("no-such-target", "env.schema.yaml"); err != nil {
		t.Skip(err)
	}
	write(t, "env.schema.yml", "A?: string\n")
	if code, _, errs := runT(t); code != 2 || !strings.Contains(errs, "env.schema.yaml") {
		t.Errorf("%d %q", code, errs)
	}
}

func TestSchemaDiscoveryStopsOnBrokenCandidate(t *testing.T) {
	setup(t)
	if err := os.Symlink("env.schema.yaml", "env.schema.yaml"); err != nil { // self-loop: stat fails with ELOOP
		t.Skip(err)
	}
	write(t, "env.schema.yml", "A?: string\n")
	if code, _, errs := runT(t); code != 2 || !strings.Contains(errs, "env.schema.yaml") {
		t.Errorf("%d %q", code, errs)
	}
}
