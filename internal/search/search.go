// Package search implements the web_search provider chain: per-query
// failover across keyless (and optionally keyed) backends, with persisted
// cooldowns and a TTL result cache.
//
// Default chain (tried in order; first success wins):
//
//  1. tinyfish  - TinyFish hosted MCP in keyless mode (web + news search;
//     30 requests/min and 50 searches/UTC day, measured 2026-12-21)
//  2. tavily    - keyed opt-in: set TAVILY_API_KEY (1,000 free credits/month)
//  3. bing-html - Bing HTML scrape; ToS gray zone, disable with LT_SEARCH_DISABLE_BING=1
//  4. searxng   - LT_SEARCH_URL pins your own instance (then it is the SOLE
//     provider); otherwise the first healthy instance from a small
//     built-in public list (public instances are hostile by
//     default: 0/92 served JSON in the 2026-12-21 field test)
//  5. wikipedia - Wikipedia search API; narrow but decade-stable long tail
//
// Cooldowns (persisted under <config>/lt/search-cooldowns.json):
//
//	429 / rate limit : Retry-After if present, else 60s * 2^(repeats-1), cap 10m
//	captcha / JS wall: 15m
//	403 on JSON API  : 24h
//	network / timeout: 5m
//
// Results are cached under <config>/lt/search-cache with a 24h TTL (1h for
// freshness-sensitive queries). An empty-but-valid result set is NOT a
// failure: legitimate zero-hit queries are served and cached as-is.
package search

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Result is one ranked search hit.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// provider is one rung of the failover chain.
type provider interface {
	name() string
	// jsonAPI reports whether the backend speaks a JSON API; a 403 there
	// means ban/misconfiguration (24h cooldown) rather than a scrape wall.
	jsonAPI() bool
	enabled() bool
	fetch(ctx context.Context, query string) (string, error)
	parse(raw string) ([]Result, error)
}

// maxFetchBytes caps any fetched payload (2 MiB) so a hostile or buggy
// response cannot exhaust memory.
const maxFetchBytes = 2 << 20

const userAgent = "Mozilla/5.0 (compatible; LlamaTerm/2.0; +https://github.com/adammpkins/llama-terminal-completion)"

// httpClient bounds every outbound request.
var httpClient = &http.Client{Timeout: 20 * time.Second}

// httpError is a classified HTTP failure (status >= 400).
type httpError struct {
	status     int
	retryAfter time.Duration
}

func (e *httpError) Error() string {
	if e.retryAfter > 0 {
		return fmt.Sprintf("http %d (Retry-After: %s)", e.status, e.retryAfter)
	}
	return fmt.Sprintf("http %d", e.status)
}

