package check

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/kosovojs/envbouncer/internal/schema"
)

type Options struct {
	ResolveFiles, Normalize bool
	Hide                    map[string]bool // Hide: var names whose value must be treated as secret (built by .env expansion)
}

type Result struct {
	Problems []Problem         // in rule order, never nil
	Checked  int               // len(rules)
	Set      map[string]string // never nil: child-env vars to set (resolved file content, normalized values)
	Unset    []string          // child-env vars to remove (X_FILE after a successful resolution), rule order
}

// maxEnvString: Linux refuses one "NAME=value" env string of 128 KiB or more (MAX_ARG_STRLEN),
// so larger file content could pass validation and then fail execve with E2BIG. The Linux limit is
// 32 pages, i.e. 128 KiB with 4 KiB pages.
const maxEnvString = 128 << 10

// readFile reads the file named by x_FILE, strips one trailing newline. The error message is built
// without OS error text and without the path: X_FILE sometimes holds the secret itself by mistake.
func readFile(x, path string) (content, errMsg string) {
	// ponytail: a FIFO/tty path with no writer blocks here; docker stop still works via the SIGTERM handler. Add O_NONBLOCK + regular-file check if it bites (breaks <(cmd)).
	limit := maxEnvString - len(x) - 2 // "x=" + content + NUL
	f, err := os.Open(path)
	if err != nil {
		return "", "cannot read the file named by " + x + "_FILE"
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+3)) // +3: room for a trailing "\r\n"
	if err != nil {
		return "", "cannot read the file named by " + x + "_FILE"
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", "file contains NUL byte"
	}
	s := strings.TrimSuffix(string(b), "\n")
	if len(s) < len(b) {
		s = strings.TrimSuffix(s, "\r")
	}
	if len(s) > limit {
		return "", "the file named by " + x + "_FILE is too large for an environment variable (max 128 KiB including the name)"
	}
	return s, ""
}

func Run(rules []*schema.Rule, env map[string]string, opt Options) Result {
	res := Result{Problems: []Problem{}, Checked: len(rules), Set: map[string]string{}}
	names := make(map[string]bool, len(rules))
	for _, r := range rules {
		names[r.Name] = true
	}
	for _, r := range rules {
		x := r.Name
		fail := func(kind, msg string, def *string) {
			if r.Desc != "" {
				msg += " — " + r.Desc
			}
			res.Problems = append(res.Problems, Problem{Var: x, Type: r.Type, Kind: kind, Message: msg, Default: def})
		}
		v, present := env[x]
		fromFile := false
		if path := env[x+"_FILE"]; opt.ResolveFiles && !r.NoFile && !names[x+"_FILE"] && path != "" {
			if v != "" {
				fail(KindFileConflict, "both "+x+" and "+x+"_FILE set", nil)
				continue
			}
			content, msg := readFile(x, path)
			if msg != "" {
				fail(KindFileUnreadable, msg, nil)
				continue
			}
			v, present, fromFile = content, true, true
			if content != "" || r.AllowEmpty { // an empty file resolves nothing: X and X_FILE pass through as they were
				res.Set[x] = content
				res.Unset = append(res.Unset, x+"_FILE")
			}
		}
		if !present || (v == "" && !r.AllowEmpty) {
			if !r.Optional {
				msg := "not set"
				if present {
					msg = "empty"
				}
				fail(KindMissing, msg, nil)
			}
			continue
		}
		if v == "" { // allowEmpty: valid, no type checks
			continue
		}
		inherent := fromFile || IsSecret(r)
		secret := inherent || opt.Hide[x]
		if msg := r.Validate(v); msg != "" {
			if secret && !inherent { // hidden only because .env expansion built it
				msg = "value hidden (built by .env expansion): " + msg
			} else {
				msg = Describe(r, secret, v, msg)
			}
			var def *string
			if r.Default != nil && !inherent && r.Type != "list" && !freeForm(r) {
				if shown, why := redact(r, *r.Default); why == "" {
					msg += " (default: " + quote(shown) + ")"
					def = &shown
				}
			}
			fail(KindInvalid, msg, def)
			continue
		}
		if opt.Normalize {
			out := v
			switch {
			case r.Type == "bool" && !r.Strict:
				if b, ok := schema.ParseBool(v); ok {
					out = strconv.FormatBool(b)
				}
			case r.Type == "enum" && r.CI:
				if m, ok := r.Member(v); ok {
					out = m
				}
			}
			if out != env[x] || fromFile {
				res.Set[x] = out
			}
		}
	}
	return res
}
