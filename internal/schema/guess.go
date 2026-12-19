package schema

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Guess suggests a rule type for a var from its name and value (used by init).
func Guess(name, value string) (typ string, optional bool) {
	if value == "" {
		return "string", true
	}
	if strings.EqualFold(value, "true") || strings.EqualFold(value, "false") {
		return "bool", false
	}
	if (&Rule{Type: "int"}).Validate(value) == "" {
		if n, err := strconv.Atoi(value); err == nil && n >= 1 && n <= 65535 {
			for _, w := range strings.Split(name, "_") {
				if strings.EqualFold(w, "PORT") {
					return "port", false
				}
			}
		}
		return "int", false
	}
	if (&Rule{Type: "number"}).Validate(value) == "" {
		return "number", false
	}
	if _, err := time.ParseDuration(value); err == nil && strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyzµμ") {
		return "duration", false
	}
	if u, err := url.Parse(value); err == nil && (&Rule{Type: "url"}).Validate(value) == "" {
		switch strings.ToLower(u.Scheme) {
		case "postgres", "postgresql":
			return "postgres-url", false
		case "mysql":
			return "mysql-url", false
		case "redis", "rediss":
			return "redis-url", false
		case "amqp", "amqps":
			return "amqp-url", false
		}
		return "url", false
	}
	if (&Rule{Type: "email"}).Validate(value) == "" {
		return "email", false
	}
	if (value[0] == '{' || value[0] == '[') && (&Rule{Type: "json"}).Validate(value) == "" {
		return "json", false
	}
	return "string", false
}
