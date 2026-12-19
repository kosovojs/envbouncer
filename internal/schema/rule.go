package schema

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rule is a validated, fully interpreted rule for one variable.
type Rule struct {
	Name       string
	Type       string  // as written: "port", "postgres-url", …
	Optional   bool    // '?', required: false, or default set
	Default    *string // never injected or validated; shown in invalid-value messages of non-secret vars (Task 6)
	Secret     *bool   // nil = detect by name (Task 5)
	AllowEmpty bool
	Desc       string
	NoFile     bool     // file=false
	Min, Max   *int64   // int, port (always set), string (runes), list (count), duration (ns)
	MinF, MaxF *float64 // number
	Pattern    *regexp.Regexp
	StartsWith string
	EndsWith   string
	Strict     bool     // bool
	CI         bool     // enum
	DB         bool     // postgres-url, mysql-url
	Exists     bool     // path (also set by kind)
	Values     []string // enum members as written
	Schemes    []string // url family, lowercased; nil = any scheme
	NoHost     bool     // url host=false
	Version    int      // ip: 4|6, uuid: 1..8; 0 = any
	Of         *Rule    // list element rule (never nil for list; Name = list's Name)
	Sep        string   // list; default ","
	Kind       string   // path: "", "file", "dir"
}

type optKind int

const (
	kBool    optKind = iota // true | false
	kInt                    // int64
	kNat                    // int64 >= 0
	kFloat                  // number syntax
	kDur                    // duration with unit, stored as ns
	kStr                    // any string
	kRegex                  // RE2
	kSchemes                // a|b|c
	kOf                     // type expression
)

type typeSpec struct {
	opts   map[string]optKind
	preset func(r *Rule)
}

type opts = map[string]optKind

var schemeRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`) // RFC 3986 scheme

var genericOpts = opts{"secret": kBool, "default": kStr, "allowEmpty": kBool, "desc": kStr, "file": kBool}

// bareFlags may be written without "=true".
var bareFlags = map[string]bool{"secret": true, "strict": true, "ci": true, "exists": true, "db": true, "allowEmpty": true}

func withSchemes(s ...string) func(*Rule) { return func(r *Rule) { r.Schemes = slices.Clone(s) } }

var types = map[string]typeSpec{
	"string": {opts: opts{"min": kNat, "max": kNat, "pattern": kRegex, "startsWith": kStr, "endsWith": kStr}},
	"int":    {opts: opts{"min": kInt, "max": kInt}},
	"number": {opts: opts{"min": kFloat, "max": kFloat}},
	"bool":   {opts: opts{"strict": kBool}},
	"enum":   {opts: opts{"ci": kBool}},
	"port": {opts: opts{"min": kInt, "max": kInt}, preset: func(r *Rule) {
		r.Min, r.Max = new(int64(1)), new(int64(65535))
	}},
	"url":          {opts: opts{"schemes": kSchemes, "host": kBool}},
	"postgres-url": {opts: opts{"schemes": kSchemes, "host": kBool, "db": kBool}, preset: withSchemes("postgres", "postgresql")},
	"mysql-url":    {opts: opts{"schemes": kSchemes, "host": kBool, "db": kBool}, preset: withSchemes("mysql")},
	"redis-url":    {opts: opts{"schemes": kSchemes, "host": kBool}, preset: withSchemes("redis", "rediss")},
	"amqp-url":     {opts: opts{"schemes": kSchemes, "host": kBool}, preset: withSchemes("amqp", "amqps")},
	"email":        {},
	"host":         {},
	"json":         {},
	"ip":           {opts: opts{"version": kInt}},
	"duration":     {opts: opts{"min": kDur, "max": kDur}},
	"uuid":         {opts: opts{"version": kInt}},
	"list":         {opts: opts{"of": kOf, "sep": kStr, "min": kNat, "max": kNat}},
	"path":         {opts: opts{"exists": kBool, "kind": kStr}},
}

// Build interprets a stage-1 Expr (stage 2): applies preset defaults, then options.
func Build(name string, optional bool, e Expr) (*Rule, error) {
	errf := func(f string, a ...any) error { return fmt.Errorf("%s: %s", name, fmt.Sprintf(f, a...)) }
	ts, ok := types[e.Type]
	if !ok {
		return nil, errf("unknown type %q", e.Type)
	}
	r := &Rule{Name: name, Type: e.Type, Optional: optional}
	if ts.preset != nil {
		ts.preset(r)
	}
	if e.Type == "list" {
		r.Sep = ","
		r.Of, _ = Build(name, false, Expr{Type: "string"})
	}
	seen := map[string]bool{}
	for _, a := range e.Args {
		key := a.Key
		if e.Type != "enum" && key == "" && !a.Quoted && a.Sub == nil && bareFlags[a.Value] {
			_, own := ts.opts[a.Value]
			if _, gen := genericOpts[a.Value]; own || gen {
				key = a.Value
				a = Arg{Value: "true"}
			}
		}
		if key == "" {
			if e.Type != "enum" {
				tok := a.Value
				if a.Sub != nil {
					tok = a.Sub.Type
				}
				return nil, errf("unexpected value %q: only enum takes positional values, not %s", tok, e.Type)
			}
			if a.Sub != nil {
				return nil, errf("enum member cannot be a nested type")
			}
			if !a.Quoted && strings.Contains(a.Value, "=") {
				return nil, errf("enum member %q contains \"=\": quote it, or write an option as name=value with no space before \"=\"", a.Value)
			}
			for _, v := range r.Values {
				if v == a.Value {
					return nil, errf("duplicate enum member %q", v)
				}
			}
			r.Values = append(r.Values, a.Value)
			continue
		}
		k, ok := ts.opts[key]
		if !ok {
			if k, ok = genericOpts[key]; !ok {
				return nil, errf("unknown option %q for type %s", key, e.Type)
			}
		}
		if seen[key] {
			return nil, errf("duplicate option %q", key)
		}
		seen[key] = true
		if err := r.set(key, k, a); err != nil {
			return nil, errf("option %q: %v", key, err)
		}
	}
	if r.Kind != "" {
		for _, a := range e.Args {
			if a.Key == "exists" && a.Value == "false" {
				return nil, errf("kind implies exists; exists=false not allowed")
			}
		}
	}
	if r.CI {
		seenCI := map[string]bool{}
		for _, v := range r.Values {
			f := foldASCII(v)
			if seenCI[f] {
				return nil, errf("duplicate enum member %q (ci)", v)
			}
			seenCI[f] = true
		}
	}
	if e.Type == "enum" && len(r.Values) == 0 {
		return nil, errf("enum needs at least one member")
	}
	if r.Min != nil && r.Max != nil && *r.Min > *r.Max || r.MinF != nil && r.MaxF != nil && *r.MinF > *r.MaxF {
		return nil, errf("min greater than max")
	}
	return r, nil
}

// set parses one option value by kind and stores it. Errors are unprefixed.
func (r *Rule) set(name string, k optKind, a Arg) error {
	if k == kOf {
		var sub Expr
		if a.Sub != nil {
			sub = *a.Sub
		} else {
			var err error
			if sub, err = ParseExpr(a.Value); err != nil {
				return err
			}
		}
		of, err := Build(r.Name, false, sub)
		r.Of = of
		if err != nil {
			return errors.New(strings.TrimPrefix(err.Error(), r.Name+": "))
		}
		if of.Default != nil || of.AllowEmpty || of.Desc != "" || of.NoFile {
			return errors.New("default, allowEmpty, desc and file have no effect inside of=; set them on the list")
		}
		return nil
	}
	if a.Sub != nil {
		return fmt.Errorf("does not take a nested type")
	}
	v := a.Value
	switch k {
	case kBool:
		if v != "true" && v != "false" {
			return fmt.Errorf("must be true or false")
		}
		b := v == "true"
		switch name {
		case "secret":
			r.Secret = &b
		case "strict":
			r.Strict = b
		case "ci":
			r.CI = b
		case "exists":
			r.Exists = b
		case "db":
			r.DB = b
		case "allowEmpty":
			r.AllowEmpty = b
		case "host":
			r.NoHost = !b
		case "file":
			r.NoFile = !b
		}
	case kInt, kNat, kDur:
		var n int64
		var ok bool
		if k == kDur {
			var d time.Duration
			if d, ok = parseDuration(v); !ok {
				return fmt.Errorf("not a duration (unit required, e.g. 30s)")
			}
			n = int64(d)
		} else if n, ok = parseInt(v); !ok {
			return fmt.Errorf("not an integer")
		} else if k == kNat && n < 0 {
			return fmt.Errorf("must not be negative")
		}
		switch name {
		case "min", "max":
			if r.Type == "port" && (n < 1 || n > 65535) {
				return fmt.Errorf("must be within 1..65535")
			}
			if name == "min" {
				r.Min = &n
			} else {
				r.Max = &n
			}
		case "version":
			if r.Type == "ip" && n != 4 && n != 6 {
				return fmt.Errorf("must be 4 or 6")
			}
			if r.Type == "uuid" && (n < 1 || n > 8) {
				return fmt.Errorf("must be within 1..8")
			}
			r.Version = int(n)
		}
	case kFloat:
		f, ok := parseFloat(v)
		if !ok {
			return fmt.Errorf("not a number")
		}
		if name == "min" {
			r.MinF = &f
		} else {
			r.MaxF = &f
		}
	case kStr:
		switch name {
		case "default":
			r.Default, r.Optional = &v, true
		case "desc":
			r.Desc = v
		case "startsWith":
			r.StartsWith = v
		case "endsWith":
			r.EndsWith = v
		case "sep":
			if v == "" {
				return fmt.Errorf("must not be empty")
			}
			r.Sep = v
		case "kind":
			if v != "file" && v != "dir" {
				return fmt.Errorf("must be file or dir")
			}
			r.Kind, r.Exists = v, true
		}
	case kRegex:
		re, err := regexp.Compile(v)
		if err != nil {
			return fmt.Errorf("invalid regex: %v", err)
		}
		r.Pattern = re
	case kSchemes:
		parts := strings.Split(v, "|")
		for i, p := range parts {
			if p == "" {
				return fmt.Errorf("empty scheme")
			}
			if !schemeRE.MatchString(p) {
				return fmt.Errorf("invalid scheme %q", p)
			}
			parts[i] = strings.ToLower(p)
		}
		r.Schemes = parts
	}
	return nil
}

// parseInt accepts -?(0|[1-9][0-9]*) that fits int64.
func parseInt(s string) (int64, bool) {
	d := strings.TrimPrefix(s, "-")
	if d == "" || len(d) > 1 && d[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(d); i++ {
		if d[i] < '0' || d[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// parseFloat accepts decimal floats only: no NaN/Inf, hex, or underscores.
func parseFloat(s string) (float64, bool) {
	if strings.ContainsAny(s, "xX_") {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// parseDuration is time.ParseDuration but rejects the unitless zero forms.
func parseDuration(s string) (time.Duration, bool) {
	if s == "0" || s == "-0" || s == "+0" {
		return 0, false
	}
	d, err := time.ParseDuration(s)
	return d, err == nil
}
