package conjure

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// registryServer serves an index and one recipe file per recipe, like the
// public repository does.
func registryServer(t *testing.T, entries []Entry, recipes map[string]Recipe) *httptest.Server {
	t.Helper()
	idx, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.json" {
			_, _ = w.Write(idx)
			return
		}
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/commands/"), ".yaml")
		if rec, ok := recipes[name]; ok {
			b, err := rec.YAML()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
}

func TestRegistryFetch(t *testing.T) {
	ts := registryServer(t,
		[]Entry{{Name: "csvsum", Usage: "csvsum <column>", About: "Adds up a column."}, {Name: "slug", Usage: "slug", About: "Makes slugs."}},
		map[string]Recipe{"csvsum": sample("csvsum")})
	defer ts.Close()
	g := Registry{URL: ts.URL}
	entries, err := g.Index(context.Background())
	if err != nil || len(entries) != 2 || entries[0].Name != "csvsum" {
		t.Fatalf("%+v %v", entries, err)
	}
	r, err := g.Recipe(context.Background(), "csvsum")
	if err != nil || !reflect.DeepEqual(r, sample("csvsum")) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := g.Recipe(context.Background(), "gone"); !errors.Is(err, ErrNoRecipe) {
		t.Errorf("a missing recipe: %v", err)
	}
	if _, err := g.Recipe(context.Background(), "Bad Name"); err == nil {
		t.Error("a bad name was fetched")
	}
}

func TestRegistryLimits(t *testing.T) {
	big := make([]byte, maxIndexBytes+1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(big)
	}))
	defer ts.Close()
	g := Registry{URL: ts.URL}
	if _, err := g.Index(context.Background()); err == nil || !strings.Contains(err.Error(), "4 MB") {
		t.Errorf("a big index: %v", err)
	}
	bigr := make([]byte, maxRecipeBytes+1)
	tsr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bigr)
	}))
	defer tsr.Close()
	gr := Registry{URL: tsr.URL}
	if _, err := gr.Recipe(context.Background(), "csvsum"); err == nil || !strings.Contains(err.Error(), "256 KiB") {
		t.Errorf("a big recipe: %v", err)
	}
}

func TestRegistryDropsBadNames(t *testing.T) {
	ts := registryServer(t, []Entry{{Name: "ok"}, {Name: "con"}, {Name: "Bad Name"}, {Name: ""}}, nil)
	defer ts.Close()
	entries, err := Registry{URL: ts.URL}.Index(context.Background())
	if err != nil || len(entries) != 1 || entries[0].Name != "ok" {
		t.Errorf("%+v %v", entries, err)
	}
}

func TestRegistryWrongNameInside(t *testing.T) {
	// The file slug.yaml holds a recipe named csvsum.
	ts := registryServer(t, nil, map[string]Recipe{"slug": sample("csvsum")})
	defer ts.Close()
	g := Registry{URL: ts.URL}
	if _, err := g.Recipe(context.Background(), "slug"); err == nil || !strings.Contains(err.Error(), "named") {
		t.Errorf("%v", err)
	}
}

func TestRegistryRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer target.Close()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/index.json", http.StatusFound)
	}))
	defer ts.Close()
	g := Registry{URL: ts.URL}
	if _, err := g.Index(context.Background()); err == nil || !strings.Contains(err.Error(), "another host") {
		t.Errorf("a redirect to another host: %v", err)
	}
	var redirected bool
	same := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !redirected {
			redirected = true
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer same.Close()
	gs := Registry{URL: same.URL}
	if _, err := gs.Index(context.Background()); err != nil {
		t.Errorf("a redirect on the same host: %v", err)
	}
}

func TestRegistryRefusesPlainHTTP(t *testing.T) {
	g := Registry{URL: "http://example.com"}
	if _, err := g.Index(context.Background()); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("%v", err)
	}
	gf := Registry{URL: "ftp://example.com"}
	if _, err := gf.Index(context.Background()); err == nil {
		t.Errorf("%v", err)
	}
}

func TestRegistrySearch(t *testing.T) {
	entries := []Entry{
		{Name: "addsum", Usage: "addsum", About: "Does other things."},
		{Name: "other", Usage: "other", About: "Add sums together."},
		{Name: "csvsum", Usage: "csvsum <column>", About: "Adds up a column."},
		{Name: "slug", Usage: "slug", About: "Makes a web address part."},
	}
	got := Search(entries, "")
	if len(got) != 4 || got[0].Name != "addsum" || got[3].Name != "slug" {
		t.Errorf("an empty query keeps all, by name: %+v", got)
	}
	got = Search(entries, "add sum")
	if len(got) != 3 || got[0].Name != "addsum" || got[1].Name != "csvsum" || got[2].Name != "other" {
		t.Errorf("every word, any case, a name match first: %+v", got)
	}
	got = Search(entries, "address")
	if len(got) != 1 || got[0].Name != "slug" {
		t.Errorf("the about counts too: %+v", got)
	}
	if got = Search(entries, "nothing here"); len(got) != 0 {
		t.Errorf("no match: %+v", got)
	}
}

func TestRegistryIndex(t *testing.T) {
	entries := Index([]Recipe{sample("slug"), sample("csvsum")})
	if len(entries) != 2 || entries[0].Name != "csvsum" || entries[1].Name != "slug" {
		t.Errorf("%+v", entries)
	}
	if entries[0].About != "Adds up a column." {
		t.Errorf("the first line only: %q", entries[0].About)
	}
	if entries[0].Usage != "csvsum <column>" {
		t.Errorf("%q", entries[0].Usage)
	}
}

func TestSearchFindsWordsSpreadOverNameAndAbout(t *testing.T) {
	got := Search([]Entry{{Name: "slug", About: "Turns a title into a web address"}}, "slug address")
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestRegistryStopsAnEndlessRedirect(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	if _, err := (Registry{URL: srv.URL}).Index(t.Context()); err == nil || hits > 10 {
		t.Fatalf("err %v after %d requests", err, hits)
	}
}