// doHTTP performs one request, applies the byte cap, and classifies HTTP
// failures. It is the single injection seam for tests.
var doHTTP = func(req *http.Request) ([]byte, error) {
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode >= 400 {
		return nil, &httpError{status: resp.StatusCode, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFetchBytes {
		b = b[:maxFetchBytes]
	}
	return b, nil
}

func httpGet(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	b, err := doHTTP(req)
	return string(b), err
}

func parseRetryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// challengePatterns identify bot walls that often arrive with HTTP 200.
var challengePatterns = []string{
	"captcha",
	"checking you are not a bot",
	"are you a robot",
	"javascript required",
	"js challenge",
	"anubis",
	"verifying you are",
	"making sure you're not a bot",
	"select all squares",
	"proof-of-work",
}

func looksLikeChallenge(body string) bool {
	low := strings.ToLower(body)
	for _, p := range challengePatterns {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// ---------- TinyFish (keyless MCP, chain head) ----------

// tinyFishEndpoint is the hosted MCP endpoint. Verified end-to-end
// 2026-12-21: stateless JSON-RPC (no session id), keyless tier serves the
// "search" tool only, 30 req/min, 50 searches/UTC day.
const tinyFishEndpoint = "https://agent.tinyfish.ai/mcp"

type tinyFishProvider struct{}

func (p tinyFishProvider) name() string  { return "tinyfish" }
func (p tinyFishProvider) jsonAPI() bool { return true }
func (p tinyFishProvider) enabled() bool { return true }

func (p tinyFishProvider) fetch(ctx context.Context, query string) (string, error) {
	body, err := tinyFishCall(ctx, "tools/call", map[string]any{
		"name":      "search",
		"arguments": map[string]any{"query": query},
	})
	if err != nil {
		return "", err
	}
	var envelope struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", fmt.Errorf("tinyfish: malformed response: %w", err)
	}
	if envelope.Error != nil {
		return "", fmt.Errorf("tinyfish: %s", envelope.Error.Message)
	}
	var sb strings.Builder
	for _, c := range envelope.Result.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	if strings.TrimSpace(sb.String()) == "" {
		return "", errors.New("tinyfish: empty result")
	}
	return sb.String(), nil
}

// tinyFishCall posts one JSON-RPC request to the TinyFish MCP endpoint.
func tinyFishCall(ctx context.Context, method string, params any) ([]byte, error) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tinyFishEndpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-TinyFish-Access-Mode", "keyless")
	body, err := doHTTP(req)
	if err != nil {
		return nil, err
	}
	// The server answers plain JSON today; some MCP servers stream SSE.
	// Unwrap "data:" payloads if we ever get those.
	if isSSE(body) {
		body = sseLastData(body)
	}
	return body, nil
}

func isSSE(body []byte) bool {
	t := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.HasPrefix(t, "event:") || strings.HasPrefix(t, "data:")
}

func sseLastData(body []byte) []byte {
	var last []byte
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			if d := strings.TrimSpace(strings.TrimPrefix(line, "data:")); d != "" {
				last = []byte(d)
			}
		}
	}
	if last == nil {
		return body
	}
	return last
}

func (p tinyFishProvider) parse(raw string) ([]Result, error) {
	// The search tool returns its payload as a JSON document embedded in the
	// text content. That document is occasionally malformed (unescaped quotes
	// inside snippets - observed live 2026-12-21), so strict parsing gets a
	// lenient fallback before we give up.
	if res, err := parseTinyFishStrict(raw); err == nil && len(res) >= 0 {
		return res, nil
	}
	if res := parseTinyFishLenient(raw); len(res) > 0 {
		return res, nil
	}
	return nil, errors.New("tinyfish: no results parsed")
}

func parseTinyFishStrict(raw string) ([]Result, error) {
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	res := make([]Result, 0, len(doc.Results))
	for _, r := range doc.Results {
		res = append(res, Result{Title: html.UnescapeString(r.Title), URL: r.URL, Snippet: html.UnescapeString(r.Snippet)})
	}
	return res, nil
}

var (
	lenientTitleRe = regexp.MustCompile(`"title"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	lenientURLRe   = regexp.MustCompile(`"url"\s*:\s*"([^"]+)"`)
	lenientSnipRe  = regexp.MustCompile(`(?s)"snippet"\s*:\s*"(.*?)"\s*,\s*"title"`)
)

// parseTinyFishLenient recovers (title, url, snippet) triples from a broken
// JSON document by slicing it at "position" anchors - one per result object.
func parseTinyFishLenient(raw string) []Result {
	var res []Result
	const anchor = `"position"`
	start := 0
	for {
		i := strings.Index(raw[start:], anchor)
		if i < 0 {
			break
		}
		i += start
		rest := raw[i+len(anchor):]
		j := strings.Index(rest, anchor)
		var block string
		if j < 0 {
			block = rest
		} else {
			block = rest[:j]
		}
		var r Result
		if m := lenientTitleRe.FindStringSubmatch(block); m != nil {
			r.Title = html.UnescapeString(jsonUnescape(m[1]))
		}
		if m := lenientURLRe.FindStringSubmatch(block); m != nil {
			r.URL = m[1]
		}
		if m := lenientSnipRe.FindStringSubmatch(block); m != nil {
			r.Snippet = html.UnescapeString(jsonUnescape(m[1]))
		}
		if r.URL != "" {
			res = append(res, r)
		}
		start = i + len(anchor) + len(block)
	}
	return res
}

