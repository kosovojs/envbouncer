package dotenv

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Setenv("ENVBOUNCER_TEST_HOST", "leak")
	tests := []struct {
		in   string
		want []Entry
	}{
		{"A=1\nB = 2\n  export C=3\n", []Entry{{"A", "1", 1, false}, {"B", "2", 2, false}, {"C", "3", 3, false}}},
		{"# c\n\nA=x # comment\n", []Entry{{"A", "x", 3, false}}},
		{"A=x#y", []Entry{{"A", "x#y", 1, false}}},
		{"PASS=abc#123\nURL=http://h/#f", []Entry{{"PASS", "abc#123", 1, false}, {"URL", "http://h/#f", 2, false}}},
		{"TOKEN=YWJj==", []Entry{{"TOKEN", "YWJj==", 1, false}}},
		{"A= #x", []Entry{{"A", "", 1, false}}},
		{"A=  spaced value  ", []Entry{{"A", "spaced value", 1, false}}},
		{`A='lit $B \n'`, []Entry{{"A", `lit $B \n`, 1, false}}},
		{"A='multi\nline'\nB=2", []Entry{{"A", "multi\nline", 1, false}, {"B", "2", 3, false}}},
		{`A="x\ty\n\"\\\$"`, []Entry{{"A", "x\ty\n\"\\$", 1, false}}},
		{"A=\"multi\nline\"", []Entry{{"A", "multi\nline", 1, false}}},
		{"A=\"q\"  # c", []Entry{{"A", "q", 1, false}}},
		{"B=hi\nA=${B}-$B-${B:-d}-${C:-d}-${C-d}", []Entry{{"B", "hi", 1, false}, {"A", "hi-hi-hi-d-d", 2, true}}},
		{"E=\nA=${E:-d}|${E-d}", []Entry{{"E", "", 1, false}, {"A", "d|", 2, true}}},
		{"B=x\nA=\"${B}y\"", []Entry{{"B", "x", 1, false}, {"A", "xy", 2, true}}},
		{"B=x\nA=$B_C", []Entry{{"B", "x", 1, false}, {"A", "", 2, true}}},
		{"A=${ENVBOUNCER_TEST_HOST}", []Entry{{"A", "", 1, true}}},
		{"A=$(whoami) `id`", []Entry{{"A", "$(whoami) `id`", 1, false}}},
		{"A=a$ $1 $-", []Entry{{"A", "a$ $1 $-", 1, false}}},
		{`A="a$ $1"`, []Entry{{"A", "a$ $1", 1, false}}},
		{"A=${A:-price$}", []Entry{{"A", "price$", 1, true}}},
		{`A=ab"c`, []Entry{{"A", `ab"c`, 1, false}}},
		{"A=1\r\nB=\"x\r\ny\"\r\n", []Entry{{"A", "1", 1, false}, {"B", "x\ny", 2, false}}},
		{"\ufeffA=1", []Entry{{"A", "1", 1, false}}},
		{"export\tKEY=v", []Entry{{"KEY", "v", 1, false}}},
		{"A=#x", []Entry{{"A", "#x", 1, false}}},
		{"A=\u00a0x\u00a0", []Entry{{"A", "\u00a0x\u00a0", 1, false}}},
		{"A=x\nA=y", []Entry{{"A", "x", 1, false}, {"A", "y", 2, false}}},
	}
	for _, tt := range tests {
		got, _, err := Parse([]byte(tt.in))
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}
}

func TestParseFindings(t *testing.T) {
	_, f, err := Parse([]byte("A=x\n1A=x\nA B=y\n=z\nA=y\nB=1\nA=z\n"))
	want := []Finding{{"1A", 2, "bad-key"}, {"A B", 3, "bad-key"}, {"", 4, "bad-key"},
		{"A", 1, "duplicate"}, {"A", 5, "duplicate"}, {"A", 7, "duplicate"}}
	sort.Slice(f, func(i, j int) bool { return f[i].Kind < f[j].Kind || f[i].Kind == f[j].Kind && f[i].Line < f[j].Line })
	if err != nil || !reflect.DeepEqual(f, want) {
		t.Errorf("%+v %v", f, err)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		in   string
		line int
		msg  string
	}{
		{"A=1\nNOEQ", 2, `missing "="`}, {"export FOO", 1, `missing "="`},
		{"A='abc", 1, "unterminated single quote"}, {"A=1\nB=\"abc\n", 2, "unterminated double quote"},
		{"A=${B", 1, `unterminated "${"`}, {`A="\d"`, 1, "unknown escape sequence"},
		{`A="abc"junk`, 1, "unexpected characters after closing quote"},
		{"A='abc'#x", 1, "unexpected characters after closing quote"},
		{"A=${B:?err}", 1, "unsupported expansion form"}, {"A=${B:+x}", 1, "unsupported expansion form"},
		{"A=${B?}", 1, "unsupported expansion form"},
		{"A=${A:-${B}}", 1, "nested expansion in default"}, {"A=${A:-$B}", 1, "nested expansion in default"},
		{"A=\"${B:-x\"\nC=1}\"\nD=2", 1, `unterminated "${"`},
		{"A=${}", 1, "invalid variable name in expansion"}, {"A=${1B}", 1, "invalid variable name in expansion"},
	}
	for _, tt := range tests {
		_, _, err := Parse([]byte(tt.in))
		var pe *ParseError
		if !errors.As(err, &pe) || pe.Line != tt.line || pe.Msg != tt.msg {
			t.Errorf("Parse(%q) err = %v; want line %d %q", tt.in, err, tt.line, tt.msg)
		}
	}
}

func TestParseErrorsNoContent(t *testing.T) {
	const m = "S3CR3TMARKER"
	for _, in := range []string{m, "A='" + m, `A="` + m, "A=${" + m, `A="\d` + m + `"`, `A="x"` + m, "A=${" + m + ":?x}", "A=${X:-${" + m + "}}"} {
		_, _, err := Parse([]byte(in))
		if err == nil || strings.Contains(err.Error(), m) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestParseExpansionBomb(t *testing.T) {
	in := "A0=" + strings.Repeat("x", 10) + "\n"
	for n := 1; n <= 10; n++ {
		in += fmt.Sprintf("A%d=%s\n", n, strings.Repeat(fmt.Sprintf("$A%d", n-1), 10))
	}
	_, _, err := Parse([]byte(in))
	var pe *ParseError
	if !errors.As(err, &pe) || pe.Msg != "expanded value too large" || pe.Line < 2 {
		t.Errorf("err = %v", err)
	}
	// total cap: many values each under the per-value cap
	in = "A=" + strings.Repeat("x", 1<<19) + "\n"
	for i := 0; i < 40; i++ {
		in += fmt.Sprintf("B%d=$A$A\n", i)
	}
	if _, _, err := Parse([]byte(in)); !errors.As(err, &pe) || pe.Msg != "expanded value too large" {
		t.Errorf("total cap: err = %v", err)
	}
	// invalid keys must count against the total cap as well
	in = "A=" + strings.Repeat("x", 1<<19) + "\n" + strings.Repeat("1=$A$A\n", 40)
	if _, _, err := Parse([]byte(in)); !errors.As(err, &pe) || pe.Msg != "expanded value too large" {
		t.Errorf("bad-key total cap: err = %v", err)
	}
}
