package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "", "m")
}

func piece(text, finish string) string {
	if finish != "" {
		finish = fmt.Sprintf(`,"finish_reason":%q`, finish)
	}
	return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}%s}]}\n\n", text, finish)
}

func ask(c *Client) (string, error) {
	var b strings.Builder
	err := c.ChatCompletionStream([]ChatMessage{{Role: "user", Content: "q"}}, 50, 0, func(s string) { b.WriteString(s) })
	return b.String(), err
}

func TestStreamsThatEndBadlyAreErrors(t *testing.T) {
	const done = "data: [DONE]\n\n"
	for name, tc := range map[string]struct{ body, text, err string }{
		"whole":             {piece("hi", "stop") + done, "hi", ""},
		"no DONE":           {piece("hi", "stop"), "hi", ""},
		"no space":          {strings.ReplaceAll(piece("hi", "stop"), "data: ", "data:"), "hi", ""},
		"cut by the limit":  {piece("hal", "length") + done, "hal", "50"},
		"thinking only":     {piece("", "length") + done, "", "50"},
		"connection ended":  {piece("hal", ""), "hal", "before the answer was complete"},
		"error in a stream": {piece("hal", "") + `data: {"error":{"message":"out of memory"}}` + "\n\n", "hal", "out of memory"},
	} {
		c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, tc.body)
		})
		text, err := ask(c)
		if text != tc.text || (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %q, %v", name, text, err)
		}
		var cut *CutOffError
		if errors.As(err, &cut) != strings.Contains(tc.err, "50") {
			t.Errorf("%s: %T", name, err)
		}
	}
}

func TestAWebPageIsNoAnswer(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html></html>")
	})
	if _, err := ask(c); err == nil || !strings.Contains(err.Error(), "/v1") {
		t.Errorf("stream: %v", err)
	}
	if _, err := c.ChatCompletion(nil, 5, 0); err == nil || !strings.Contains(err.Error(), "/v1") {
		t.Errorf("no stream: %v", err)
	}
}

func TestErrorsSayWhatToDo(t *testing.T) {
	for name, tc := range map[string]struct {
		status     int
		body, want string
	}{
		"unknown model":  {422, `{"message":"model not found"}`, "other-model"},
		"listed, broken": {404, `{"error":{"message":"model \"m\" not found"}}`, "ollama pull m"},
		"no such route":  {404, `{"message":"The route api/chat could not be found."}`, "/v1"},
		"error as text":  {400, `{"error":"bad request"}`, "(400): bad request"},
	} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/models") {
				id := "other-model"
				if name == "listed, broken" {
					id = "m"
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, id)
				return
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		if _, err := ask(c); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBaseURLWithoutScheme(t *testing.T) {
	if _, err := ask(NewClient("localhost:11434/v1", "", "m")); err == nil || !strings.Contains(err.Error(), "http://") {
		t.Error(err)
	}
}

func TestABusyServerGetsTimeItAsksFor(t *testing.T) {
	old := retrySleep
	t.Cleanup(func() { retrySleep = old })
	var waits []time.Duration
	retrySleep = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	n := 0
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if n++; n <= 4 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, piece("ok", "stop"))
	})
	if text, err := ask(c); text != "ok" || err != nil {
		t.Fatalf("%q, %v", text, err)
	}
	if len(waits) != 4 || waits[0] != 7*time.Second {
		t.Errorf("waits = %v", waits)
	}
}

func TestOnlySilenceEndsAStream(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 8; i++ {
			_, _ = io.WriteString(w, piece("x", ""))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
		if c := r.Header.Get("Authorization"); c != "" {
			<-r.Context().Done() // silent from here on
			return
		}
		_, _ = io.WriteString(w, piece("", "stop"))
	})
	c.HTTPClient = &http.Client{Timeout: 500 * time.Millisecond}
	if text, err := ask(c); text != "xxxxxxxx" || err != nil {
		t.Errorf("a long answer: %q, %v", text, err)
	}
	c.APIKey = "silent"
	if text, err := ask(c); text != "xxxxxxxx" || err == nil || !strings.Contains(err.Error(), "sent nothing") {
		t.Errorf("a silent server: %q, %v", text, err)
	}
}

func TestALimitTheServerRefusesIsLeftOut(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "max_tokens") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"max_tokens is too large"}}`)
			return
		}
		if strings.Contains(string(b), `"stream":true`) {
			_, _ = io.WriteString(w, piece("ok", "stop"))
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	})
	if text, err := ask(c); text != "ok" || err != nil {
		t.Errorf("stream: %q, %v", text, err)
	}
	if r, err := c.ChatCompletion(nil, 50, 0); err != nil || r.Choices[0].Message.Content != "ok" {
		t.Errorf("no stream: %v", err)
	}
}