func jsonUnescape(s string) string {
	if q, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return q
	}
	return strings.NewReplacer(`\"`, `"`, `\\n`, "\n", `\\t`, "\t", `\\\\`, `\`).Replace(s)
}

// ---------- Tavily (keyed opt-in) ----------

type tavilyProvider struct{}

func (p tavilyProvider) name() string  { return "tavily" }
func (p tavilyProvider) jsonAPI() bool { return true }
func (p tavilyProvider) enabled() bool { return os.Getenv("TAVILY_API_KEY") != "" }

func (p tavilyProvider) fetch(ctx context.Context, query string) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"api_key":     os.Getenv("TAVILY_API_KEY"),
		"query":       query,
		"max_results": 10,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.tavily.com/search", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	b, err := doHTTP(req)
	return string(b), err
}

func (p tavilyProvider) parse(raw string) ([]Result, error) {
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	res := make([]Result, 0, len(doc.Results))
	for _, r := range doc.Results {
		res = append(res, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	return res, nil
}

// ---------- Bing HTML (ToS gray zone; escape hatch LT_SEARCH_DISABLE_BING=1) ----------

type bingProvider struct{}

func (p bingProvider) name() string  { return "bing-html" }
func (p bingProvider) jsonAPI() bool { return false }
func (p bingProvider) enabled() bool { return os.Getenv("LT_SEARCH_DISABLE_BING") != "1" }

func (p bingProvider) fetch(ctx context.Context, query string) (string, error) {
	return httpGet(ctx, "https://www.bing.com/search?q="+url.QueryEscape(query))
}

var bingResultRe = regexp.MustCompile(`(?s)<li class="b_algo".*?<h2><a href="([^"]+)"[^>]*>([^<]+)</a></h2>.*?<p>(.*?)</p>`)

func (p bingProvider) parse(raw string) ([]Result, error) {
	matches := bingResultRe.FindAllStringSubmatch(raw, -1)
	res := make([]Result, 0, len(matches))
	for _, m := range matches {
		res = append(res, Result{
			Title:   strings.TrimSpace(html.UnescapeString(m[2])),
			URL:     strings.TrimSpace(m[1]),
			Snippet: strings.TrimSpace(html.UnescapeString(m[3])),
		})
	}
	if len(res) == 0 {
		// For an HTML scrape, zero blocks usually means a wall or markup
		// change rather than a true zero-hit, so this is a failure.
		return nil, errors.New("no results parsed")
	}
	return res, nil
}

// ---------- SearXNG (pinned instance or built-in health-checked list) ----------

// builtInSearXNG is a small curated public-instance list. Public instances
// are hostile by default (0/92 served format=json in the 2026-12-21 field
// test), so this rung usually contributes nothing until a user pins their
// own instance via LT_SEARCH_URL. Health is probed at runtime and cached 24h.
var builtInSearXNG = []string{
	"https://searx.be",
	"https://search.bus-hit.me",
	"https://paulgo.io",
	"https://priv.au",
	"https://searx.tiekoetter.com",
	"https://search.ononoki.org",
}

type searxngProvider struct{}

func (p searxngProvider) name() string  { return "searxng-json" }
func (p searxngProvider) jsonAPI() bool { return true }
func (p searxngProvider) enabled() bool { return true }

func (p searxngProvider) fetch(ctx context.Context, query string) (string, error) {
	base := os.Getenv("LT_SEARCH_URL")
	if base == "" {
		b, ok := resolveSearXNGBase(ctx)
		if !ok {
			return "", errors.New("no healthy searxng instance available")
		}
		base = b
	}
	u := fmt.Sprintf("%s/search?q=%s&format=json", strings.TrimRight(base, "/"), url.QueryEscape(query))
	return httpGet(ctx, u)
}

