package schema

import (
	"reflect"
	"strings"
	"testing"
)

func a(k, v string) Arg { return Arg{Key: k, Value: v} }
func q(k, v string) Arg { return Arg{Key: k, Value: v, Quoted: true} }

func TestParseRule(t *testing.T) {
	tests := []struct {
		in   string
		name string
		opt  bool
		want Expr
	}{
		{"PORT: port(min=1024)", "PORT", false, Expr{"port", []Arg{a("min", "1024")}}},
		{"LOG_LEVEL?: enum(debug, info, warn, error, ci)", "LOG_LEVEL", true, Expr{"enum", []Arg{a("", "debug"), a("", "info"), a("", "warn"), a("", "error"), a("", "ci")}}},
		{`API_KEY: string(min=32, pattern="^sk_", secret)`, "API_KEY", false, Expr{"string", []Arg{a("min", "32"), q("pattern", "^sk_"), a("", "secret")}}},
		{`ALLOWED_HOSTS: list(of=host, sep=",")`, "ALLOWED_HOSTS", false, Expr{"list", []Arg{a("of", "host"), q("sep", ",")}}},
		{"FEATURE_X: bool(strict)", "FEATURE_X", false, Expr{"bool", []Arg{a("", "strict")}}},
		{"X: list(of=port(min=1024), sep=';')", "X", false, Expr{"list", []Arg{{Key: "of", Sub: &Expr{"port", []Arg{a("min", "1024")}}}, q("sep", ";")}}},
		{"X:string", "X", false, Expr{Type: "string"}},
		{"X:   port  ", "X", false, Expr{Type: "port"}},
		{"X: port()", "X", false, Expr{Type: "port"}},
		{"X: enum( a , b c )", "X", false, Expr{"enum", []Arg{a("", "a"), a("", "b c")}}},
		{"X: enum('ci', prod)", "X", false, Expr{"enum", []Arg{q("", "ci"), a("", "prod")}}},
		{`X: string(pattern='^\d{1,3}$')`, "X", false, Expr{"string", []Arg{q("pattern", `^\d{1,3}$`)}}},
		{`X: string(pattern='a|b', desc="it's")`, "X", false, Expr{"string", []Arg{q("pattern", "a|b"), q("desc", "it's")}}},
		{"X: url(schemes=http|https)", "X", false, Expr{"url", []Arg{a("schemes", "http|https")}}},
		{"X: string(default=a=b)", "X", false, Expr{"string", []Arg{a("default", "a=b")}}},
		{"_x9?: postgres-url(db)", "_x9", true, Expr{"postgres-url", []Arg{a("", "db")}}},
	}
	for _, tt := range tests {
		name, opt, e, err := ParseRule(tt.in)
		if err != nil || name != tt.name || opt != tt.opt || !reflect.DeepEqual(e, tt.want) {
			t.Errorf("ParseRule(%q) = %q %v %+v %v; want %q %v %+v", tt.in, name, opt, e, err, tt.name, tt.opt, tt.want)
		}
	}
}

func TestParseRuleErrors(t *testing.T) {
	tests := []struct{ in, prefix string }{
		{"PORT port", ""}, {"1X: int", ""}, {"X-Y: int", ""}, {"X : int", ""}, {"X?", ""},
		{"X: ", "X: "}, {"X: Port", "X: "}, {"X: port (min=1)", "X: "}, {"X: port(min=1", "X: "},
		{"X: port(min=1))", "X: "}, {"X: int junk", "X: "}, {"X: enum(a,,b)", "X: "}, {"X: enum(a,)", "X: "},
		{"X: string(min=)", "X: "}, {"X: enum(a'b)", "X: "}, {"X: string(pattern='abc)", "X: "},
		{`X: string(pattern="x"y)`, "X: "}, {"X: list(of=port(min=1)", "X: "},
	}
	for _, tt := range tests {
		_, _, _, err := ParseRule(tt.in)
		if err == nil || !strings.HasPrefix(err.Error(), tt.prefix) {
			t.Errorf("ParseRule(%q) err = %v; want error with prefix %q", tt.in, err, tt.prefix)
		}
	}
}

func TestParseExpr(t *testing.T) {
	e, err := ParseExpr("  port(min=1)  ")
	if err != nil || !reflect.DeepEqual(e, Expr{"port", []Arg{a("min", "1")}}) {
		t.Errorf("got %+v %v", e, err)
	}
	if _, err := ParseExpr(""); err == nil {
		t.Error("empty expr: want error")
	}
}

func TestParseErrorMessages(t *testing.T) {
	tests := []struct{ in, want string }{
		{"port('a'é)", `"é"`},
		{"port(\vmin=1)", `control character`},
		{strings.Repeat("list(of=", 10) + "port" + strings.Repeat(")", 10), "nesting too deep"},
	}
	for _, tt := range tests {
		_, err := ParseExpr(tt.in)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("ParseExpr(%q) err = %v; want containing %q", tt.in, err, tt.want)
		}
	}
	// depth 8 is still fine.
	if _, err := ParseExpr(strings.Repeat("list(of=", 7) + "port" + strings.Repeat(")", 7)); err != nil {
		t.Errorf("depth 8: %v", err)
	}
}
