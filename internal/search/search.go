package search

import (
    "context"
    "crypto/sha1"
    "encoding/hex"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "net/http"
    "net/url"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "time"
)

type Result struct {
    Title   string `json:"title"`
    URL     string `json:"url"`
    Snippet string `json:"snippet"`
}

type provider interface {
    name() string
    fetch(ctx context.Context, query string) (string, error)
    parse(raw string) ([]Result, error)
    isEnabled() bool
}

// fetchFunc allows injection for tests.
var httpGet = func(ctx context.Context, url string) (string, error) {
    req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
    if err != nil {
        return "", err
    }
    // Simple UA
    req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LlamaTerm/2.0; +https://github.com/adammpkins/llama-terminal-completion)")
    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        return "", err
    }
    defer resp.Body.Close() //nolint:errcheck
    if resp.StatusCode >= 400 {
        return "", fmt.Errorf("http %d", resp.StatusCode)
    }
    b, err := io.ReadAll(resp.Body)
    if err != nil {
        return "", err
    }
    return string(b), nil
}

// ---------- Providers ----------

type bingProvider struct{}

func (p bingProvider) name() string { return "bing-html" }
func (p bingProvider) isEnabled() bool { return os.Getenv("LT_SEARCH_DISABLE_BING") != "1" }
func (p bingProvider) fetch(ctx context.Context, query string) (string, error) {
    u := "https://www.bing.com/search?q=" + url.QueryEscape(query)
    return httpGet(ctx, u)
}
func (p bingProvider) parse(raw string) ([]Result, error) {
    // Very simple regex to capture <li class="b_algo"> blocks.
    // Extract title, href, and snippet.
    re := regexp.MustCompile(`(?s)<li class="b_algo".*?<h2><a href="([^"]+)"[^>]*>([^<]+)</a></h2>.*?<p>(.*?)</p>`)
    matches := re.FindAllStringSubmatch(raw, -1)
    var res []Result
    for _, m := range matches {
        title := strings.TrimSpace(htmlUnescape(m[2]))
        link := strings.TrimSpace(m[1])
        snippet := strings.TrimSpace(htmlUnescape(m[3]))
        res = append(res, Result{Title: title, URL: link, Snippet: snippet})
    }
    if len(res) == 0 {
        return nil, errors.New("no results parsed")
    }
    return res, nil
}

// Helper to unescape a few HTML entities used in Bing snippets.
func htmlUnescape(s string) string {
    replacer := strings.NewReplacer(
        "&amp;", "&",
        "&lt;", "<",
        "&gt;", ">",
        "&#39;", "'",
        "&quot;", "\"",
    )
    return replacer.Replace(s)
}

type searxngProvider struct{}

func (p searxngProvider) name() string { return "searxng-json" }
func (p searxngProvider) isEnabled() bool { return os.Getenv("LT_SEARCH_URL") != "" }
func (p searxngProvider) fetch(ctx context.Context, query string) (string, error) {
    base := os.Getenv("LT_SEARCH_URL")
    if base == "" {
        return "", errors.New("LT_SEARCH_URL not set")
    }
    u := fmt.Sprintf("%s/search?q=%s&format=json", strings.TrimRight(base, "/"), url.QueryEscape(query))
    return httpGet(ctx, u)
}
func (p searxngProvider) parse(raw string) ([]Result, error) {
    var data struct {
        Results []struct {
            Title   string `json:"title"`
            URL     string `json:"url"`
            Content string `json:"content"`
        } `json:"results"`
    }
    if err := json.Unmarshal([]byte(raw), &data); err != nil {
        return nil, err
    }
    var res []Result
    for _, r := range data.Results {
        res = append(res, Result{Title: r.Title, URL: r.URL, Snippet: r.Content})
    }
    if len(res) == 0 {
        return nil, errors.New("no results")
    }
    return res, nil
}

type wikipediaProvider struct{}

