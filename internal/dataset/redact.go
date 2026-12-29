package dataset

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// secretShapes are secrets that can be told by how they look. They run before
// keyValueRe, which would otherwise take "token: Bearer abc" for the value
// "Bearer". A key block may lack its end: tool output is cut to size.
var secretShapes = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`),
	regexp.MustCompile(`(?i)\bBearer [A-Za-z0-9._~+/=-]{20,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`(?:gh[opusr]_|github_pat_)[A-Za-z0-9_]{16,}`),
	regexp.MustCompile(`AKIA[A-Z0-9]{16}`),
	regexp.MustCompile(`\bxox[abeoprs]-[A-Za-z0-9-]{10,}`), // Slack
	regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{35}`),          // Google
}

const secretNames = `(?:password|passwd|secret|token|(?:api|access|secret|private)[_-]?key)`

var (
	// keyValueRe finds password=x, "password": "x" and \"password\":\"x\".
	keyValueRe = regexp.MustCompile(`(?i)(` + secretNames + `\\?["']?[ \t]*(?::=|[=:])[ \t]*)("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\\"(?:[^"\\])*\\"|[^\s"']+)`)
	// urlLoginRe finds the password in postgres://user:password@host.
	urlLoginRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/:@]*:)([^\s/@]+)@`)
	// secretKeyRe tells whether the value under a JSON key is a secret.
	secretKeyRe = regexp.MustCompile(`(?i)` + secretNames + `$`)
)

// redact replaces every secret in s with [redacted] and returns the result
// together with the number of replacements made.
func redact(s string) (string, int) {
	n := 0
	for _, re := range secretShapes {
		s = re.ReplaceAllStringFunc(s, func(string) string {
			n++
			return redaction
		})
	}
	s = urlLoginRe.ReplaceAllStringFunc(s, func(m string) string {
		g := urlLoginRe.FindStringSubmatch(m)
		if g[2] == redaction {
			return m
		}
		n++
		return g[1] + redaction + "@"
	})
	s = keyValueRe.ReplaceAllStringFunc(s, func(m string) string {
		g := keyValueRe.FindStringSubmatch(m)
		value, quote := g[2], ""
		for _, q := range []string{`\"`, `"`, `'`} {
			if len(value) >= 2*len(q) && strings.HasPrefix(value, q) && strings.HasSuffix(value, q) {
				value, quote = value[len(q):len(value)-len(q)], q
				break
			}
		}
		if value == "" || strings.HasPrefix(value, redaction) {
			return m
		}
		n++
		return g[1] + quote + redaction + quote
	})
	return s, n
}

// redactJSONArguments redacts secrets inside the string values of a JSON
// tool-argument document, which stays valid JSON. Without a secret it comes
// back unchanged; what is not JSON is redacted as plain text.
func redactJSONArguments(args string) (string, int) {
	dec := json.NewDecoder(strings.NewReader(args))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return redact(args)
	}
	v, n := redactValue(v)
	if n == 0 {
		return args, 0
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return redact(args)
	}
	return strings.TrimSuffix(out.String(), "\n"), n
}

// redactValue redacts every string in a decoded JSON value.
func redactValue(v any) (any, int) {
	total := 0
	switch t := v.(type) {
	case string:
		return redact(t)
	case map[string]any:
		for k, val := range t {
			n := 0
			if s, ok := val.(string); ok && s != "" && secretKeyRe.MatchString(k) {
				t[k], n = redaction, 1
			} else {
				t[k], n = redactValue(val)
			}
			total += n
		}
	case []any:
		for i, val := range t {
			var n int
			t[i], n = redactValue(val)
			total += n
		}
	}
	return v, total
}
