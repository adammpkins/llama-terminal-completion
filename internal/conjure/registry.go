package conjure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

// DefaultRegistry is where shared recipes live.
const DefaultRegistry = "https://raw.githubusercontent.com/adammpkins/lt-commands/main"

// ErrNoRecipe means that the registry does not have the recipe asked for.
var ErrNoRecipe = errors.New("the registry does not have that recipe")

// Entry is one line of the registry's index.json.
type Entry struct {
	Name  string `json:"name"`
	Usage string `json:"usage"`
	About string `json:"about"`
}

// Registry reads the shared recipes from a public Git repository over HTTPS.
// There is no server: the files are served as they are.
type Registry struct {
	URL  string
	HTTP *http.Client
}

const (
	registryTimeout = 10 * time.Second
	maxIndexBytes   = 4 << 20
	maxRecipeBytes  = 256 << 10
)

// Index reads the registry's list of recipes. Entries whose name a command
// could not have are dropped rather than failing the whole list.
func (g Registry) Index(ctx context.Context) ([]Entry, error) {
	b, err := g.get(ctx, g.base()+"/index.json", maxIndexBytes, nil)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, fmt.Errorf("read the index: %w", err)
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if ValidName(e.Name) != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Recipe fetches one recipe by name. The file must parse as a recipe and be
// named the same as the one asked for.
func (g Registry) Recipe(ctx context.Context, name string) (Recipe, error) {
	if err := ValidName(name); err != nil {
		return Recipe{}, err
	}
	b, err := g.get(ctx, g.base()+"/commands/"+name+".yaml", maxRecipeBytes, ErrNoRecipe)
	if err != nil {
		return Recipe{}, err
	}
	r, err := ParseRecipe(b)
	if err != nil {
		return Recipe{}, err
	}
	if r.Name != name {
		return Recipe{}, fmt.Errorf("the registry's file for %s holds a recipe named %q", name, r.Name)
	}
	return r, nil
}

func (g Registry) base() string { return strings.TrimSuffix(g.URL, "/") }

// client returns the HTTP client g uses; without one it makes a default with
// the registry timeout.
func (g Registry) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return &http.Client{Timeout: registryTimeout}
}

// get fetches one file of the registry. Only status 200 counts, more than
// limit bytes is an error, and on a 404 it wraps missing, when given.
func (g Registry) get(ctx context.Context, raw string, limit int, missing error) ([]byte, error) {
	u, err := allowedURL(raw)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	c := *g.client()
	host := u.Host
	// A redirect may only stay on the same host and may not leave https
	// (http on the same loopback host, for tests). Anything else is refused.
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("the registry redirects too often")
		}
		if req.URL.Host != host {
			return fmt.Errorf("the registry redirects to another host, %s", req.URL.Host)
		}
		_, err := allowedURL(req.URL.String())
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound && missing != nil {
			return nil, fmt.Errorf("%w: %s", missing, path.Base(u.Path))
		}
		return nil, fmt.Errorf("%s: status %d", u.Host, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%s is larger than %s", u.Path, sizeLabel(limit))
	}
	return b, nil
}

// allowedURL reports whether raw may be fetched: https anywhere, and http on
// 127.0.0.1 or localhost, for tests.
func allowedURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%q is not a URL", raw)
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		if h := u.Hostname(); h == "127.0.0.1" || h == "localhost" {
			return u, nil
		}
		return nil, fmt.Errorf("%s is not https; only https registries are read", raw)
	default:
		return nil, fmt.Errorf("%s is not an http(s) URL", raw)
	}
}

func sizeLabel(limit int) string {
	if limit >= 1<<20 {
		return fmt.Sprintf("%d MB", limit>>20)
	}
	return fmt.Sprintf("%d KiB", limit>>10)
}

// Search keeps every entry in which all words of query appear, in the name,
// usage or about, any case. Entries whose name matches come first, then the
// rest; both sorted by name. An empty query keeps everything.
func Search(entries []Entry, query string) []Entry {
	words := strings.Fields(strings.ToLower(query))
	has := func(text string) bool {
		text = strings.ToLower(text)
		for _, w := range words {
			if !strings.Contains(text, w) {
				return false
			}
		}
		return true
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if has(e.Name + "\n" + e.Usage + "\n" + e.About) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		fi, fj := has(out[i].Name), has(out[j].Name)
		if fi != fj {
			return fi
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Index makes the registry's index.json from recipes, sorted by name. About
// is the first line of the recipe's About.
func Index(recipes []Recipe) []Entry {
	out := make([]Entry, 0, len(recipes))
	for _, r := range recipes {
		first, _, _ := strings.Cut(r.About, "\n")
		out = append(out, Entry{Name: r.Name, Usage: r.Usage, About: first})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
