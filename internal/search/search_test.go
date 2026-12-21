package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolate redirects every persisted state file (cooldowns, cache, SearXNG
// health) into a temp dir so tests never touch the real user config, and
// pins the provider-gating env vars to their defaults (this host may carry
// a real TAVILY_API_KEY).
func isolate(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	cooldownFilePath = filepath.Join(dir, "search-cooldowns.json")
	cacheDir = dir
	searxngHealthFile = filepath.Join(dir, "searxng-health.json")
	t.Setenv("TAVILY_API_KEY", "")
	t.Setenv("LT_SEARCH_PROVIDER", "")
	t.Setenv("LT_SEARCH_URL", "")
	t.Setenv("LT_SEARCH_DISABLE_BING", "")
}

func TestTinyFishParseStrict(t *testing.T) {
	raw := `{"query":"hello","results":[{"position":1,"site_name":"example.com","snippet":"A snippet","title":"Example","url":"https://example.com/a"},{"position":2,"site_name":"x.org","snippet":"Two","title":"Second","url":"https://x.org/b"}]}`
	res, err := tinyFishProvider{}.parse(raw)
	if err != nil {
		t.Fatalf("strict parse failed: %v", err)
	}
	if len(res) != 2 || res[0].URL != "https://example.com/a" || res[1].Title != "Second" {
		t.Fatalf("unexpected results: %+v", res)
	}
}

// The live endpoint occasionally emits snippets with unescaped quotes
// (observed 2026-12-21); strict parsing must fail over to the lenient path.
func TestTinyFishParseLenient(t *testing.T) {
	raw := `{"results":[
 {"position":1,"site_name":"x","snippet":"He said "hi" loudly","title":"T1","url":"https://x.example/1"},
 {"position":2,"site_name":"y","snippet":"ok","title":"T2","url":"https://y.example/2"}]}`
	res := parseTinyFishLenient(raw)
	if len(res) != 2 {
		t.Fatalf("lenient parse got %d results, want 2: %+v", len(res), res)
	}
	if res[0].URL != "https://x.example/1" || res[0].Title != "T1" {
		t.Errorf("first result wrong: %+v", res[0])
	}
	if res[1].URL != "https://y.example/2" || res[1].Title != "T2" {
		t.Errorf("second result wrong: %+v", res[1])
	}
}

func TestSearchCacheHit(t *testing.T) {
	isolate(t)
	doHTTP = func(req *http.Request) ([]byte, error) {
		t.Fatalf("no HTTP expected on cache hit")
		return nil, errors.New("network disabled in test")
	}
	key := "search:" + normalizeQuery("Go generics")
	entry := cachedEntry{
		Provider: "tinyfish",
		Query:    "Go generics",
		Result:   []Result{{Title: "T", URL: "https://example.com/generics", Snippet: "S"}},
		Fetched:  time.Now(),
	}
	if err := saveCache(key, entry); err != nil {
		t.Fatal(err)
	}
	out, err := Search(context.Background(), "Go Generics")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "https://example.com/generics") {
		t.Fatalf("cached result missing from output: %s", out)
	}
}

func TestFreshnessTTL(t *testing.T) {
	twoHoursAgo := &cachedEntry{Fetched: time.Now().Add(-2 * time.Hour)}
	if !isFresh(twoHoursAgo, "go modules") {
		t.Error("2h-old plain query should be fresh (24h TTL)")
	}
	if isFresh(twoHoursAgo, "latest release notes") {
		t.Error("2h-old freshness-sensitive query should be stale (1h TTL)")
	}
	old := &cachedEntry{Fetched: time.Now().Add(-48 * time.Hour)}
	if isFresh(old, "go modules") {
		t.Error("48h-old entry should be stale")
	}
}

// A 429 with Retry-After must cool the rung down for exactly that duration
// and the chain must fail over to the next enabled provider.
func TestChainFailoverHonorsRetryAfter(t *testing.T) {
	isolate(t)
	t.Setenv("TAVILY_API_KEY", "test-key")
	var calls []string
	doHTTP = func(req *http.Request) ([]byte, error) {
		calls = append(calls, req.URL.Host)
		switch req.URL.Host {
		case "agent.tinyfish.ai":
			return nil, &httpError{status: 429, retryAfter: 30 * time.Second}
		case "api.tavily.com":
			return []byte(`{"results":[{"title":"TV","url":"https://tavily.example/r","content":"c"}]}`), nil
		default:
			t.Fatalf("unexpected host %q", req.URL.Host)
			return nil, errors.New("unexpected host")
		}
	}
	out, err := Search(context.Background(), "failover test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "https://tavily.example/r") {
		t.Fatalf("expected tavily result, got: %s", out)
	}
	if len(calls) != 2 || calls[0] != "agent.tinyfish.ai" || calls[1] != "api.tavily.com" {
		t.Fatalf("unexpected call sequence: %v", calls)
	}
	m, err := loadCooldowns()
	if err != nil {
		t.Fatal(err)
	}
	remaining := time.Until(m["tinyfish"].NextAttempt)
	if remaining < 29*time.Second || remaining > 31*time.Second {
		t.Errorf("Retry-After not honored: cooldown %s, want ~30s", remaining)
	}
}