func (p wikipediaProvider) name() string { return "wikipedia-api" }
func (p wikipediaProvider) isEnabled() bool { return true }
func (p wikipediaProvider) fetch(ctx context.Context, query string) (string, error) {
    u := fmt.Sprintf("https://en.wikipedia.org/w/api.php?action=query&list=search&srsearch=%s&format=json&srlimit=10", url.QueryEscape(query))
    return httpGet(ctx, u)
}
func (p wikipediaProvider) parse(raw string) ([]Result, error) {
    var data struct {
        Query struct {
            Search []struct {
                Title   string `json:"title"`
                Snippet string `json:"snippet"`
                PageID  int    `json:"pageid"`
            } `json:"search"`
        } `json:"query"`
    }
    if err := json.Unmarshal([]byte(raw), &data); err != nil {
        return nil, err
    }
    var res []Result
    for _, s := range data.Query.Search {
        url := fmt.Sprintf("https://en.wikipedia.org/?curid=%d", s.PageID)
        // Snippet contains HTML tags; strip them simply.
        snippet := regexp.MustCompile("<[^>]+>").ReplaceAllString(s.Snippet, "")
        res = append(res, Result{Title: s.Title, URL: url, Snippet: snippet})
    }
    if len(res) == 0 {
        return nil, errors.New("no results")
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
    dir := filepath.Dir(cooldownFilePath)
    os.MkdirAll(dir, 0o755) //nolint:errcheck
    return os.WriteFile(cooldownFilePath, data, 0o644)
}

func setCooldown(name string, typ string) {
    // typ: "rate", "captcha", "forbidden", "network"
    now := time.Now()
    cdMap, _ := loadCooldowns()
    info := cdMap[name]
    info.FailCount++
    var dur time.Duration
    switch typ {
    case "rate":
        base := 60 * time.Second
        factor := 2 << (info.FailCount - 1) // exponential
        if factor > 10 {
            factor = 10
        }
        dur = time.Duration(factor) * base
        if dur > 10*time.Minute {
            dur = 10 * time.Minute
        }
    case "captcha":
        dur = 15 * time.Minute
    case "forbidden":
        dur = 24 * time.Hour
    case "network":
        dur = 5 * time.Minute
    default:
        dur = 60 * time.Second
    }
    info.NextAttempt = now.Add(dur)
    cdMap[name] = info
    saveCooldowns(cdMap) //nolint:errcheck
}

func canAttempt(name string) bool {
    cdMap, _ := loadCooldowns()
    info, ok := cdMap[name]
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
    // freshness keywords
    fresh := strings.Contains(strings.ToLower(query), "latest") || strings.Contains(strings.ToLower(query), "today") || strings.Contains(strings.ToLower(query), "news") || strings.Contains(strings.ToLower(query), "release") || strings.Contains(strings.ToLower(query), "price") || strings.Contains(strings.ToLower(query), "version") || strings.Contains(strings.ToLower(query), "changelog")
    ttl := 24 * time.Hour
    if fresh {
        ttl = time.Hour
    }
    return time.Since(entry.Fetched) < ttl
}

// ---------- Public Search ----------

func Search(ctx context.Context, query string) (string, error) {
    norm := strings.TrimSpace(strings.ToLower(query))
    cacheKey := "search:" + norm
    if entry, err := loadCache(cacheKey); err == nil && isFresh(entry, norm) {
        return formatResults(entry.Provider, entry.Result), nil
    }
    providers := []provider{bingProvider{}, searxngProvider{}, wikipediaProvider{}}
    var lastErr error
    for _, p := range providers {
        if !p.isEnabled() {
            continue
        }
        if !canAttempt(p.name()) {
            continue
        }
        raw, err := p.fetch(ctx, query)
        if err != nil {
            // classify error for cooldown
            if strings.Contains(err.Error(), "429") {
                setCooldown(p.name(), "rate")
            } else if strings.Contains(strings.ToLower(err.Error()), "captcha") || strings.Contains(strings.ToLower(err.Error()), "checking you are not a bot") {
                setCooldown(p.name(), "captcha")
            } else if strings.Contains(err.Error(), "403") && p.name() == "searxng-json" {
                setCooldown(p.name(), "forbidden")
            } else {
                setCooldown(p.name(), "network")
            }
            lastErr = err
            continue
        }
        results, err := p.parse(raw)
        if err != nil {
            // parsing failure considered a provider failure
            setCooldown(p.name(), "network")
            lastErr = err
            continue
        }
        // success – cache and return formatted string
        entry := cachedEntry{Provider: p.name(), Query: query, Result: results, Fetched: time.Now()}
        saveCache(cacheKey, entry) //nolint:errcheck
        return formatResults(p.name(), results), nil
    }
    if lastErr != nil {
        return "", fmt.Errorf("all providers failed: %w", lastErr)
    }
    return "", errors.New("no enabled providers")
}

func formatResults(provider string, results []Result) string {
    var sb strings.Builder
    sb.WriteString("Provider: ")
    sb.WriteString(provider)
    sb.WriteString("\n")
    for _, r := range results {
        fmt.Fprintf(&sb, "%s\n%s\n%s\n\n", r.Title, r.URL, r.Snippet)
    }
    return strings.TrimSpace(sb.String())
}
