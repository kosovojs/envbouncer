package check

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kosovojs/envbouncer/internal/schema"
)

const (
	KindMissing        = "missing"
	KindInvalid        = "invalid"
	KindDuplicate      = "duplicate"
	KindBadKey         = "bad-key"
	KindFileConflict   = "file-conflict"
	KindFileUnreadable = "file-unreadable"
)

type Problem struct {
	Var     string  `json:"var"`
	Type    string  `json:"type,omitempty"`
	Kind    string  `json:"kind"`
	Message string  `json:"message"`
	Default *string `json:"default,omitempty"` // invalid problems of non-secret vars that have a default
	Source  string  `json:"source,omitempty"`
	Line    int     `json:"line,omitempty"`
}

type Report struct {
	OK       bool      `json:"ok"`
	WarnOnly bool      `json:"warnOnly"`
	Checked  int       `json:"checked"`
	Problems []Problem `json:"problems"` // written as [] when empty
}

const maxShown = 60

var secretWords = map[string]bool{
	"password": true, "passwd": true, "pass": true, "pwd": true, "secret": true, "token": true, "key": true,
	"apikey": true, "credential": true, "credentials": true, "auth": true, "private": true, "salt": true,
	"passphrase": true, "passcode": true,
}

var urlTypes = map[string]bool{"url": true, "postgres-url": true, "mysql-url": true, "redis-url": true, "amqp-url": true}

var secretSuffixes = []string{"password", "passphrase", "secret", "token", "apikey", "secretkey"}

// secretName: lowercased; a word (split on _ - .) is a secret word, ignoring trailing digits and a plural "s"
// (API_KEY2, TOKENS); or the whole name, likewise trimmed, ends in a secret suffix (SSLPASSWORD, ACCESSTOKEN).
func secretName(name string) bool {
	trim := func(w string) string { return strings.TrimRight(w, "0123456789") }
	name = strings.ToLower(name)
	if whole := trim(name); slices.ContainsFunc(secretSuffixes, func(s string) bool {
		return strings.HasSuffix(whole, s) || strings.HasSuffix(whole, s+"s")
	}) {
		return true
	}
	return slices.ContainsFunc(strings.FieldsFunc(name, func(c rune) bool { return c == '_' || c == '-' || c == '.' }),
		func(w string) bool { w = trim(w); return secretWords[w] || secretWords[strings.TrimSuffix(w, "s")] })
}

// IsSecret: explicit option wins, else name words. A list is also secret if its element rule is explicitly secret.
func IsSecret(r *schema.Rule) bool {
	var s bool
	if r.Secret != nil {
		s = *r.Secret
	} else {
		s = secretName(r.Name)
	}
	return s || r.Of != nil && r.Of.Secret != nil && *r.Of.Secret
}

// cut keeps the first 60 runes of s and reports whether anything was dropped.
func cut(s string) (kept, ellipsis string) {
	n := 0
	for i := range s {
		if n == maxShown {
			return s[:i], "…"
		}
		n++
	}
	return s, ""
}

// quote: first 60 runes, strconv.Quote'd (control chars escaped), "…" appended if cut.
func quote(s string) string {
	c, e := cut(s)
	return strconv.Quote(c) + e
}

// credLike: a ":" before the last "@", in s or after lenient percent-decoding of
// every %HH, up to 4 layers (so stray "%" or multiple encoding can't dodge it).
func credLike(s string) bool {
	for range 4 {
		if i := strings.LastIndex(s, "@"); i >= 0 && strings.Contains(s[:i], ":") {
			return true
		}
		d := unescapeOnce(s)
		if d == s {
			return false
		}
		s = d
	}
	return true // ponytail: >4 encoding layers, hide rather than keep decoding
}

