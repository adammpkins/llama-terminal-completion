package search

import (
    "context"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "fmt"
    "time"
)

func TestSearchBingSuccessAndCache(t *testing.T) {
    // Ensure environment for providers.
    os.Unsetenv("LT_SEARCH_URL") //nolint:errcheck
    os.Unsetenv("LT_SEARCH_DISABLE_BING") //nolint:errcheck

    // Prepare mock HTTP getter.
    called := 0
    httpGet = func(ctx context.Context, url string) (string, error) {
        called++
        // Return minimal Bing HTML with one result.
        return `<li class="b_algo"><h2><a href="https://example.com">Example Title</a></h2><p>Example snippet.</p></li>`, nil
    }

    // Clean cache directory.
    cfgDir, _ := os.UserConfigDir()
    cachePath := filepath.Join(cfgDir, "lt", "search-cache")
    os.RemoveAll(cachePath) //nolint:errcheck
    // Also clear cooldowns.
    cdPath := filepath.Join(cfgDir, "lt", "search-cooldowns.json")
    os.Remove(cdPath) //nolint:errcheck

    ctx := context.Background()
    query := "test query"
    out, err := Search(ctx, query)
    if err != nil {
        t.Fatalf("first search error: %v", err)
    }
    if !strings.Contains(out, "Provider: bing-html") || !strings.Contains(out, "Example Title") {
        t.Fatalf("unexpected output: %s", out)
    }
    if called != 1 {
        t.Fatalf("expected httpGet called once, got %d", called)
    }

    // Second call should hit cache and not invoke httpGet.
    called = 0
    out2, err := Search(ctx, query)
    if err != nil {
        t.Fatalf("second search error: %v", err)
    }
    if out2 != out {
        t.Fatalf("cached output differs")
    }
    if called != 0 {
        t.Fatalf("expected httpGet not called on cache hit, got %d", called)
    }
}

func TestSearchBingRateLimitCooldown(t *testing.T) {
    os.Unsetenv("LT_SEARCH_URL") //nolint:errcheck
    os.Unsetenv("LT_SEARCH_DISABLE_BING") //nolint:errcheck

    // First call returns 429 error.
    httpGet = func(ctx context.Context, url string) (string, error) {
        return "", fmt.Errorf("http 429")
    }
    ctx := context.Background()
    _, err := Search(ctx, "rate limit test")
    if err == nil {
        t.Fatalf("expected error on rate limit")
    }
    // Cooldown file should now exist and contain future time for bing.
    cfgDir, _ := os.UserConfigDir()
    cdPath := filepath.Join(cfgDir, "lt", "search-cooldowns.json")
    data, err := os.ReadFile(cdPath)
    if err != nil {
        t.Fatalf("failed to read cooldown file: %v", err)
    }
    if !strings.Contains(string(data), "bing-html") {
        t.Fatalf("cooldown file does not contain bing provider: %s", string(data))
    }
    // Attempt again immediately; should skip Bing due to cooldown and return error.
    httpGet = func(ctx context.Context, url string) (string, error) {
        t.Fatalf("httpGet should not be called due to cooldown")
        return "", nil
    }
    _, err = Search(ctx, "rate limit test")
    if err == nil {
        t.Fatalf("expected error due to all providers failing (cooldown)")
    }
    // Fast-forward time by modifying cooldown file to past.
    // Load, set NextAttempt to past, save.
    cdMap, _ := loadCooldowns()
    info := cdMap["bing-html"]
    info.NextAttempt = time.Now().Add(-1 * time.Minute)
    cdMap["bing-html"] = info
    saveCooldowns(cdMap) //nolint:errcheck
    // Now provider should be attempted again (still failing) and error returned.
    httpGet = func(ctx context.Context, url string) (string, error) {
        return "", fmt.Errorf("http 429 again")
    }
    _, err = Search(ctx, "rate limit test")
    if err == nil {
        t.Fatalf("expected error after cooldown elapsed")
    }
}
