package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	tests := []struct{ rule, v, want string }{
		{"X: string(min=3)", "ab", "shorter than 3 characters"},
		{"X: enum(postgres, ci)", "po\u017ftgres", "not one of postgres"},
		{"X: enum(k, ci)", "\u212a", "not one of k"},
		{"X: enum(a, ci)", "\xff", "not one of a"},
		{"X: enum(Debug, ci)", "DEBUG", ""},
		{"X: string(min=3)", "äöü", ""},
		{"X: string(max=2)", "abc", "longer than 2 characters"},
		{`X: string(pattern="^sk_")`, "pk_1", "does not match pattern ^sk_"},
		{`X: string(pattern='a|b')`, "xbx", ""},
		{"X: string(startsWith=sk_)", "pk", `does not start with "sk_"`},
		{"X: string(endsWith=.pem)", "a.key", `does not end with ".pem"`},
		{"X: int", "42", ""}, {"X: int", "-7", ""}, {"X: int", "0", ""},
		{"X: int", "+1", "not an integer"}, {"X: int", "007", "not an integer"}, {"X: int", "1_000", "not an integer"},
		{"X: int", "0x10", "not an integer"}, {"X: int", "1e3", "not an integer"}, {"X: int", "3.7", "not an integer"},
		{"X: int", " 8", "not an integer"}, {"X: int", "9223372036854775808", "not an integer"},
		{"X: int(min=5, max=10)", "11", "out of range 5..10"},
		{"X: int(min=5)", "4", "out of range 5.."},
		{"X: port", "8080", ""}, {"X: port", "80800", "out of range 1..65535"}, {"X: port", "0", "out of range 1..65535"},
		{"X: port", "080", "not an integer"}, {"X: port(min=1024)", "80", "out of range 1024..65535"},
		{"X: number", "3.7", ""}, {"X: number", ".5", ""}, {"X: number", "-1e3", ""},
		{"X: number", "NaN", "not a number"}, {"X: number", "Inf", "not a number"}, {"X: number", "-inf", "not a number"},
		{"X: number", "0x1p3", "not a number"}, {"X: number", "1_0", "not a number"}, {"X: number", "1e400", "not a number"},
		{"X: number", " 1", "not a number"}, {"X: number(max=1.5)", "2", "out of range ..1.5"},
		{"X: bool", "TRUE", ""}, {"X: bool", "yes", ""}, {"X: bool", "Off", ""}, {"X: bool", "t", ""}, {"X: bool", "0", ""},
		{"X: bool", "maybe", "not a boolean"}, {"X: bool", "y", "not a boolean"},
		{"X: bool(strict)", "true", ""}, {"X: bool(strict)", "True", "not true or false"}, {"X: bool(strict)", "1", "not true or false"},
		{"X: enum(debug, info)", "info", ""}, {"X: enum(debug, info)", "INFO", "not one of debug, info"},
		{"X: enum(debug, info, ci)", "INFO", ""},
		{"X: url", "https://example.com/x", ""}, {"X: url", "example.com", "missing scheme"},
		{"X: url", "http://h:99999999/", "invalid port"},
		{"X: url", "http://h:65535/", ""}, {"X: url", "http://h/", ""},
		{"X: url", "https://", "missing host"}, {"X: url", "file:///tmp/x", "missing host"},
		{"X: url(host=false)", "file:///tmp/x", ""}, {"X: url", "http://[::1", "unparseable URL"},
		{"X: url(schemes=https)", "http://a", "scheme must be one of https"},
		{"X: postgres-url", "postgresql://u:p@db:5432/app", ""},
		{"X: postgres-url", "mysql://db/app", "scheme must be one of postgres|postgresql"},
		{"X: postgres-url(db)", "postgres://db:5432", "missing database name"},
		{"X: postgres-url(db)", "postgres://db/", "missing database name"},
		{"X: mysql-url(db)", "mysql://db/app", ""}, {"X: redis-url", "rediss://cache:6380", ""}, {"X: amqp-url", "amqp://mq", ""},
		{"X: email", "a@b.co", ""}, {"X: email", "Bob <a@b.co>", "not an email address"},
		{"X: email", "<a@b.co>", "not an email address"}, {"X: email", "nope", "not an email address"},
		{"X: host", "db", ""}, {"X: host", "db-1.internal", ""}, {"X: host", "10.0.0.1", ""}, {"X: host", "::1", ""},
		{"X: host", "256.1.1.1", "not a hostname or IP address"}, {"X: host", "1.2.3", "not a hostname or IP address"},
		{"X: host", "123", "not a hostname or IP address"}, {"X: host", "1.2.3.4", ""},
		{"X: host", "3com.example", ""}, {"X: host", "db1", ""},
		{"X: host", "-db", "not a hostname or IP address"}, {"X: host", "db_1", "not a hostname or IP address"},
		{"X: host", "a..b", "not a hostname or IP address"}, {"X: host", strings.Repeat("a", 64), "not a hostname or IP address"},
		{"X: ip", "10.0.0.1", ""}, {"X: ip", "::1", ""}, {"X: ip", "10.0.0.256", "not an IP address"},
		{"X: ip(version=4)", "::1", "not an IPv4 address"}, {"X: ip(version=6)", "1.2.3.4", "not an IPv6 address"},
		{"X: duration", "30s", ""}, {"X: duration", "1h30m", ""}, {"X: duration", "-5m", ""},
		{"X: duration", "30", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "-0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "+0", "not a duration (unit required, e.g. 30s)"},
		{"X: duration", "0s", ""},
		{"X: duration(min=1s, max=1m)", "2m", "out of range 1s..1m0s"},
		{"X: uuid", "123e4567-e89b-12d3-a456-426614174000", ""}, {"X: uuid", "123E4567-E89B-12D3-A456-426614174000", ""},
		{"X: uuid", "123e4567e89b12d3a456426614174000", "not a UUID"},
		{"X: uuid(version=4)", "123e4567-e89b-12d3-a456-426614174000", "not a version 4 UUID"},
		{"X: json", `{"a":1}`, ""}, {"X: json", "[1]", ""}, {"X: json", "{a:1}", "not valid JSON"},
		{"X: json", "[\"\xff\"]", "not valid JSON"},
		{"X: list", "a,b", ""}, {"X: list", "a,,b", "element #2: empty"},
		{"X: list(of=port)", "80,99999", "element #2: out of range 1..65535"},
		{"X: list(of=port, sep=';')", "80;443", ""}, {"X: list(min=2)", "a", "element count out of range 2.."},
		{"X: list(of=port(min=1024))", "2000,80", "element #2: out of range 1024..65535"},
	}
	for _, tt := range tests {
		if got := mustRule(t, tt.rule).Validate(tt.v); got != tt.want {
			t.Errorf("%s / %q: got %q, want %q", tt.rule, tt.v, got, tt.want)
		}
	}
}