func TestAllProvidersUnreachable(t *testing.T) {
	isolate(t)
	doHTTP = func(req *http.Request) ([]byte, error) {
		return nil, errors.New("connection refused")
	}
	_, err := Search(context.Background(), "anything")
	if err == nil {
		t.Fatal("expected an error when every provider is unreachable")
	}
	if !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("want air-gap message, got: %v", err)
	}
}

// An empty-but-valid result set is a legitimate zero-hit, not a failure.
func TestEmptyResultsAreSuccess(t *testing.T) {
	isolate(t)
	doHTTP = func(req *http.Request) ([]byte, error) {
		return []byte(`{"query":"zzz","results":[]}`), nil
	}
	out, err := Search(context.Background(), "zzz qqq")
	if err != nil {
		t.Fatalf("empty-but-valid must not fail: %v", err)
	}
	if !strings.Contains(out, "(no results)") {
		t.Fatalf("expected no-results marker, got: %s", out)
	}
}

func TestProviderGating(t *testing.T) {
	isolate(t)
	if !(bingProvider{}).enabled() {
		t.Error("bing enabled by default")
	}
	if (tavilyProvider{}).enabled() {
		t.Error("tavily requires TAVILY_API_KEY")
	}
	t.Setenv("LT_SEARCH_DISABLE_BING", "1")
	if (bingProvider{}).enabled() {
		t.Error("LT_SEARCH_DISABLE_BING=1 must disable bing")
	}
	t.Setenv("TAVILY_API_KEY", "k")
	if !(tavilyProvider{}).enabled() {
		t.Error("TAVILY_API_KEY must enable tavily")
	}
	t.Setenv("LT_SEARCH_PROVIDER", "wikipedia-api")
	if ch := providerChain(); len(ch) != 1 || ch[0].name() != "wikipedia-api" {
		t.Fatalf("LT_SEARCH_PROVIDER force failed: %+v", ch)
	}
	t.Setenv("LT_SEARCH_PROVIDER", "")
	t.Setenv("LT_SEARCH_URL", "http://127.0.0.1:1")
	if ch := providerChain(); len(ch) != 1 || ch[0].name() != "searxng-json" {
		t.Fatalf("LT_SEARCH_URL pin failed: %+v", ch)
	}
}

func TestParseRetryAfter(t *testing.T) {
	if d := parseRetryAfter(""); d != 0 {
		t.Error("empty header must yield 0")
	}
	if d := parseRetryAfter("45"); d != 45*time.Second {
		t.Errorf("seconds form: got %s", d)
	}
	future := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if d := parseRetryAfter(future); d < 80*time.Second || d > 95*time.Second {
		t.Errorf("http-date form: got %s", d)
	}
	if d := parseRetryAfter("garbage"); d != 0 {
		t.Error("garbage must yield 0")
	}
}

// The real doHTTP (not the test seam) must enforce the byte cap.
func TestFetchByteCap(t *testing.T) {
	orig := doHTTP
	defer func() { doHTTP = orig }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := strings.Repeat("x", maxFetchBytes+100)
		_, _ = io.CopyN(w, strings.NewReader(body), int64(len(body)))
	}))
	defer srv.Close()
	out, err := httpGet(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > maxFetchBytes {
		t.Fatalf("byte cap not applied: %d > %d", len(out), maxFetchBytes)
	}
}

// TestLiveTinyFish exercises the real keyless endpoint end to end (protocol,
// headers, parsing). Skipped unless LT_SEARCH_LIVE=1 because the keyless tier
// is quota-limited (50 searches/UTC day, measured 2026-12-21).
func TestLiveTinyFish(t *testing.T) {
	if os.Getenv("LT_SEARCH_LIVE") != "1" {
		t.Skip("set LT_SEARCH_LIVE=1 to run against the live endpoint")
	}
	isolate(t)
	query := fmt.Sprintf("golang module proxy %d", time.Now().UnixNano()) // cache-busting
	out, err := Search(context.Background(), query)
	if err != nil {
		t.Fatalf("live search failed: %v", err)
	}
	if !strings.Contains(out, "Provider: tinyfish") {
		t.Fatalf("expected tinyfish provider, got: %s", out)
	}
	if !strings.Contains(out, "http") {
		t.Fatalf("no URLs in live result: %s", out)
	}
	t.Logf("live result:\n%s", out)
}