func (p searxngProvider) parse(raw string) ([]Result, error) {
	var doc struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	res := make([]Result, 0, len(doc.Results))
	for _, r := range doc.Results {
		res = append(res, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
	}
	return res, nil
}

// resolveSearXNGBase picks the first healthy built-in instance, probing in
// parallel and caching the outcome for 24h. Injectable for tests.
var resolveSearXNGBase = func(ctx context.Context) (string, bool) {
	if bases := loadHealthySearXNG(); len(bases) > 0 {
		return bases[0], true
	}
	healthy := probeSearXNGInstances(ctx, builtInSearXNG)
	saveHealthySearXNG(healthy)
	if len(healthy) == 0 {
		return "", false
	}
	return healthy[0], true
}

type searxngHealth struct {
	CheckedAt time.Time `json:"checked_at"`
	Healthy   []string  `json:"healthy"`
}

var searxngHealthFile = func() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "searxng-health.json"
	}
	return filepath.Join(cfg, "lt", "searxng-health.json")
}()

func loadHealthySearXNG() []string {
	data, err := os.ReadFile(searxngHealthFile)
	if err != nil {
		return nil
	}
	var h searxngHealth
	if err := json.Unmarshal(data, &h); err != nil {
		return nil
	}
	if time.Since(h.CheckedAt) > 24*time.Hour {
		return nil
	}
	return h.Healthy
}

func saveHealthySearXNG(healthy []string) {
	data, err := json.MarshalIndent(searxngHealth{CheckedAt: time.Now(), Healthy: healthy}, "", "  ")
	if err != nil {
		return
	}
	os.MkdirAll(filepath.Dir(searxngHealthFile), 0o755) //nolint:errcheck
	_ = os.WriteFile(searxngHealthFile, data, 0o644)
}

func probeSearXNGInstances(ctx context.Context, bases []string) []string {
	type outcome struct {
		base string
		ok   bool
	}
	ch := make(chan outcome, len(bases))
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, b := range bases {
		go func(base string) {
			u := strings.TrimRight(base, "/") + "/search?q=test&format=json"
			raw, err := httpGet(probeCtx, u)
			ok := err == nil && strings.Contains(raw, `"results"`)
			ch <- outcome{base: base, ok: ok}
		}(b)
	}
	var healthy []string
	for range bases {
		o := <-ch
		if o.ok {
			healthy = append(healthy, o.base)
		}
	}
	return healthy
}

// ---------- Wikipedia (long-tail guarantee) ----------

type wikipediaProvider struct{}

func (p wikipediaProvider) name() string  { return "wikipedia-api" }
func (p wikipediaProvider) jsonAPI() bool { return true }
func (p wikipediaProvider) enabled() bool { return true }

func (p wikipediaProvider) fetch(ctx context.Context, query string) (string, error) {
	u := "https://en.wikipedia.org/w/api.php?action=query&list=search&srsearch=" +
		url.QueryEscape(query) + "&format=json&srlimit=10"
	return httpGet(ctx, u)
}

var wikiTagRe = regexp.MustCompile(`<[^>]+>`)

