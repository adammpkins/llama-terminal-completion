package offline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func quiet(string, int64) {}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// blob stores text as Ollama does and returns its digest.
func blob(t *testing.T, models, text string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(text))
	h := hex.EncodeToString(sum[:])
	write(t, filepath.Join(models, "blobs", "sha256-"+h), text)
	return "sha256:" + h
}

func image(t *testing.T, models string) string {
	return fmt.Sprintf(`{"config":{"digest":"%s"},"layers":[{"mediaType":"model","digest":"%s"}]}`, blob(t, models, "CONFIG"), blob(t, models, "WEIGHTS"))
}

const missing = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPackThereAndBack(t *testing.T) {
	for _, c := range []struct {
		name, model, at string
		list            bool
	}{
		{"old layout", "tiny:1b", "manifests/registry.ollama.ai/library/tiny/1b", false},
		{"new layout", "tiny", "manifests-v2/ollama.com/library/tiny/latest", false},
		{"variants", "me/tiny", "manifests-v2/ollama.com/me/tiny/latest", true},
		{"another host", "hf.co/me/Tiny-GGUF:Q4_K_M", "manifests/hf.co/me/Tiny-GGUF/Q4_K_M", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			from := t.TempDir()
			m := image(t, from)
			if c.list {
				m = fmt.Sprintf(`{"manifests":[{"mediaType":"x.manifest.v2+json","digest":"%s"},{"mediaType":"x.manifest.v2+json","digest":"%s"}]}`, blob(t, from, m), missing)
			}
			write(t, filepath.Join(from, c.at), m)
			want := tree(t, from)
			blob(t, from, "ANOTHER MODEL")
			program := filepath.Join(t.TempDir(), "lt")
			write(t, program, "PROGRAM")

			pack := filepath.Join(t.TempDir(), "pack")
			if err := Make(t.Context(), pack, from, Info{Model: c.model, Version: "1"}, []string{program}, quiet); err != nil {
				t.Fatal(err)
			}
			if got := tree(t, pack); got["lt"] != "PROGRAM" || !strings.Contains(got["README.txt"], c.model) {
				t.Errorf("pack = %v", got)
			}
			if info, err := Read(pack); err != nil || info.Model != c.model {
				t.Errorf("Read = %+v, %v", info, err)
			}
			to := t.TempDir()
			for range 2 { // the second time everything is there already
				if err := Install(t.Context(), pack, to, quiet); err != nil {
					t.Fatal(err)
				}
				if got := tree(t, to); !reflect.DeepEqual(got, want) {
					t.Errorf("installed %v\nwant %v", got, want)
				}
			}
		})
	}
}

func TestMakeRefuses(t *testing.T) {
	models := t.TempDir()
	write(t, filepath.Join(models, "manifests/registry.ollama.ai/library/half/latest"), `{"layers":[{"digest":"`+missing+`"}]}`)
	write(t, filepath.Join(models, "manifests/registry.ollama.ai/library/evil/latest"), `{"layers":[{"digest":"sha256:../../secret"}]}`)
	bad := strings.Repeat("a", 64)
	write(t, filepath.Join(models, "blobs", "sha256-"+bad), "something else")
	write(t, filepath.Join(models, "manifests/registry.ollama.ai/library/damaged/latest"), `{"layers":[{"digest":"sha256:`+bad+`"}]}`)
	for model, want := range map[string]string{
		"none": "ollama pull none", "half": "incomplete", "evil": "invalid digest", "damaged": "damaged",
		"../x": "invalid model name", "a/b/c/d": "invalid model name", "": "invalid model name",
	} {
		dir := filepath.Join(t.TempDir(), "p")
		if err := Make(t.Context(), dir, models, Info{Model: model}, nil, quiet); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", model, err)
		}
		if _, err := os.Stat(filepath.Join(dir, sumsFile)); err == nil {
			t.Errorf("%q: a failed pack has a %s", model, sumsFile)
		}
	}

	write(t, filepath.Join(models, "manifests/registry.ollama.ai/library/good/latest"), image(t, models))
	full := t.TempDir()
	write(t, filepath.Join(full, "mine"), "x")
	if err := Make(t.Context(), full, models, Info{Model: "good"}, nil, quiet); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("a full folder: %v", err)
	}
	a, b := filepath.Join(t.TempDir(), "lt"), filepath.Join(t.TempDir(), "LT")
	write(t, a, "1")
	write(t, b, "2")
	if err := Make(t.Context(), filepath.Join(t.TempDir(), "p"), models, Info{Model: "good"}, []string{a, b}, quiet); err == nil {
		t.Error("two programs with one name")
	}
}

func TestInstallRefusesAChangedPack(t *testing.T) {
	models := t.TempDir()
	write(t, filepath.Join(models, "manifests/registry.ollama.ai/library/good/latest"), image(t, models))
	hash := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	for name, change := range map[string]func(pack, sums string){
		"damaged weights": func(pack, _ string) {
			write(t, filepath.Join(pack, "models/blobs/sha256-"+hash("WEIGHTS")), "WEIGHTZ")
		},
		"a missing file": func(pack, _ string) {
			_ = os.Remove(filepath.Join(pack, "models/blobs/sha256-"+hash("CONFIG")))
		},
		"no checksums": func(pack, _ string) { _ = os.Remove(filepath.Join(pack, sumsFile)) },
		"no model":     func(pack, _ string) { write(t, filepath.Join(pack, sumsFile), "") },
		"a path out of the pack": func(pack, sums string) {
			write(t, filepath.Join(pack, "..", "evil"), "E")
			write(t, filepath.Join(pack, sumsFile), sums+hash("E")+"  ../evil\n")
		},
		"a file that is no model": func(pack, sums string) {
			write(t, filepath.Join(pack, "models/evil"), "E")
			write(t, filepath.Join(pack, sumsFile), sums+hash("E")+"  models/evil\n")
		},
		"a blob with another name": func(pack, sums string) {
			write(t, filepath.Join(pack, "models/blobs/sha256-"+hash("x")), "E")
			write(t, filepath.Join(pack, sumsFile), sums+hash("E")+"  models/blobs/sha256-"+hash("x")+"\n")
		},
	} {
		pack, to := filepath.Join(t.TempDir(), "pack"), t.TempDir()
		if err := Make(t.Context(), pack, models, Info{Model: "good"}, nil, quiet); err != nil {
			t.Fatal(err)
		}
		sums, err := os.ReadFile(filepath.Join(pack, sumsFile))
		if err != nil {
			t.Fatal(err)
		}
		change(pack, string(sums))
		if err := Install(t.Context(), pack, to, quiet); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got := tree(t, to); len(got) != 0 {
			t.Errorf("%s: wrote %v", name, got)
		}
	}
}

func TestCopyFileKeepsTheOldFileWhenTheSumIsWrong(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "out", "to")
	write(t, from, "changed")
	write(t, to, "good")
	if _, err := copyFile(context.Background(), from, to, 0o644, "0000"); err == nil {
		t.Error("no error")
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "good" {
		t.Errorf("file = %q, %v", data, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(to)); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}
