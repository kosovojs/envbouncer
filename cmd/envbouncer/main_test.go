package main

import (
	"github.com/kosovojs/envbouncer/internal/check"
	"github.com/kosovojs/envbouncer/internal/dotenv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setup clears ENVBOUNCER_* (empty = unset) and moves into a fresh cwd.
func setup(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"ENVBOUNCER_SCHEMA", "ENVBOUNCER_WARN_ONLY", "ENVBOUNCER_RESOLVE_FILES"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

func unset(t *testing.T, k string) { t.Setenv(k, ""); os.Unsetenv(k) }

func runT(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var o, e strings.Builder
	code := run(args, &o, &e)
	return code, o.String(), e.String()
}

func write(t *testing.T, name, body string) { t.Helper(); os.WriteFile(name, []byte(body), 0o600) }

func TestCheckOK(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	for _, args := range [][]string{{"PORT: port"}, {"check", "PORT: port"}} {
		if code, out, errs := runT(t, args...); code != 0 || out != "" || errs != "envbouncer: ok (1 var checked)\n" {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if code, out, errs := runT(t, "-q", "PORT: port"); code != 0 || out != "" || errs != "" {
		t.Errorf("quiet: %d %q %q", code, out, errs)
	}
	code, out, errs := runT(t, "--format", "json", "PORT: port")
	if code != 0 || out != `{"ok":true,"warnOnly":false,"checked":1,"problems":[]}`+"\n" || errs != "" {
		t.Errorf("json: %d %q %q", code, out, errs)
	}
	if code, out, errs := runT(t, "--format", "json", "-q", "PORT: port"); code != 0 || out != "" || errs != "" {
		t.Errorf("json quiet: %d %q %q", code, out, errs)
	}
}

func TestCheckFailText(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	unset(t, "DATABASE_URL")
	code, out, errs := runT(t, "-q", "PORT: port", "DATABASE_URL: postgres-url")
	want := "envbouncer: 2 problems\n\nmissing\n  DATABASE_URL  postgres-url  not set\ninvalid\n  PORT          port          \"banana\" not an integer\n"
	if code != 1 || out != "" || errs != want {
		t.Errorf("%d %q\n%s", code, out, errs)
	}
}

func TestCheckFailJSON(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	code, out, errs := runT(t, "--format", "json", "-q", "PORT: port")
	want := `{"ok":false,"warnOnly":false,"checked":1,"problems":[{"var":"PORT","type":"port","kind":"invalid","message":"\"banana\" not an integer"}]}` + "\n"
	if code != 1 || out != want || errs != "" {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestCheckFlagsAfterRules(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	if code, _, errs := runT(t, "PORT: port", "-q"); code != 0 || errs != "" {
		t.Errorf("%d %q", code, errs)
	}
}

func TestCheckValueWithEquals(t *testing.T) {
	setup(t)
	t.Setenv("TOKEN_B64", "YWJj==")
	if code, _, errs := runT(t, `TOKEN_B64: string(pattern='^YWJj==$')`); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
	t.Setenv("PASS_X", "abc#123")
	if code, _, errs := runT(t, `PASS_X: string(pattern='^abc#123$')`); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
}

func TestCheckSchemaSources(t *testing.T) {
	dir := setup(t)
	t.Setenv("PORT", "80")
	write(t, "env.schema.json", `{"PORT": "port(min=1024)"}`)
	if code, _, errs := runT(t); code != 1 || !strings.Contains(errs, "(schema: env.schema.json)") {
		t.Errorf("json discovery: %d %s", code, errs)
	}
	write(t, "env.schema.yml", "PORT: port\n")
	if code, _, _ := runT(t); code != 0 {
		t.Error("yml beats json")
	}
	write(t, "env.schema.yaml", "PORT: port(min=1024)\n")
	if code, _, _ := runT(t); code != 1 {
		t.Error("yaml beats yml")
	}
	write(t, "other.yaml", "PORT: port\n")
	t.Setenv("ENVBOUNCER_SCHEMA", filepath.Join(dir, "other.yaml"))
	if code, _, _ := runT(t); code != 0 {
		t.Error("ENVBOUNCER_SCHEMA")
	}
	if code, _, _ := runT(t, "-s", "env.schema.yaml"); code != 1 {
		t.Error("-s beats env var")
	}
	if code, _, _ := runT(t, "--schema", "env.schema.yaml", "PORT: port"); code != 0 {
		t.Error("inline replaces file rule")
	}
}

func TestCheckInlineSkipsDiscovery(t *testing.T) {
	setup(t)
	t.Setenv("A", "x")
	write(t, "env.schema.yaml", "MISSING_VAR: string\n")
	if code, _, _ := runT(t, "A: string"); code != 0 {
		t.Error("inline rules must not trigger discovery")
	}
}

func TestCheckUsageErrors(t *testing.T) {
	setup(t)
	write(t, "bad.yaml", "PORT: nope\n")
	write(t, "empty.yaml", "")
	write(t, "meta.yaml", "$schema: x\n# nothing\n")
	for _, args := range [][]string{
		{}, {"-s", "missing.yaml"}, {"-s", "bad.yaml"}, {"--warn-only", "-s", "bad.yaml"},
		{"-s", "empty.yaml"}, {"-s", "empty.yaml", "A?: string"}, {"-s", "meta.yaml", "A?: string"}, {"-s", "meta.yaml"},
		{"--format", "xml", "A?: string"}, {"A: string", "A?: int"}, {"not a rule"}, {"--env-file", "missing.env", "A?: string"},
		{"--nope"},
	} {
		if code, out, _ := runT(t, args...); code != 2 || out != "" {
			t.Errorf("%v: %d %q", args, code, out)
		}
	}
	if code, _, errs := runT(t, "-h"); code != 0 || !strings.Contains(errs, "-warn-only") {
		t.Errorf("-h: %d %q", code, errs)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "envbouncer: flag provided but not defined: -nope\n"},
		{nil, "envbouncer: no schema: use -s FILE, ENVBOUNCER_SCHEMA, ./env.schema.yaml, or inline rules\n"},
	} {
		if code, _, errs := runT(t, tt.args...); code != 2 || errs != tt.want {
			t.Errorf("%v: %d %q", tt.args, code, errs)
		}
	}
	t.Setenv("ENVBOUNCER_WARN_ONLY", "banana")
	if code, _, _ := runT(t, "A?: string"); code != 2 {
		t.Error("bad bool env var")
	}
}

func TestCheckWarnOnly(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "banana")
	if code, _, errs := runT(t, "--warn-only", "PORT: port"); code != 0 || !strings.HasPrefix(errs, "envbouncer: 1 problem (warn-only, continuing)\n") {
		t.Errorf("%d %s", code, errs)
	}
	t.Setenv("ENVBOUNCER_WARN_ONLY", "yes")
	if code, _, _ := runT(t, "PORT: port"); code != 0 {
		t.Error("env var")
	}
	if code, _, _ := runT(t, "--warn-only=false", "PORT: port"); code != 1 {
		t.Error("flag wins over env var")
	}
}

func TestCheckEnvFile(t *testing.T) {
	setup(t)
	t.Setenv("PORT", "8080")
	write(t, ".env", "PORT=banana\n")
	if code, _, _ := runT(t, "--env-file", ".env", "PORT: port"); code != 1 {
		t.Error("env file replaces process env")
	}
	write(t, ".env", "PORT=8080\n1BAD=x\nPORT=9090\n")
	code, _, errs := runT(t, "--env-file", ".env", "PORT: port")
	if code != 1 || !strings.Contains(errs, ".env:3  duplicate key") || !strings.Contains(errs, "(invalid key)") || strings.Contains(errs, "1BAD") {
		t.Errorf("%d %s", code, errs)
	}
	write(t, ".env", "OK=1\nA=\"S3CR3TMARKER\n")
	code, out, errs := runT(t, "--env-file", ".env", "A: string")
	if code != 2 || !strings.Contains(errs, ".env:2:") || strings.Contains(out+errs, "S3CR3TMARKER") {
		t.Errorf("%d %s", code, errs)
	}
}

func TestCheckEnvFileExpansionHidden(t *testing.T) {
	setup(t)
	write(t, "x.env", "SRC=S3CR3TMARK\nPORT=$SRC\nQ=\"${SRC}\"\nLIT=a$\n")
	for _, format := range []string{"text", "json"} {
		code, out, errs := runT(t, "--env-file", "x.env", "--format", format, "SRC: string", "PORT: port", "Q: int", "LIT: int")
		if code != 1 || strings.Contains(out+errs, "S3CR3TMARK") || !strings.Contains(out+errs, `a$`) || !strings.Contains(out+errs, "built by .env expansion") {
			t.Errorf("%s: %d %q %q", format, code, out, errs)
		}
	}
}

func TestCheckEnvFileExpansionLastWins(t *testing.T) {
	setup(t)
	write(t, "x.env", "SRC=S3CR3TMARK\nPORT=$SRC\nPORT=80x\n")
	code, out, errs := runT(t, "--env-file", "x.env", "SRC: string", "PORT: port")
	if code != 1 || !strings.Contains(out+errs, "80x") || strings.Contains(out+errs, "S3CR3TMARK") {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestCheckEnvFileResolveRelative(t *testing.T) {
	setup(t)
	write(t, "pw", "longenoughsecret\n")
	write(t, ".env", "DB_PASSWORD_FILE=pw\n")
	if code, _, errs := runT(t, "--env-file", ".env", "--resolve-files", "DB_PASSWORD: string(min=8)"); code != 0 {
		t.Errorf("%d %s", code, errs)
	}
	t.Setenv("ENVBOUNCER_RESOLVE_FILES", "1")
	if code, _, _ := runT(t, "--env-file", ".env", "DB_PASSWORD: string(min=8)"); code != 0 {
		t.Error("ENVBOUNCER_RESOLVE_FILES")
	}
}

func TestCheckNeverLeaksSecrets(t *testing.T) {
	setup(t)
	const m = "S3CR3TMARKER"
	t.Setenv("API_KEY", m)
	t.Setenv("DB_URL", "postgres://u:"+m+"@db:bad/x")
	t.Setenv("HOSTS", "1,"+m)
	t.Setenv("MY_TOKEN", m)
	t.Setenv("DSN", "postgres://u:"+m+"@db/x")
	t.Setenv("BAD_DSN", "postgres://u:"+m+"@h:bad/db")
	t.Setenv("BAD_PG", "//u:"+m+"@h:bad/db")
	rules := []string{"API_KEY: int", "DB_URL: postgres-url", "HOSTS: list(of=port)", "MY_TOKEN: string(min=99)", "DSN: string(min=99)", "BAD_DSN: string(min=99)", "BAD_PG: postgres-url"}
	for _, f := range []string{"text", "json"} {
		code, out, errs := runT(t, append([]string{"--format", f}, rules...)...)
		if code != 1 || strings.Contains(out+errs, m) {
			t.Errorf("%s leaks: %s%s", f, out, errs)
		}
	}
}

func TestVersion(t *testing.T) {
	if code, out, _ := runT(t, "version"); code != 0 || out != "envbouncer dev\n" {
		t.Errorf("%d %q", code, out)
	}
}

func TestIsTerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull) // a character device, but not a TTY
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	plain, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	for name, f := range map[string]*os.File{"/dev/null": devnull, "regular file": plain} {
		if isTerminal(f) {
			t.Errorf("%s: isTerminal = true", name)
		}
	}
}

func TestCheckEnvFileBadKeyNoLeak(t *testing.T) {
	setup(t)
	write(t, ".env", "postgres://u:S3CR3T@h/db?sslmode=require\nA=1\n")
	for _, f := range []string{"text", "json"} {
		code, out, errs := runT(t, "--env-file", ".env", "--format", f, "A: string")
		if code != 1 || !strings.Contains(out+errs, "invalid key name") || strings.Contains(out+errs, "S3CR3T") {
			t.Errorf("%s: %d %q %q", f, code, out, errs)
		}
	}
}

func TestCheckEnvFileTooLarge(t *testing.T) {
	setup(t)
	f, err := os.Create(".env")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16<<20 + 1); err != nil { // sparse
		t.Fatal(err)
	}
	f.Close()
	if code, out, errs := runT(t, "--env-file", ".env", "A?: string"); code != 2 || out != "" || errs != "envbouncer: .env: file too large\n" {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestDotenvKindsMatchCheck(t *testing.T) {
	_, findings, err := dotenv.Parse([]byte("A=1\nA=2\n1BAD=x\n"))
	kinds := map[string]bool{}
	for _, f := range findings {
		kinds[f.Kind] = true
	}
	if err != nil {
		t.Fatal(err)
	}
	if !kinds[check.KindDuplicate] || !kinds[check.KindBadKey] {
		t.Errorf("kinds %v", kinds)
	}
}

func TestHelpUsage(t *testing.T) {
	setup(t)
	code, _, errs := runT(t, "-h")
	for _, want := range []string{"envbouncer [check] [flags] [RULE...] [-- CMD [ARGS...]]", "envbouncer init [--from FILE | --from-env [--prefix P]] [-o FILE [--force]]", "envbouncer version"} {
		if code != 0 || !strings.Contains(errs, want) {
			t.Errorf("%d missing %q in %s", code, want, errs)
		}
	}
}
