package schema

import "testing"

func TestGuess(t *testing.T) {
	tests := []struct {
		name, v, typ string
		opt          bool
	}{
		{"X", "", "string", true}, {"X", "TRUE", "bool", false}, {"X", "false", "bool", false}, {"X", "yes", "string", false},
		{"X", "fal\u017fe", "string", false},
		{"PORT", "8080", "port", false}, {"APP_PORT", "8080", "port", false}, {"app_port", "443", "port", false},
		{"PORT", "70000", "int", false}, {"PORTAL", "8080", "int", false}, {"X", "-5", "int", false},
		{"X", "007", "number", false}, {"X", "1.5", "number", false}, {"X", "1e3", "number", false}, {"X", "inf", "string", false},
		{"X", "30s", "duration", false}, {"X", "1h30m", "duration", false},
		{"X", "postgres://u:p@db/app", "postgres-url", false}, {"X", "postgresql://db/app", "postgres-url", false},
		{"X", "mysql://h/db", "mysql-url", false}, {"X", "rediss://h", "redis-url", false}, {"X", "amqps://h", "amqp-url", false},
		{"X", "https://x.io", "url", false}, {"X", "file:///tmp", "string", false},
		{"X", "a@b.co", "email", false}, {"X", "Bob <a@b.co>", "string", false},
		{"X", `{"a":1}`, "json", false}, {"X", "[1,2]", "json", false}, {"X", "{bad", "string", false},
		{"X", "[\"\xff\"]", "string", false},
		{"X", "a,b,c", "string", false}, {"X", "debug", "string", false},
		{"X", "http://:80", "string", false}, {"X", "redis://:6379", "string", false},
	}
	for _, tt := range tests {
		if typ, opt := Guess(tt.name, tt.v); typ != tt.typ || opt != tt.opt {
			t.Errorf("%s=%q: %s %v", tt.name, tt.v, typ, opt)
		}
	}
}
