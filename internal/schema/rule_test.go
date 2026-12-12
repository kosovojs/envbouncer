package schema

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func mustRule(t *testing.T, s string) *Rule {
	t.Helper()
	name, opt, e, err := ParseRule(s)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Build(name, opt, e)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBuild(t *testing.T) {
	tests := []struct {
		in string
		ok func(r *Rule) bool
	}{
		{"P: port(min=1024)", func(r *Rule) bool { return *r.Min == 1024 && *r.Max == 65535 }},
		{"E: enum('a=b', c)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"a=b", "c"}) }},
		{"P: port", func(r *Rule) bool { return *r.Min == 1 && *r.Max == 65535 }},
		{"D: postgres-url", func(r *Rule) bool {
			return reflect.DeepEqual(r.Schemes, []string{"postgres", "postgresql"}) && !r.DB
		}},
		{"D: postgres-url(schemes=POSTGRES, db)", func(r *Rule) bool {
			return reflect.DeepEqual(r.Schemes, []string{"postgres"}) && r.DB
		}},
		{"E: enum(debug, 'ci', ci)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"debug", "ci"}) && r.CI }},
		{"E: enum(file, dir)", func(r *Rule) bool { return reflect.DeepEqual(r.Values, []string{"file", "dir"}) }},
		{"S: string(secret=false)", func(r *Rule) bool { return r.Secret != nil && !*r.Secret }},
		{"S: string(secret)", func(r *Rule) bool { return r.Secret != nil && *r.Secret }},
		{"S: string(default=x)", func(r *Rule) bool { return r.Optional && *r.Default == "x" }},
		{"S?: string", func(r *Rule) bool { return r.Optional && r.Default == nil }},
		{"S: string(allowEmpty, file=false, desc='a, b')", func(r *Rule) bool { return r.AllowEmpty && r.NoFile && r.Desc == "a, b" }},
		{`S: string(min=2, max=5, pattern='^a', startsWith=a, endsWith=z)`, func(r *Rule) bool {
			return *r.Min == 2 && *r.Max == 5 && r.Pattern.String() == "^a" && r.StartsWith == "a" && r.EndsWith == "z"
		}},
		{"L: list", func(r *Rule) bool { return r.Of.Type == "string" && r.Sep == "," && r.Of.Name == "L" }},
		{"L: list(of=port(min=1024), sep=';')", func(r *Rule) bool { return r.Of.Type == "port" && *r.Of.Min == 1024 && r.Sep == ";" }},
		{"L: list(of=string(secret))", func(r *Rule) bool { return r.Of.Secret != nil && *r.Of.Secret }},
		{"L: list(of='enum(a, b, ci)')", func(r *Rule) bool { return r.Of.CI && len(r.Of.Values) == 2 }},
		{"T: duration(min=1s, max=1m)", func(r *Rule) bool { return *r.Min == int64(time.Second) && *r.Max == int64(time.Minute) }},
		{"N: number(min=0.5)", func(r *Rule) bool { return *r.MinF == 0.5 && r.MaxF == nil }},
		{"F: path(kind=dir)", func(r *Rule) bool { return r.Kind == "dir" && r.Exists }},
		{"U: url(host=false)", func(r *Rule) bool { return r.NoHost }},
		{"I: ip(version=4)", func(r *Rule) bool { return r.Version == 4 }},
		{"B: bool(strict)", func(r *Rule) bool { return r.Strict }},
	}
	for _, tt := range tests {
		if r := mustRule(t, tt.in); !tt.ok(r) {
			t.Errorf("%s: got %+v", tt.in, r)
		}
	}
}

func TestBuildErrors(t *testing.T) {
	tests := []struct{ in, want string }{
		{"X: nope", `unknown type "nope"`},
		{"X: port(foo=1)", `unknown option "foo"`},
		{"X: string(host=false)", `unknown option "host"`},
		{"X: port(secret, secret=false)", `duplicate option "secret"`},
		{"X: string(a)", "only enum"},
		{"X: bool(file)", "only enum"},
		{"X: string(ci)", "only enum"},
		{"X: enum()", "enum"},
		{"X: enum(a, a)", `duplicate`},
		{"X: enum(a, A, ci)", "duplicate enum member"},
		{"X: enum(a, ci =true)", `unexpected "ci =true"`},
		{"X: url(schemes='https ')", "invalid scheme"},
		{"X: url(schemes=https:)", "invalid scheme"},
		{"X: url(schemes=\u212attp)", "invalid scheme"},
		{"X: bool(strict=yes)", "strict"},
		{"X: int(min=abc)", "min"},
		{"X: int(min=007)", "min"},
		{"X: int(min=5, max=1)", "min greater than max"},
		{"X: port(min=0)", "min"},
		{"X: port(max=70000)", "max"},
		{"X: string(min=-1)", "min"},
		{"X: list(max=-1)", "max"},
		{"X: string(pattern='(')", "pattern"},
		{"X: ip(version=5)", "version"},
		{"X: uuid(version=9)", "version"},
		{"X: path(kind=link)", "kind"},
		{"X: list(of=nope)", `unknown type "nope"`},
		{"X: list(of=string(allowEmpty))", "no effect inside of="},
		{"X: list(of=port(default=80))", "no effect inside of="},
		{"X: list(of=string(desc=d))", "no effect inside of="},
		{"X: list(of=string(file=false))", "no effect inside of="},
		{"X: list(sep='')", "sep"},
		{"X: url(schemes=http||https)", "schemes"},
		{"X: duration(min=30)", "min"},
		{"X: duration(min=0)", "min"},
		{"X: duration(max=-0)", "max"},
		{"X: duration(max=+0)", "max"},
		{"X: string(desc=port(1))", "desc"},
		{"X: path(kind=file, exists=false)", "kind implies exists"},
		{"X: path(exists=false, kind=dir)", "kind implies exists"},
		{"X: string(port(1))", `unexpected value "port"`},
		{"X: list(of=nope)", `X: option "of": unknown type "nope"`},
	}
	for _, tt := range tests {
		name, opt, e, err := ParseRule(tt.in)
		if err != nil {
			t.Fatalf("%s: stage 1: %v", tt.in, err)
		}
		_, err = Build(name, opt, e)
		if err == nil || !strings.HasPrefix(err.Error(), "X: ") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v; want X: …%s…", tt.in, err, tt.want)
		}
	}
}
