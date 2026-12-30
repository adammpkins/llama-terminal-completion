package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeyHintNamesTheVariable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer server.Close()
	defer func(v string) { KeyVariable = v }(KeyVariable)
	for _, key := range []string{"", "k"} {
		for _, name := range []string{"LT_API_KEY", "MY_KEY"} {
			KeyVariable = name
			_, err := NewClient(server.URL, key, "m").ChatCompletion([]ChatMessage{{Role: "user", Content: "hi"}}, 10, 0)
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("key %q, variable %s: %v", key, name, err)
			}
		}
	}
}
