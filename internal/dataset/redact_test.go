package dataset

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	const pem = "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAKj\n-----END RSA PRIVATE KEY-----"
	const pemPlain = "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----"
	cases := []struct {
		name string
		in   string
		want string
		n    int
	}{
		{"openai key", "key sk-01234567890123456789 end", "key [redacted] end", 1},
		{"openai key too short", "key sk-012345678901234 end", "key sk-012345678901234 end", 0},
		{"github pat ghp", "ghp_01234567890123456789012345678901", "[redacted]", 1},
		{"github pat gho", "gho_01234567890123456789012345678901", "[redacted]", 1},
		{"github pat long form", "github_pat_0123456789ABCDEF_012345678901234567890123", "[redacted]", 1},
		{"aws key id", "AKIAIOSFODNN7EXAMPLE", "[redacted]", 1},
		{"aws key id too short", "AKIAIOSFODNN7EXAMPL", "AKIAIOSFODNN7EXAMPL", 0},
		{"bearer", "Authorization: Bearer 01234567890123456789", "Authorization: [redacted]", 1},
		{"bearer too short", "Authorization: Bearer 0123456789012345678", "Authorization: Bearer 0123456789012345678", 0},
		{"bearer jwt chars", "x Bearer abc.def-ghi/jkl_mno~pqrs y", "x [redacted] y", 1},
		{"password equals", "password=hunter2", "password=[redacted]", 1},
		{"passwd colon", "passwd: hunter2", "passwd: [redacted]", 1},
		{"secret upper spaced", "SECRET = topsecret", "SECRET = [redacted]", 1},
		{"token colon", "token: abc123", "token: [redacted]", 1},
		{"api_key equals", "api_key=abc123", "api_key=[redacted]", 1},
		{"apikey colon", "apikey: abc123", "apikey: [redacted]", 1},
		{"quoted value", `password="my secret"`, `password="[redacted]"`, 1},
		{"single quoted value", "token='abc def'", "token='[redacted]'", 1},
		{"pem block", "before " + pem + " after", "before [redacted] after", 1},
		{"pem plain block", pemPlain, "[redacted]", 1},
		{"two secrets", "sk-01234567890123456789 and password=hunter2", "[redacted] and password=[redacted]", 2},
		{"value that is a token counted once", "api_key=sk-01234567890123456789", "api_key=[redacted]", 1},
		{"already redacted value not recounted", "password=[redacted]", "password=[redacted]", 0},
		{"word token not a key", "tokenization: not a secret", "tokenization: not a secret", 0},
		{"embedded key name", "my_password=abc", "my_password=[redacted]", 1},
		{"empty", "", "", 0},
		{"json", `{"password": "hunter2", "user": "ann"}`, `{"password": "[redacted]", "user": "ann"}`, 1},
		{"json in json", `{\"api_key\":\"abc\",\"n\":1}`, `{\"api_key\":\"[redacted]\",\"n\":1}`, 1},
		{"key with a dash", "x-api-key: abc", "x-api-key: [redacted]", 1},
		{"go assignment", `token := "abc"`, `token := "[redacted]"`, 1},
		{"bearer as a value", "token: Bearer 01234567890123456789", "token: [redacted]", 1},
		{"github app token", "ghs_01234567890123456789", "[redacted]", 1},
		{"key block that was cut off", "a -----BEGIN OPENSSH PRIVATE KEY-----\nabc", "a [redacted]", 1},
		{"aws secret key", "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG", "AWS_SECRET_ACCESS_KEY=[redacted]", 1},
		{"django secret key", "SECRET_KEY = 'abc'", "SECRET_KEY = '[redacted]'", 1},
		{"password in a url", "postgres://ann:hunter2@db:5432/x", "postgres://ann:[redacted]@db:5432/x", 1},
		{"url without a password", "http://localhost:8080/a@b", "http://localhost:8080/a@b", 0},
		{"slack token", "xoxb-1234567890-abcdef", "[redacted]", 1},
		{"google key", "AIza01234567890123456789012345678901234", "[redacted]", 1},
		{"part of a word", "task-0123456789abcdefghij", "task-0123456789abcdefghij", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := redact(tc.in)
			if got != tc.want || n != tc.n {
				t.Errorf("redact(%q) = (%q, %d), want (%q, %d)", tc.in, got, n, tc.want, tc.n)
			}
		})
	}
}

func TestRedactJSONArguments(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		n    int
	}{
		{"string value", `{"cmd":"echo sk-01234567890123456789"}`, `{"cmd":"echo [redacted]"}`, 1},
		{"nested object", `{"headers":{"Authorization":"Bearer 01234567890123456789"},"n":3}`, `{"headers":{"Authorization":"[redacted]"},"n":3}`, 1},
		{"array value", `{"keys":["sk-01234567890123456789","plain"]}`, `{"keys":["[redacted]","plain"]}`, 1},
		{"no secrets", `{"n":3,"b":true}`, `{"n":3,"b":true}`, 0},
		{"secret under its key", `{"password":"hunter2","token_count":"5","n":12345678901234567}`, `{"n":12345678901234567,"password":"[redacted]","token_count":"5"}`, 1},
		{"html stays", `{"a":"<b> password=x"}`, `{"a":"<b> password=[redacted]"}`, 1},
		{"malformed json", "not json sk-01234567890123456789", "not json [redacted]", 1},
		{"empty", "", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := redactJSONArguments(tc.in)
			if got != tc.want || n != tc.n {
				t.Errorf("redactJSONArguments(%q) = (%q, %d), want (%q, %d)", tc.in, got, n, tc.want, tc.n)
			}
		})
	}
}

func TestRedactLongStringIsLinear(t *testing.T) {
	// A long message with many secrets must redact every occurrence.
	in := strings.Repeat("password=hunter2 ", 1000)
	got, n := redact(in)
	if n != 1000 {
		t.Errorf("redactions = %d, want 1000", n)
	}
	if !strings.HasPrefix(got, "password=[redacted] ") {
		t.Errorf("result starts with %q", got[:30])
	}
	if strings.Contains(got, "hunter2") {
		t.Error("result still contains the secret")
	}
}
