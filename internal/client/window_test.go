package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDiscoverContextWindow(t *testing.T) {
	cases := []struct {
		name   string
		routes map[string]string
		want   int
	}{
		{"vllm", map[string]string{"/v1/models": `{"data":[{"id":"other","max_model_len":5},{"id":"m","max_model_len":32768}]}`}, 32768},
		{"llama.cpp", map[string]string{"/v1/models": `{"data":[{"id":"m","meta":{"n_ctx_train":131072}}]}`, "/props": `{"default_generation_settings":{"n_ctx":8192}}`}, 8192},
		{"lm studio", map[string]string{"/v1/models": `{"data":[{"id":"m"}]}`, "/api/v0/models": `{"data":[{"id":"m","state":"loaded","max_context_length":99999,"loaded_context_length":4096}]}`}, 4096},
		{"ollama loaded", map[string]string{"/api/ps": `{"models":[{"name":"m:latest","model":"m:latest","context_length":16384}]}`}, 16384},
		{"ollama not loaded", map[string]string{"/api/ps": `{"models":[{"name":"x","context_length":16384}]}`}, 0},
		{"only the trained size is known", map[string]string{"/v1/models": `{"data":[{"id":"m","meta":{"n_ctx_train":131072}}]}`}, 0},
		{"nothing", nil, 0},
		{"html everywhere", map[string]string{"/v1/models": `<html>`, "/props": `<html>`, "/api/ps": `<html>`, "/api/v0/models": `<html>`}, 0},
		{"nonsense size", map[string]string{"/v1/models": `{"data":[{"id":"m","max_model_len":-1}]}`}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, ok := tc.routes[r.URL.Path]
				if !ok || r.Method != http.MethodGet {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			got := NewClient(srv.URL+"/v1", "", "m").DiscoverContextWindow(context.Background())
			if got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDiscoverContextWindowIsQuickAndDoesNotRetry(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	start := time.Now()
	if got := NewClient(srv.URL+"/v1", "", "m").DiscoverContextWindow(context.Background()); got != 0 {
		t.Errorf("got %d", got)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %v against a hung server, want under 4s in total", d)
	}
}

func TestDiscoverContextWindowKeepsTheKeyOnTheAPIHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"m","max_model_len":1000}]}`))
		}
	}))
	defer srv.Close()
	if got := NewClient(srv.URL+"/v1/", "k", "m").DiscoverContextWindow(context.Background()); got != 1000 {
		t.Errorf("got %d, want 1000 (key sent, trailing slash accepted)", got)
	}
}
