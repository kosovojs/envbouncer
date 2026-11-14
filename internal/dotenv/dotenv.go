// Package dotenv parses .env files (compose-style semantics). It never
// executes anything and never reads the process environment.
package dotenv

import (
	"fmt"
	"strings"
)

type Entry struct {
	Key, Value string
	Line       int // line where the key starts (1-based)
}

type Finding struct {
	Key  string
	Line int
	Kind string // "duplicate" or "bad-key"
}

// ParseError never contains file content.
type ParseError struct {
	Line int
	Msg  string
}

func (e *ParseError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

func isStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isName(c byte) bool  { return isStart(c) || c >= '0' && c <= '9' }

// nameRun returns the end of the [A-Za-z_][A-Za-z0-9_]* run starting at i (i if none).
func nameRun(s string, i int) int {
	if i >= len(s) || !isStart(s[i]) {
		return i
	}
	for i < len(s) && isName(s[i]) {
		i++
	}
	return i
}

// expand handles the '$' at s[i]; returns the text, the next index and an error message.
func expand(s string, i int, vars map[string]string) (string, int, string) {
	if i+1 >= len(s) {
		return "$", i + 1, ""
	}
	if e := nameRun(s, i+1); e > i+1 {
		return vars[s[i+1:e]], e, ""
	}
	if s[i+1] != '{' {
		return "$", i + 1, ""
	}
	e := nameRun(s, i+2)
	if e == i+2 {
		if e >= len(s) {
			return "", 0, `unterminated "${"`
		}
		return "", 0, "invalid variable name in expansion"
	}
	name := s[i+2 : e]
	if e >= len(s) {
		return "", 0, `unterminated "${"`
	}
	if s[e] == '}' {
		return vars[name], e + 1, ""
	}
	colon := s[e] == ':'
	d := e
	if colon {
		d++
	}
	if d >= len(s) {
		return "", 0, `unterminated "${"`
	}
	if s[d] != '-' {
		return "", 0, "unsupported expansion form"
	}
	end := strings.IndexByte(s[d+1:], '}')
	if end < 0 {
		return "", 0, `unterminated "${"`
	}
	def := s[d+1 : d+1+end]
	for k := 0; k+1 < len(def); k++ {
		if def[k] == '$' && (isStart(def[k+1]) || def[k+1] == '{') {
			return "", 0, "nested expansion in default"
		}
	}
	// ponytail: default is literal text, so "$1" / "$-" inside it stay as-is.
	v, set := vars[name]
	if !set || colon && v == "" {
		v = def
	}
	return v, d + 1 + end + 1, ""
}

func expandAll(s string, vars map[string]string) (string, string) {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		v, n, msg := expand(s, i, vars)
		if msg != "" {
			return "", msg
		}
		b.WriteString(v)
		i = n
	}
	return b.String(), ""
}

// Parse returns every valid-key entry in file order (duplicates included; callers let the last win),
// plus findings. A parse error is returned as *ParseError.
func Parse(data []byte) ([]Entry, []Finding, error) {
	s := strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
	vars := map[string]string{}
	var entries []Entry
	var findings []Finding
	line := 1
	for i := 0; i < len(s); {
		start := line
		end := len(s)
		if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
			end = i + n
		}
		t := strings.TrimLeft(s[i:end], " \t")
		fail := func(msg string) ([]Entry, []Finding, error) { return nil, nil, &ParseError{start, msg} }
		if t == "" || t[0] == '#' {
			i, line = end+1, line+1
			continue
		}
		eq := strings.IndexByte(t, '=')
		if eq < 0 {
			return fail(`missing "="`)
		}
		key := strings.TrimSpace(t[:eq])
		if len(key) > 6 && key[:6] == "export" && (key[6] == ' ' || key[6] == '\t') {
			key = strings.TrimSpace(key[6:])
		}
		vstart := end - len(t) + eq + 1
		p := vstart
		for p < end && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		var val, msg string
		after := end
		switch {
		case p < end && s[p] == '\'':
			q := strings.IndexByte(s[p+1:], '\'')
			if q < 0 {
				return fail("unterminated single quote")
			}
			val, after = s[p+1:p+1+q], p+1+q+1
		case p < end && s[p] == '"':
			var b strings.Builder
			j := p + 1
			for ; j < len(s) && s[j] != '"'; j++ {
				switch s[j] {
				case '\\':
					j++
					esc := map[byte]string{'n': "\n", 'r': "\r", 't': "\t", '"': `"`, '\\': `\`, '$': "$"}
					r, ok := "", false
					if j < len(s) {
						r, ok = esc[s[j]]
					}
					if !ok {
						return fail("unknown escape sequence")
					}
					b.WriteString(r)
				case '$':
					v, n, m := expand(s, j, vars)
					if m != "" {
						return fail(m)
					}
					b.WriteString(v)
					j = n - 1
				default:
					b.WriteByte(s[j])
				}
			}
			if j >= len(s) {
				return fail("unterminated double quote")
			}
			val, after = b.String(), j+1
		default:
			raw := s[vstart:end]
			for k := 1; k < len(raw); k++ {
				if raw[k] == '#' && (raw[k-1] == ' ' || raw[k-1] == '\t') {
					raw = raw[:k]
					break
				}
			}
			if val, msg = expandAll(strings.TrimSpace(raw), vars); msg != "" {
				return fail(msg)
			}
		}
		if p < end && (s[p] == '\'' || s[p] == '"') {
			le := len(s)
			if n := strings.IndexByte(s[after:], '\n'); n >= 0 {
				le = after + n
			}
			if tail := strings.TrimLeft(s[after:le], " \t"); tail != "" && (tail[0] != '#' || len(tail) == le-after) {
				return fail("unexpected characters after closing quote")
			}
			after = le
		}
		if key == "" || !isStart(key[0]) || nameRun(key, 0) != len(key) {
			findings = append(findings, Finding{key, start, "bad-key"})
		} else {
			entries = append(entries, Entry{key, val, start})
			vars[key] = val
		}
		line += strings.Count(s[i:after], "\n") + 1
		i = after + 1
	}
	count := map[string]int{}
	for _, e := range entries {
		count[e.Key]++
	}
	for _, e := range entries {
		if count[e.Key] > 1 {
			findings = append(findings, Finding{e.Key, e.Line, "duplicate"})
		}
	}
	return entries, findings, nil
}
