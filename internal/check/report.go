package check

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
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
	Var     string `json:"var"`
	Type    string `json:"type,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
	Line    int    `json:"line,omitempty"`
}

type Report struct {
	OK       bool      `json:"ok"`
	WarnOnly bool      `json:"warnOnly"`
	Checked  int       `json:"checked"`
	Problems []Problem `json:"problems"` // written as [] when empty
}

const maxShown = 60

// A var is secret when its lowercased name contains one of these. This errs on the side of
// hiding (MONKEY, AUTHOR); secret=false shows such a var.
var secretWords = []string{"pass", "pwd", "secret", "token", "key", "credential", "auth", "private", "salt"}

// hiddenTypes never show their value: any part of a URL or a list element can carry a credential.
var hiddenTypes = map[string]bool{"list": true, "url": true, "postgres-url": true, "mysql-url": true, "redis-url": true, "amqp-url": true}

// IsSecret: the explicit option wins, else the name decides.
func IsSecret(r *schema.Rule) bool {
	if r.Secret != nil {
		return *r.Secret
	}
	n := strings.ToLower(r.Name)
	return slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(n, w) })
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

// Describe builds the message for an invalid value: the quoted value plus msg, or a hidden marker.
func Describe(r *schema.Rule, fromFile bool, value, msg string) string {
	free := (r.Type == "string" || r.Type == "json") && r.Secret == nil
	if fromFile || IsSecret(r) || free || hiddenTypes[r.Type] || strings.Contains(value, "@") || strings.Contains(value, "://") {
		return "value hidden: " + msg
	}
	return quote(value) + " " + msg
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
	slices.SortStableFunc(out, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(group(a.Kind), group(b.Kind)), cmp.Compare(a.Var, b.Var), cmp.Compare(a.Line, b.Line))
	})
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func WriteText(w io.Writer, rep Report, schemaPath string) {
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
			names[i] = "(invalid key)"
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
			fmt.Fprintln(w, headers[g])
		}
		fmt.Fprintf(w, "  %-*s  %-*s  %s\n", nameW, names[i], typeW, types[i], p.Message)
	}
}

func WriteJSON(w io.Writer, rep Report) error {
	rep.Problems = sorted(rep.Problems) // a copy; may be nil, so normalized below to write []
	if rep.Problems == nil {
		rep.Problems = []Problem{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(rep)
}
