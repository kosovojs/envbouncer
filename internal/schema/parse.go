package schema

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Expr is an untyped type expression: TYPE [ '(' args ')' ].
type Expr struct {
	Type string
	Args []Arg // nil when there are no parens or the parens are empty
}

// Arg is one stage-1 token.
type Arg struct {
	Key    string // option name when written IDENT=value, else ""
	Value  string // bare text (surrounding whitespace trimmed) or quoted content; "" when Sub != nil
	Quoted bool   // value was written in '…' or "…"
	Sub    *Expr  // value was written as TYPE(...)
}

// ParseRule parses an inline rule "NAME[?]: typeexpr".
func ParseRule(s string) (name string, optional bool, e Expr, err error) {
	head, rest, ok := strings.Cut(s, ":")
	if !ok {
		return "", false, Expr{}, fmt.Errorf("invalid rule %q: want NAME: type", s)
	}
	name, optional = strings.CutSuffix(head, "?")
	if !validName(name) {
		return "", false, Expr{}, fmt.Errorf("invalid rule %q: bad variable name %q", s, name)
	}
	e, err = ParseExpr(rest)
	if err != nil {
		return "", false, Expr{}, fmt.Errorf("%s: %w", name, err)
	}
	return name, optional, e, nil
}

// ParseExpr parses a typeexpr; surrounding whitespace is ignored.
func ParseExpr(s string) (Expr, error) {
	p := &parser{s: strings.Trim(s, ws)}
	e, err := p.expr()
	if err != nil {
		return Expr{}, err
	}
	if p.i < len(p.s) {
		return Expr{}, fmt.Errorf("unexpected %q after type", p.s[p.i:])
	}
	return e, nil
}

// validName reports whether s matches [A-Za-z_][A-Za-z0-9_]*.
func validName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return s != ""
}

// parser is a recursive-descent parser; the grammar is ASCII, so it indexes bytes.
type parser struct {
	s     string
	i     int
	depth int
}

const ws = " \t\r\n" // the one whitespace set, for skipping and trimming

// ponytail: depth cap; spec only needs list(of=T(...)). Also bounds error re-wrapping.
const maxDepth = 8

func (p *parser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func (p *parser) skipWS() {
	for p.i < len(p.s) && strings.IndexByte(ws, p.s[p.i]) >= 0 {
		p.i++
	}
}

// ident consumes [a-z][a-zA-Z0-9-]* and returns it ("" if none).
func (p *parser) ident() string {
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c >= 'a' && c <= 'z' || p.i > start && (c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			p.i++
			continue
		}
		break
	}
	return p.s[start:p.i]
}

func (p *parser) expr() (Expr, error) {
	if p.depth++; p.depth > maxDepth {
		return Expr{}, fmt.Errorf("nesting too deep")
	}
	defer func() { p.depth-- }()
	t := p.ident()
	if t == "" {
		if p.i >= len(p.s) {
			return Expr{}, fmt.Errorf("missing type")
		}
		return Expr{}, fmt.Errorf("bad type at %q", p.s[p.i:])
	}
	e := Expr{Type: t}
	if p.peek() != '(' {
		return e, nil
	}
	p.i++
	p.skipWS()
	if p.peek() == ')' {
		p.i++
		return e, nil
	}
	for {
		a, err := p.arg()
		if err != nil {
			return Expr{}, fmt.Errorf("in %s(...): %w", t, err)
		}
		e.Args = append(e.Args, a)
		p.skipWS()
		switch c := p.peek(); {
		case c == ',':
			p.i++
		case c == ')':
			p.i++
			return e, nil
		case p.i >= len(p.s):
			return Expr{}, fmt.Errorf("missing ')' to close %s(", t)
		default:
			r, _ := utf8.DecodeRuneInString(p.s[p.i:])
			return Expr{}, fmt.Errorf("unexpected %q in %s(...), want ',' or ')'", string(r), t)
		}
	}
}

func (p *parser) arg() (Arg, error) {
	var a Arg
	p.skipWS()
	// Optional IDENT= prefix.
	save := p.i
	if k := p.ident(); k != "" && p.peek() == '=' {
		a.Key = k
		p.i++
		p.skipWS()
	} else {
		p.i = save
	}
	switch c := p.peek(); c {
	case '\'', '"':
		end := strings.IndexByte(p.s[p.i+1:], c)
		if end < 0 {
			return a, fmt.Errorf("unterminated quote %s", string(c))
		}
		a.Value, a.Quoted = p.s[p.i+1:p.i+1+end], true
		p.i += end + 2
		return a, nil
	}
	// Nested TYPE(...)?
	save = p.i
	if p.ident() != "" && p.peek() == '(' {
		p.i = save
		sub, err := p.expr()
		if err != nil {
			return a, err
		}
		a.Sub = &sub
		return a, nil
	}
	p.i = save
	// Bare: up to ',' or ')'.
	for p.i < len(p.s) && p.s[p.i] != ',' && p.s[p.i] != ')' {
		if c := p.s[p.i]; c == '(' || c == '\'' || c == '"' {
			return a, fmt.Errorf("unexpected %q in unquoted value %q", string(c), strings.Trim(p.s[save:], ws))
		} else if c < ' ' && strings.IndexByte(ws, c) < 0 || c == 0x7f {
			return a, fmt.Errorf("unexpected control character %q in value", string(rune(c)))
		}
		p.i++
	}
	a.Value = strings.Trim(p.s[save:p.i], ws)
	if a.Value == "" {
		if a.Key != "" {
			return a, fmt.Errorf("empty value for %q (use '' for an empty string)", a.Key)
		}
		return a, fmt.Errorf("empty argument")
	}
	return a, nil
}
