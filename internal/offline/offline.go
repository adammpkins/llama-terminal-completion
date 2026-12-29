// Package offline carries a model from one Ollama to another without a
// network. A pack is a plain folder: programs, the model in the layout Ollama
// keeps it in, and a SHA256SUMS that "sha256sum -c" can check too.
package offline

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	sumsFile   = "SHA256SUMS"
	infoFile   = "pack.json"
	readmeFile = "README.txt"
	modelsDir  = "models"
	manifestMB = 4 << 20 // no manifest is anywhere near as large
)

// Info says what is in a pack.
type Info struct {
	Model   string `json:"model"`
	Version string `json:"version"` // of the lt that made it
}

// layouts are the folders a manifest may be in: the older Ollama's and the
// one that came with 0.40. A model can be in both.
var layouts = []struct{ dir, host string }{
	{"manifests", "registry.ollama.ai"},
	{"manifests-v2", "ollama.com"},
}

var (
	namePart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	digest   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	blobPath = regexp.MustCompile(`^models/blobs/sha256-([0-9a-f]{64})$`)
	manifest = regexp.MustCompile(`^models/manifests(-v2)?(/[A-Za-z0-9_][A-Za-z0-9._-]*){4}$`)
)

// ModelsDir is where Ollama keeps its models for this user.
func ModelsDir() (string, error) {
	if dir := os.Getenv("OLLAMA_MODELS"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ollama", "models"), nil
}

// manifestPaths returns the slash paths, below the models folder, where the
// manifest of a model may be.
func manifestPaths(model string) ([]string, error) {
	name, tag := model, "latest"
	if i := strings.LastIndexByte(model, ':'); i > strings.LastIndexByte(model, '/') {
		name, tag = model[:i], model[i+1:]
	}
	parts := append(strings.Split(name, "/"), tag)
	for _, p := range parts {
		if !namePart.MatchString(p) {
			return nil, fmt.Errorf("invalid model name %q", model)
		}
	}
	if len(parts) == 2 {
		parts = append([]string{"library"}, parts...)
	}
	var out []string
	for _, l := range layouts {
		switch len(parts) {
		case 3:
			out = append(out, path.Join(append([]string{l.dir, l.host}, parts...)...))
		case 4:
			out = append(out, path.Join(append([]string{l.dir}, parts...)...))
		default:
			return nil, fmt.Errorf("invalid model name %q", model)
		}
	}
	return out, nil
}

type ref struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
}