func (p wikipediaProvider) parse(raw string) ([]Result, error) {
	var doc struct {
		Query struct {
			Search []struct {
				Title   string `json:"title"`
				Snippet string `json:"snippet"`
				PageID  int    `json:"pageid"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	res := make([]Result, 0, len(doc.Query.Search))
	for _, s := range doc.Query.Search {
		res = append(res, Result{
			Title:   s.Title,
			URL:     fmt.Sprintf("https://en.wikipedia.org/?curid=%d", s.PageID),
			Snippet: wikiTagRe.ReplaceAllString(s.Snippet, ""),
		})
	}
	return res, nil
}

// ---------- Cooldown handling ----------

type cooldownInfo struct {
	NextAttempt time.Time `json:"next_attempt"`
	FailCount   int       `json:"fail_count"`
}

var cooldownFilePath = func() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "search-cooldowns.json"
	}
	return filepath.Join(cfg, "lt", "search-cooldowns.json")
}()

func loadCooldowns() (map[string]cooldownInfo, error) {
	m := make(map[string]cooldownInfo)
	data, err := os.ReadFile(cooldownFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func saveCooldowns(m map[string]cooldownInfo) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	os.MkdirAll(filepath.Dir(cooldownFilePath), 0o755) //nolint:errcheck
	return os.WriteFile(cooldownFilePath, data, 0o644)
}

// setCooldown records a failure. typ is one of "rate", "captcha",
// "forbidden", "network"; explicit overrides the computed duration (used to
// honor Retry-After on 429s).
func setCooldown(name, typ string, explicit time.Duration) {
	m, err := loadCooldowns()
	if err != nil {
		return
	}
	info := m[name]
	info.FailCount++
	var dur time.Duration
	switch typ {
	case "rate":
		if explicit > 0 {
			dur = explicit
		} else {
			exp := info.FailCount - 1
			if exp > 4 {
				exp = 4
			}
			dur = time.Duration(1<<uint(exp)) * 60 * time.Second
		}
		if dur > 10*time.Minute {
			dur = 10 * time.Minute
		}
	case "captcha":
		dur = 15 * time.Minute
	case "forbidden":
		dur = 24 * time.Hour
	default: // network
		dur = 5 * time.Minute
	}
	info.NextAttempt = time.Now().Add(dur)
	m[name] = info
	_ = saveCooldowns(m)
}

// clearCooldown resets the repeat counter on success (spec: cooldowns reset
// on first success).
func clearCooldown(name string) {
	m, err := loadCooldowns()
	if err != nil {
		return
	}
	info, ok := m[name]
	if !ok {
		return
	}
	if info.FailCount == 0 && time.Now().After(info.NextAttempt) {
		return
	}
	info.FailCount = 0
	m[name] = info
	_ = saveCooldowns(m)
}

func canAttempt(name string) bool {
	m, err := loadCooldowns()
	if err != nil {
		return true
	}
	info, ok := m[name]
	if !ok {
		return true
	}
	return time.Now().After(info.NextAttempt)
}

// ---------- Cache handling ----------

var cacheDir = func() string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "search-cache"
	}
	return filepath.Join(cfg, "lt", "search-cache")
}()

func cachePath(key string) string {
	h := sha1.Sum([]byte(key))
	return filepath.Join(cacheDir, hex.EncodeToString(h[:]))
}

type cachedEntry struct {
	Provider string    `json:"provider"`
	Query    string    `json:"query"`
	Result   []Result  `json:"result"`
	Fetched  time.Time `json:"fetched"`
}

func loadCache(key string) (*cachedEntry, error) {
	p := cachePath(key)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var e cachedEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	return &e, nil
}

func saveCache(key string, entry cachedEntry) error {
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	os.MkdirAll(cacheDir, 0o755) //nolint:errcheck
	return os.WriteFile(cachePath(key), data, 0o644)
}

func isFresh(entry *cachedEntry, query string) bool {
	// Freshness-sensitive queries get a shorter TTL.
	fresh := strings.Contains(query, "latest") || strings.Contains(query, "today") ||
		strings.Contains(query, "news") || strings.Contains(query, "release") ||
		strings.Contains(query, "price") || strings.Contains(query, "version") ||
		strings.Contains(query, "changelog")
	ttl := 24 * time.Hour
	if fresh {
		ttl = time.Hour
	}
	return time.Since(entry.Fetched) < ttl
}

// ---------- Chain ----------

// providerChain returns the ordered rungs for the current environment.
// LT_SEARCH_PROVIDER=name forces a single rung (debug aid; an unknown name
// disables the chain entirely). LT_SEARCH_URL pins a SearXNG instance,
// which then becomes the sole provider.
func providerChain() []provider {
	all := []provider{tinyFishProvider{}, tavilyProvider{}, bingProvider{}, searxngProvider{}, wikipediaProvider{}}
	if name := os.Getenv("LT_SEARCH_PROVIDER"); name != "" {
		for _, p := range all {
			if p.name() == name {
				return []provider{p}
			}
		}
		return nil
	}
	if os.Getenv("LT_SEARCH_URL") != "" {
		return []provider{searxngProvider{}}
	}
	return all
}

type chainFailure struct {
	provider string
	network  bool // transport-level failure (counts toward the air-gap verdict)
	skipped  bool // cooling down, never attempted
	err      error
}

var wsRe = regexp.MustCompile(`\s+`)

func normalizeQuery(q string) string {
	return wsRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(q)), " ")
}

// Search runs the provider chain for one query and returns formatted
// results. The first provider that yields parseable results wins; an
// empty-but-valid set is a success (legitimate zero-hit) and is cached.
func Search(ctx context.Context, query string) (string, error) {
	norm := normalizeQuery(query)
	cacheKey := "search:" + norm
	if entry, err := loadCache(cacheKey); err == nil && isFresh(entry, norm) {
		return formatResults(entry.Provider, entry.Result), nil
	}

	var failures []chainFailure
	var lastErr error
	for _, p := range providerChain() {
		if !p.enabled() {
			continue
		}
		if !canAttempt(p.name()) {
			failures = append(failures, chainFailure{provider: p.name(), skipped: true, err: errors.New("cooling down")})
			continue
		}
		raw, err := p.fetch(ctx, query)
		if err != nil {
			var he *httpError
			switch {
			case errors.As(err, &he) && he.status == 429:
				setCooldown(p.name(), "rate", he.retryAfter)
			case errors.As(err, &he) && he.status == 403 && p.jsonAPI():
				setCooldown(p.name(), "forbidden", 0)
			default:
				setCooldown(p.name(), "network", 0)
			}
			isNet := !errors.As(err, &he)
			failures = append(failures, chainFailure{provider: p.name(), network: isNet, err: err})
			lastErr = err
			continue
		}
		if looksLikeChallenge(raw) {
			setCooldown(p.name(), "captcha", 0)
			e := fmt.Errorf("%s: bot challenge page returned", p.name())
			failures = append(failures, chainFailure{provider: p.name(), err: e})
			lastErr = e
			continue
		}
		results, err := p.parse(raw)
		if err != nil {
			// Responded but unusable: try the next rung without a cooldown
			// (transient parse problems should not burn 5 minutes).
			e := fmt.Errorf("%s: %w", p.name(), err)
			failures = append(failures, chainFailure{provider: p.name(), err: e})
			lastErr = e
			continue
		}
		clearCooldown(p.name())
		_ = saveCache(cacheKey, cachedEntry{Provider: p.name(), Query: query, Result: results, Fetched: time.Now()})
		return formatResults(p.name(), results), nil
	}

	if len(failures) == 0 {
		return "", errors.New("web_search: no enabled providers (check LT_SEARCH_PROVIDER, LT_SEARCH_URL and LT_SEARCH_DISABLE_BING)")
	}
	attempted := 0
	allNetwork := true
	for _, f := range failures {
		if f.skipped {
			continue
		}
		attempted++
		if !f.network {
			allNetwork = false
		}
	}
	if attempted > 0 && allNetwork {
		return "", fmt.Errorf("web_search unavailable: all providers unreachable (offline or firewalled?) - %w", lastErr)
	}
	return "", fmt.Errorf("web_search: all providers failed - %w", lastErr)
}

func formatResults(provider string, results []Result) string {
	if len(results) == 0 {
		return "Provider: " + provider + "\n(no results)"
	}
	var sb strings.Builder
	sb.WriteString("Provider: ")
	sb.WriteString(provider)
	sb.WriteString("\n")
	for _, r := range results {
		fmt.Fprintf(&sb, "%s\n%s\n%s\n\n", r.Title, r.URL, r.Snippet)
	}
	return strings.TrimSpace(sb.String())
}