func TestValidatePath(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	os.WriteFile(file, nil, 0o600)
	tests := []struct{ rule, v, want string }{
		{"X: path", "does/not/matter", ""},
		{"X: path(exists)", filepath.Join(dir, "nope"), "does not exist"},
		{"X: path(kind=file)", dir, "not a file"},
		{"X: path(kind=dir)", file, "not a directory"},
		{"X: path(kind=file)", file, ""},
	}
	for _, tt := range tests {
		if got := mustRule(t, tt.rule).Validate(tt.v); got != tt.want {
			t.Errorf("%s / %q: got %q, want %q", tt.rule, tt.v, got, tt.want)
		}
	}
}

// Security: Go parser errors embed the input; messages must not.
func TestValidateNeverEchoesValue(t *testing.T) {
	const m = "S3CR3TMARKER"
	tests := []struct{ rule, v string }{
		{"X: int", m}, {"X: port", m}, {"X: number", m}, {"X: bool", m}, {"X: enum(a, b)", m},
		{"X: url", "://" + m}, {"X: url", "http://u:" + m + "@[bad"}, {"X: postgres-url", "mysql://u:" + m + "@h/d"},
		{"X: email", m}, {"X: host", m + "_"}, {"X: ip", m}, {"X: duration", m}, {"X: uuid", m},
		{"X: json", "{" + m}, {"X: list(of=port)", "1," + m}, {"X: string(min=99)", m},
		{"X: string(pattern='^x$')", m}, {"X: path(exists)", "/nonexistent/" + m},
	}
	for _, tt := range tests {
		got := mustRule(t, tt.rule).Validate(tt.v)
		if got == "" || strings.Contains(got, m) {
			t.Errorf("%s: message %q is empty or leaks the value", tt.rule, got)
		}
	}
}

func TestParseBool(t *testing.T) {
	for _, s := range []string{"true", "TRUE", "1", "yes", "On", "t", "T"} {
		if v, ok := ParseBool(s); !v || !ok {
			t.Errorf("%q", s)
		}
	}
	for _, s := range []string{"false", "0", "no", "OFF", "f"} {
		if v, ok := ParseBool(s); v || !ok {
			t.Errorf("%q", s)
		}
	}
	for _, s := range []string{"", "y", "2", " true"} {
		if _, ok := ParseBool(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestFoldASCIIKeepsInvalidBytes(t *testing.T) {
	if foldASCII("\xffA") == foldASCII("\xfeA") {
		t.Error("different invalid bytes fold equal")
	}
	if foldASCII("AbC") != "abc" {
		t.Error("AbC not folded")
	}
}