// modelFiles returns the slash paths, below the models folder, of all files a
// model consists of.
func modelFiles(models, model string) ([]string, error) {
	candidates, err := manifestPaths(model)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for _, m := range candidates {
		if _, err := os.Stat(filepath.Join(models, filepath.FromSlash(m))); err == nil {
			files[m] = true
			if err := addRefs(models, m, files); err != nil {
				return nil, err
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("ollama has no model %q in %s; get it with: ollama pull %s", model, models, model)
	}
	out := make([]string, 0, len(files))
	for f := range files {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// addRefs adds the blobs the manifest at name refers to.
func addRefs(models, name string, files map[string]bool) error {
	data, err := readSmall(filepath.Join(models, filepath.FromSlash(name)), manifestMB)
	if err != nil {
		return err
	}
	var m struct {
		Config    ref   `json:"config"`
		Layers    []ref `json:"layers"`
		Manifests []ref `json:"manifests"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("manifest %s: %w", name, err)
	}
	refs := append([]ref{}, m.Layers...)
	if m.Config.Digest != "" {
		refs = append(refs, m.Config)
	}
	required := len(refs)
	if required+len(m.Manifests) == 0 {
		return fmt.Errorf("manifest %s names no files", name)
	}
	found := false
	for i, r := range append(refs, m.Manifests...) {
		if !digest.MatchString(r.Digest) {
			return fmt.Errorf("manifest %s: invalid digest %q", name, r.Digest)
		}
		blob := "blobs/" + strings.Replace(r.Digest, ":", "-", 1)
		if _, err := os.Stat(filepath.Join(models, filepath.FromSlash(blob))); err != nil {
			if i >= required && errors.Is(err, os.ErrNotExist) {
				continue // a variant for other hardware, which Ollama did not download
			}
			return fmt.Errorf("the model is incomplete: %w", err)
		}
		found = true
		if files[blob] {
			continue
		}
		files[blob] = true
		if strings.Contains(r.MediaType, "manifest") {
			if err := addRefs(models, blob, files); err != nil {
				return err
			}
		}
	}
	if !found {
		return fmt.Errorf("manifest %s: none of its variants is downloaded", name)
	}
	return nil
}

func readSmall(file string, limit int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s is too large", file)
	}
	return data, err
}

// Make fills dir, which must be empty or missing, with a model from the
// models folder and the given programs. progress hears every file.
func Make(ctx context.Context, dir, models string, info Info, programs []string, progress func(name string, size int64)) (err error) {
	files, err := modelFiles(models, info.Model)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	type item struct{ from, name string }
	var items []item
	seen := map[string]bool{strings.ToLower(sumsFile): true, infoFile: true, strings.ToLower(readmeFile): true, modelsDir: true}
	for _, p := range programs {
		base := filepath.Base(p)
		if key := strings.ToLower(base); seen[key] || strings.ContainsAny(base, "\n\r") {
			return fmt.Errorf("two files in the pack would be named %q", base)
		} else {
			seen[key] = true
		}
		items = append(items, item{p, base})
	}
	for _, f := range files {
		items = append(items, item{filepath.Join(models, filepath.FromSlash(f)), modelsDir + "/" + f})
	}
	var sums strings.Builder
	note := func(sum, name string) { _, _ = fmt.Fprintf(&sums, "%s  %s\n", sum, name) }

	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	for name, text := range map[string]string{infoFile: string(data) + "\n", readmeFile: readme(info)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	for _, name := range []string{readmeFile, infoFile} {
		sum, err := hashFile(ctx, filepath.Join(dir, name))
		if err != nil {
			return err
		}
		note(sum, name)
	}
	for _, it := range items {
		st, err := os.Stat(it.from)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file", it.from)
		}
		progress(it.name, st.Size())
		mode := os.FileMode(0o644)
		if !strings.HasPrefix(it.name, modelsDir+"/") {
			mode = 0o755
		}
		sum, err := copyFile(ctx, it.from, filepath.Join(dir, filepath.FromSlash(it.name)), mode, "")
		if err != nil {
			return err
		}
		if m := blobPath.FindStringSubmatch(it.name); m != nil && m[1] != sum {
			return fmt.Errorf("%s is damaged; get the model again with: ollama pull %s", it.from, info.Model)
		}
		note(sum, it.name)
	}
	// Last, so that a pack that was cut short does not pass for a whole one.
	return os.WriteFile(filepath.Join(dir, sumsFile), []byte(sums.String()), 0o644)
}

func readme(info Info) string {
	return strings.ReplaceAll(`LlamaTerm offline pack with the model `+info.Model+`

Nothing here needs a network.

1. If Ollama is not installed yet, install it. If its installer was added to
   this pack, it is in this folder.
2. Open a terminal in this folder and run:
     Windows:       .\lt.exe pack install
     macOS, Linux:  ./lt pack install
   It checks every file, copies the model to Ollama and writes the settings.
3. Copy lt to a folder on your PATH, then try it in a project:
     lt agent "what does this project do?"

SHA256SUMS lists all files. It shows damage in transit. It does not prove who
made this pack: compare the checksum of SHA256SUMS itself with the maker's.
`, "\n", "\r\n")
}

// Read returns what a pack says about itself.
func Read(dir string) (Info, error) {
	var info Info
	data, err := readSmall(filepath.Join(dir, infoFile), manifestMB)
	if errors.Is(err, os.ErrNotExist) {
		return info, fmt.Errorf("%s is not a pack: it has no %s", dir, infoFile)
	}
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return info, fmt.Errorf("%s: %w", infoFile, err)
	}
	if _, err := manifestPaths(info.Model); err != nil {
		return info, err
	}
	return info, nil
}

// Install checks the whole pack in dir and then copies its model into the
// models folder. It copies only what belongs to a model, and nothing at all
// from a pack with a wrong or missing file.
func Install(ctx context.Context, dir, models string, progress func(name string, size int64)) error {
	names, sums, err := readSums(filepath.Join(dir, sumsFile))
	if err != nil {
		return err
	}
	var blobs, manifests []string
	for _, name := range names {
		file := filepath.Join(dir, filepath.FromSlash(name))
		st, err := os.Lstat(file)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file", name)
		}
		progress("checking "+name, st.Size())
		sum, err := hashFile(ctx, file)
		if err != nil {
			return err
		}
		if sum != sums[name] {
			return fmt.Errorf("%s is damaged: its checksum is wrong", name)
		}
		switch m := blobPath.FindStringSubmatch(name); {
		case m != nil && m[1] != sum:
			return fmt.Errorf("%s is not what its name says", name)
		case m != nil:
			blobs = append(blobs, name)
		case manifest.MatchString(name):
			manifests = append(manifests, name)
		case strings.HasPrefix(name, modelsDir+"/"):
			return fmt.Errorf("%s does not belong to a model", name)
		}
	}
	if len(manifests) == 0 {
		return errors.New("the pack holds no model")
	}
	// Manifests last: Ollama shows a model as soon as its manifest is there.
	for _, name := range append(blobs, manifests...) {
		rel := strings.TrimPrefix(name, modelsDir+"/")
		to := filepath.Join(models, filepath.FromSlash(rel))
		if have, err := hashFile(ctx, to); err == nil && have == sums[name] {
			continue
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
		from := filepath.Join(dir, filepath.FromSlash(name))
		if st, err := os.Stat(from); err == nil {
			progress("copying "+name, st.Size())
		}
		if _, err := copyFile(ctx, from, to, 0o644, sums[name]); err != nil {
			return err
		}
	}
	return nil
}

// readSums reads a SHA256SUMS file. Names that point out of the pack are
// refused.
func readSums(file string) (names []string, sums map[string]string, err error) {
	data, err := readSmall(file, manifestMB)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("the pack has no %s: it is incomplete", sumsFile)
	}
	if err != nil {
		return nil, nil, err
	}
	sums = map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok || !digest.MatchString("sha256:"+sum) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, `\`) || sums[name] != "" {
			return nil, nil, fmt.Errorf("%s: invalid line %q", sumsFile, sc.Text())
		}
		names = append(names, name)
		sums[name] = sum
	}
	return names, sums, sc.Err()
}

func hashFile(ctx context.Context, file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return hashTo(ctx, io.Discard, f)
}

// copyFile copies to a temporary file that is renamed when it is complete,
// and returns the checksum of what it wrote.
func copyFile(ctx context.Context, from, to string, mode os.FileMode, want string) (sum string, err error) {
	in, err := os.Open(from)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(filepath.Dir(to), ".lt-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(out.Name())
		}
	}()
	sum, err = hashTo(ctx, out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if want != "" && sum != want {
		return "", fmt.Errorf("%s changed while it was copied", from)
	}
	if err := os.Chmod(out.Name(), mode); err != nil {
		return "", err
	}
	return sum, os.Rename(out.Name(), to)
}

func hashTo(ctx context.Context, w io.Writer, r io.Reader) (string, error) {
	h := sha256.New()
	_, err := io.CopyBuffer(io.MultiWriter(w, h), &ctxReader{ctx, r}, make([]byte, 1<<20))
	return hex.EncodeToString(h.Sum(nil)), err
}

// ctxReader stops a long copy when its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