// unescapeOnce decodes every well-formed %HH once and leaves anything else as is.
func unescapeOnce(s string) string {
	hex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok := hex(s[i+1]); ok {
				if lo, ok := hex(s[i+2]); ok {
					b.WriteByte(hi<<4 | lo)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// redact returns the displayable form of value (URLs: scheme://[****@]host only), or why!="" if it cannot be shown safely.
func redact(r *schema.Rule, value string) (shown, why string) {
	shown = value
	if urlTypes[r.Type] || strings.Contains(value, "://") || strings.HasPrefix(value, "//") {
		u, err := url.Parse(value)
		if err != nil {
			return "", "unparseable URL"
		}
		if u.User == nil && strings.Contains(value, "@") { // '@' not parsed as userinfo: a username or password landed in scheme/opaque/host
			return "", "possible credentials"
		}
		if strings.Count(value, "@") > 1 { // a second raw '@': the userinfo boundary is ambiguous, so "host" may be password text
			return "", "possible credentials"
		}
		if u.Scheme != "" {
			// ponytail: only scheme://host is ever shown; userinfo, path, query and fragment can all carry tokens.
			if u.Opaque != "" {
				return u.Scheme + ":…", ""
			}
			if u.Host == "" {
				shown = u.Scheme + ":/…"
				return shown, ""
			}
			shown = u.Scheme + "://"
			if u.User != nil {
				shown += "****@"
			}
			shown += u.Host
			if strings.TrimPrefix(u.EscapedPath(), "/") != "" || u.RawQuery != "" || u.Fragment != "" {
				shown += "/…"
			}
			return shown, ""
		}
		// no scheme: nothing in the value is known to be safe (keyword DSNs, "cmd https://…/token", "//host/…")
		return "", "no URL scheme"
	}
	if credLike(value) { // DSN-style user:pw@host
		return "", "possible credentials"
	}
	return shown, ""
}

// freeForm: string and json values (and their defaults) are shown only when the rule says secret=false.
func freeForm(r *schema.Rule) bool {
	return (r.Type == "string" || r.Type == "json") && r.Secret == nil
}

// Describe builds the message for an invalid value: value rendering + " " + msg, or a hidden marker.
func Describe(r *schema.Rule, secret bool, value, msg string) string {
	if secret {
		return "value hidden (secret): " + msg
	}
	if r.Type == "list" {
		return msg
	}
	if freeForm(r) {
		// ponytail: free-form types hold the credentials no heuristic recognises; the schema author opts in to display
		return "value hidden (set secret=false to show): " + msg
	}
	shown, why := redact(r, value)
	switch {
	case why == "unparseable URL" && msg == "unparseable URL":
		return "value hidden (" + why + ")"
	case why != "":
		return "value hidden (" + why + "): " + msg
	}
	return quote(shown) + " " + msg
}

func group(kind string) int {
	switch kind {
	case KindMissing:
		return 0
	case KindDuplicate, KindBadKey:
		return 2
	}
	return 1
}

// sorted returns a sorted copy.
func sorted(ps []Problem) []Problem {
	out := slices.Clone(ps)
	name := func(p Problem) string { // bad-key text is hidden: never order by it
		if p.Kind == KindBadKey {
			return ""
		}
		return p.Var
	}
	slices.SortStableFunc(out, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(group(a.Kind), group(b.Kind)), cmp.Compare(name(a), name(b)), cmp.Compare(a.Line, b.Line))
	})
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func WriteText(w io.Writer, rep Report, schemaPath string, color bool) {
	if len(rep.Problems) == 0 {
		fmt.Fprintf(w, "envbouncer: ok (%s checked)\n", plural(rep.Checked, "var"))
		return
	}
	ps := sorted(rep.Problems)
	names, types := make([]string, len(ps)), make([]string, len(ps))
	nameW, typeW := 0, 0
	for i, p := range ps {
		names[i], types[i] = p.Var, p.Type
		if p.Kind == KindBadKey {
			names[i] = "(invalid key)" // raw file text, may hold secrets: never printed
		}
		if group(p.Kind) == 2 {
			types[i] = fmt.Sprintf("%s:%d", p.Source, p.Line)
		}
		nameW, typeW = max(nameW, len([]rune(names[i]))), max(typeW, len([]rune(types[i])))
	}
	const maxCol = 40 // longer cells overflow their column instead of padding every row
	nameW, typeW = min(nameW, maxCol), min(typeW, maxCol)
	var parts []string
	if schemaPath != "" {
		parts = append(parts, "schema: "+schemaPath)
	}
	if rep.WarnOnly {
		parts = append(parts, "warn-only, continuing")
	}
	fmt.Fprintf(w, "envbouncer: %s", plural(len(ps), "problem"))
	if len(parts) > 0 {
		fmt.Fprintf(w, " (%s)", strings.Join(parts, "; "))
	}
	fmt.Fprint(w, "\n\n")
	headers := [3]string{"missing", "invalid", "env file"}
	last := -1
	for i, p := range ps {
		if g := group(p.Kind); g != last {
			last = g
			if color {
				fmt.Fprintf(w, "\x1b[1m%s\x1b[0m\n", headers[g])
			} else {
				fmt.Fprintln(w, headers[g])
			}
		}
		fmt.Fprintf(w, "  %-*s  %-*s  %s\n", nameW, names[i], typeW, types[i], p.Message)
	}
}

func WriteJSON(w io.Writer, rep Report) error {
	rep.Problems = sorted(rep.Problems) // a copy; may be nil, so normalized below to write []
	if rep.Problems == nil {
		rep.Problems = []Problem{}
	}
	for i := range rep.Problems {
		if p := &rep.Problems[i]; p.Kind == KindBadKey {
			p.Var = "" // raw file text, may hold secrets: never printed
		}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(rep)
}
