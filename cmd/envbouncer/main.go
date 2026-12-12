package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/kosovojs/envbouncer/internal/check"
	"github.com/kosovojs/envbouncer/internal/dotenv"
	"github.com/kosovojs/envbouncer/internal/schema"
)

const usage = `usage:
  envbouncer [check] [flags] [RULE...] [-- CMD [ARGS...]]
  envbouncer init [--from FILE | --from-env [--prefix P]] [-o FILE [--force]]
  envbouncer version
`

var version = "dev" // set with -ldflags "-X main.version=…"

type options struct {
	schema, envFile, format       string
	resolveFiles, warnOnly, quiet bool
	normalize                     bool
	rules                         []string
	cmd                           []string // nil = no exec
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "check":
			return runCheck(args[1:], stdout, stderr)
		case "init":
			return runInit(args[1:], stdout, stderr)
		case "version":
			fmt.Fprintf(stdout, "envbouncer %s\n", version)
			return 0
		}
	}
	return runCheck(args, stdout, stderr)
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	o, err := parseCheck(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "envbouncer: %v\n", err)
		return 2
	}
	if o.cmd != nil {
		return execMode(o, stderr)
	}
	_, code := validate(o, stdout, stderr)
	return code
}

func envBool(name string) (bool, error) {
	s := os.Getenv(name)
	if s == "" {
		return false, nil
	}
	v, ok := schema.ParseBool(s)
	if !ok {
		return false, fmt.Errorf("%s: not a boolean", name)
	}
	return v, nil
}

func parseCheck(args []string, stderr io.Writer) (options, error) {
	var o options
	resolve, err := envBool("ENVBOUNCER_RESOLVE_FILES")
	if err != nil {
		return o, err
	}
	warn, err := envBool("ENVBOUNCER_WARN_ONLY")
	if err != nil {
		return o, err
	}
	// Everything after the first "--" is the command, verbatim.
	if i := slices.Index(args, "--"); i >= 0 {
		o.cmd = slices.Clone(args[i+1:])
		args = args[:i]
		if len(o.cmd) == 0 {
			return o, errors.New("-- needs a command")
		}
	}
	fs := flag.NewFlagSet("envbouncer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	def := os.Getenv("ENVBOUNCER_SCHEMA")
	fs.StringVar(&o.schema, "s", def, "schema file (default $ENVBOUNCER_SCHEMA, then ./env.schema.yaml|yml|json)")
	fs.StringVar(&o.schema, "schema", def, "same as -s")
	fs.StringVar(&o.envFile, "env-file", "", "validate this .env file instead of the process environment")
	fs.BoolVar(&o.resolveFiles, "resolve-files", resolve, "resolve NAME_FILE vars (default $ENVBOUNCER_RESOLVE_FILES)")
	fs.BoolVar(&o.warnOnly, "warn-only", warn, "report problems but exit 0 (default $ENVBOUNCER_WARN_ONLY)")
	fs.BoolVar(&o.normalize, "normalize", false, "with -- CMD: pass normalized bool/enum values to the command")
	fs.StringVar(&o.format, "format", "text", "output format: text or json")
	fs.BoolVar(&o.quiet, "q", false, "no output on success")
	fs.BoolVar(&o.quiet, "quiet", false, "same as -q")
	// Flags and rules may be interleaved: parse, take one rule, repeat.
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stderr, usage)
				fs.SetOutput(stderr)
				fs.PrintDefaults()
			}
			return o, err
		}
		if fs.NArg() == 0 {
			break
		}
		o.rules = append(o.rules, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if o.format != "text" && o.format != "json" {
		return o, fmt.Errorf("--format: must be text or json, got %q", o.format)
	}
	if o.cmd != nil && o.envFile != "" {
		return o, errors.New("--env-file cannot be used with -- CMD")
	}
	if o.cmd == nil && o.normalize {
		return o, errors.New("--normalize requires -- CMD")
	}
	return o, nil
}

func validate(o options, jsonOut, stderr io.Writer) (check.Result, int) {
	fail := func(err error) (check.Result, int) {
		fmt.Fprintf(stderr, "envbouncer: %v\n", err)
		return check.Result{}, 2
	}
	inline, err := schema.Inline(o.rules)
	if err != nil {
		return fail(err)
	}
	path := o.schema
	if path == "" && len(inline) == 0 {
		for _, n := range []string{"env.schema.yaml", "env.schema.yml", "env.schema.json"} {
			_, err := os.Stat(n)
			if err == nil {
				path = n
				break
			}
			if !errors.Is(err, os.ErrNotExist) { // unreadable candidate: do not fall through to a lower-priority schema
				return fail(fmt.Errorf("%s: cannot access schema: %v", n, err))
			}
			if _, lerr := os.Lstat(n); lerr == nil { // dangling symlink
				return fail(fmt.Errorf("%s: cannot access schema: dangling symlink", n))
			}
		}
		if path == "" {
			return fail(errors.New("no schema: use -s FILE, ENVBOUNCER_SCHEMA, ./env.schema.yaml, or inline rules"))
		}
	}
	var fileRules []*schema.Rule
	if path != "" {
		if fileRules, err = schema.LoadFile(path); err != nil {
			return fail(err)
		}
		if len(fileRules) == 0 { // an empty or truncated schema must not wave the app through, inline rules or not
			return fail(fmt.Errorf("%s: schema has no rules", path))
		}
	}
	rules := schema.Merge(fileRules, inline)

	var problems []check.Problem
	env := map[string]string{}
	hide := map[string]bool{}
	if o.envFile != "" {
		entries, findings, err := loadDotenv(o.envFile)
		if err != nil {
			return fail(err)
		}
		for _, e := range entries {
			env[e.Key] = e.Value
			hide[e.Key] = e.Expanded
		}
		for _, f := range findings {
			msg := "duplicate key"
			if f.Kind == check.KindBadKey {
				msg = "invalid key name"
			}
			problems = append(problems, check.Problem{Var: f.Key, Kind: f.Kind, Message: msg, Source: o.envFile, Line: f.Line})
		}
	} else {
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok { // no "=": invisible to getenv in the app, so not a value
				env[k] = v
			}
		}
	}

	res := check.Run(rules, env, check.Options{ResolveFiles: o.resolveFiles, Normalize: o.normalize, Hide: hide})
	problems = append(problems, res.Problems...)
	rep := check.Report{OK: len(problems) == 0, WarnOnly: o.warnOnly, Checked: res.Checked, Problems: problems}
	if !(o.quiet && rep.OK) {
		if o.format == "json" {
			check.WriteJSON(jsonOut, rep)
		} else {
			f, isFile := stderr.(*os.File)
			_, noColor := os.LookupEnv("NO_COLOR")
			check.WriteText(stderr, rep, path, isFile && isTerminal(f) && !noColor)
		}
	}
	if !rep.OK && !o.warnOnly {
		return res, 1
	}
	return res, 0
}

const maxEnvFile = 16 << 20

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEnvFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxEnvFile {
		return nil, fmt.Errorf("%s: file too large", path)
	}
	return data, nil
}

// loadDotenv reads and parses a .env file; the error is ready to print.
func loadDotenv(path string) ([]dotenv.Entry, []dotenv.Finding, error) {
	data, err := readLimited(path)
	if err != nil {
		return nil, nil, err
	}
	entries, findings, err := dotenv.Parse(data)
	var pe *dotenv.ParseError
	if errors.As(err, &pe) {
		return nil, nil, fmt.Errorf("%s:%d: %s", path, pe.Line, pe.Msg)
	}
	return entries, findings, err
}
