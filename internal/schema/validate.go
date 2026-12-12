package schema

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ParseBool accepts true/false/1/0/yes/no/on/off/t/f, case-insensitive.
func ParseBool(s string) (val, ok bool) {
	switch strings.ToLower(s) {
	case "true", "1", "yes", "on", "t":
		return true, true
	case "false", "0", "no", "off", "f":
		return false, true
	}
	return false, false
}

var hostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Validate returns "" if v is valid, else a message that never contains v.
// Messages are built from the rule, never from library errors.
func (r *Rule) Validate(v string) string {
	switch r.Type {
	case "string":
		n := int64(utf8.RuneCountInString(v))
		switch {
		case r.Min != nil && n < *r.Min:
			return fmt.Sprintf("shorter than %d characters", *r.Min)
		case r.Max != nil && n > *r.Max:
			return fmt.Sprintf("longer than %d characters", *r.Max)
		case r.Pattern != nil && !r.Pattern.MatchString(v):
			return "does not match pattern " + r.Pattern.String()
		case !strings.HasPrefix(v, r.StartsWith):
			return fmt.Sprintf("does not start with %q", r.StartsWith)
		case !strings.HasSuffix(v, r.EndsWith):
			return fmt.Sprintf("does not end with %q", r.EndsWith)
		}
	case "int", "port":
		n, ok := parseInt(v)
		if !ok {
			return "not an integer"
		}
		if r.Min != nil && n < *r.Min || r.Max != nil && n > *r.Max {
			return rangeMsg(fmtP(r.Min, itoa), fmtP(r.Max, itoa))
		}
	case "number":
		f, ok := parseFloat(v)
		if !ok {
			return "not a number"
		}
		if r.MinF != nil && f < *r.MinF || r.MaxF != nil && f > *r.MaxF {
			g := func(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }
			return rangeMsg(fmtP(r.MinF, g), fmtP(r.MaxF, g))
		}
	case "bool":
		if r.Strict {
			if v != "true" && v != "false" {
				return "not true or false"
			}
		} else if _, ok := ParseBool(v); !ok {
			return "not a boolean"
		}
	case "enum":
		if _, ok := r.Member(v); !ok {
			return "not one of " + strings.Join(r.Values, ", ")
		}
	case "url", "postgres-url", "mysql-url", "redis-url", "amqp-url":
		return r.validateURL(v)
	case "email":
		a, err := mail.ParseAddress(v)
		if err != nil || a.Name != "" || a.Address != v {
			return "not an email address"
		}
	case "host":
		if !validHostname(v) {
			if _, err := netip.ParseAddr(v); err != nil {
				return "not a hostname or IP address"
			}
		}
	case "ip":
		a, err := netip.ParseAddr(v)
		switch {
		case err != nil:
			return "not an IP address"
		case r.Version == 4 && !a.Is4():
			return "not an IPv4 address"
		case r.Version == 6 && !a.Is6():
			return "not an IPv6 address"
		}
	case "duration":
		d, ok := parseDuration(v)
		if !ok {
			return "not a duration (unit required, e.g. 30s)"
		}
		if r.Min != nil && int64(d) < *r.Min || r.Max != nil && int64(d) > *r.Max {
			s := func(n int64) string { return time.Duration(n).String() }
			return rangeMsg(fmtP(r.Min, s), fmtP(r.Max, s))
		}
	case "uuid":
		if !validUUID(v) {
			return "not a UUID"
		}
		if r.Version != 0 && v[14] != byte('0'+r.Version) {
			return fmt.Sprintf("not a version %d UUID", r.Version)
		}
	case "json":
		if !utf8.ValidString(v) || !json.Valid([]byte(v)) {
			return "not valid JSON"
		}
	case "list":
		parts := strings.Split(v, r.Sep)
		for i, p := range parts {
			if p == "" {
				return fmt.Sprintf("element #%d: empty", i+1)
			}
			if m := r.Of.Validate(p); m != "" {
				return fmt.Sprintf("element #%d: %s", i+1, m)
			}
		}
		if n := int64(len(parts)); r.Min != nil && n < *r.Min || r.Max != nil && n > *r.Max {
			return "element count " + rangeMsg(fmtP(r.Min, itoa), fmtP(r.Max, itoa))
		}
	case "path":
		if !r.Exists {
			return ""
		}
		fi, err := os.Stat(v)
		switch {
		case err != nil:
			return "does not exist"
		case r.Kind == "file" && !fi.Mode().IsRegular():
			return "not a file"
		case r.Kind == "dir" && !fi.IsDir():
			return "not a directory"
		}
	}
	return ""
}

func (r *Rule) validateURL(v string) string {
	u, err := url.Parse(v)
	if err != nil {
		return "unparseable URL"
	}
	if u.Scheme == "" {
		return "missing scheme"
	}
	if r.Schemes != nil {
		ok := false
		for _, s := range r.Schemes {
			ok = ok || s == u.Scheme
		}
		if !ok {
			return "scheme must be one of " + strings.Join(r.Schemes, "|")
		}
	}
	if !r.NoHost && u.Hostname() == "" {
		return "missing host"
	}
	if p := u.Port(); p != "" {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			return "invalid port"
		}
	}
	if r.DB && strings.TrimPrefix(u.Path, "/") == "" {
		return "missing database name"
	}
	return ""
}

// Member returns the enum member matching v: exactly, or with ci by folding ASCII A-Z only
// (Unicode folding would accept look-alikes such as U+017F for "s").
func (r *Rule) Member(v string) (string, bool) {
	for _, m := range r.Values {
		if m == v || r.CI && foldASCII(m) == foldASCII(v) {
			return m, true
		}
	}
	return "", false
}

func foldASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func rangeMsg(lo, hi string) string { return "out of range " + lo + ".." + hi }

// fmtP formats *p with f, or "" when nil.
func fmtP[T any](p *T, f func(T) string) string {
	if p == nil {
		return ""
	}
	return f(*p)
}

func validHostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	for _, l := range labels {
		if !hostLabel.MatchString(l) {
			return false
		}
	}
	// a TLD is never all-numeric (RFC 1123 §2.1); real IPs pass via netip in Validate
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'):
			return false
		}
	}
	return true
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
