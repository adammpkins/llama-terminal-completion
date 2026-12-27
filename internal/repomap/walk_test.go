package repomap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSkipIsNeverAskedAboutTheRoot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc KeepMe() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The way the CLI uses it: only what git lists stays.
	out, err := Build(context.Background(), dir, Options{MaxTokens: 100, Skip: func(rel string) bool { return rel != "a.go" }})
	if err != nil || !strings.Contains(out, "KeepMe") {
		t.Errorf("%q, %v", out, err)
	}
}

func TestTwoMappersAtOnce(t *testing.T) {
	var wg sync.WaitGroup
	outs := make([]string, 4)
	for i := range outs {
		wg.Go(func() { outs[i], _ = Build(context.Background(), ".", Options{MaxTokens: 500}) })
	}
	wg.Wait()
	for _, o := range outs {
		if o == "" || o != outs[0] {
			t.Fatal("maps built at the same time differ")
		}
	}
}

func TestMentionsWantsTheWholeFileName(t *testing.T) {
	for text, want := range map[string]bool{"fix store.go": true, "in a/store.go:12": true, "mystore.go": false, "store.gob": false, "mystore.go and store.go": true} {
		if mentions(text, "store.go") != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}
