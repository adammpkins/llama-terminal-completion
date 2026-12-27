// Package repomap builds a ranked, token-budgeted map of a codebase: it
// extracts definitions and references with tree-sitter, ranks files by how
// much the rest of the code uses them, and prints the best symbols within
// a token budget.
package repomap

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// maxFileBytes skips files larger than 512 KiB.
const maxFileBytes = 512 * 1024

// maxSourceFiles caps the number of source files one build walks.
const maxSourceFiles = 5000

// errFileCap stops the walk once maxSourceFiles is reached; Build swallows it.
var errFileCap = errors.New("source file cap reached")

// skipDirs are folders never descended into.
var skipDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
	"venv":         true,
	"third_party":  true,
}

// Options configures a Build.
type Options struct {
	// MaxTokens bounds the rendered map; tokens are bytes/4. Zero or
	// negative renders nothing.
	MaxTokens int
	// Focus is free text describing the user's task; matching files and
	// names rank higher.
	Focus string
	// Skip leaves a path out of the map when it returns true. It receives
	// slash-separated paths relative to the root, folders with a trailing
	// "/".
	Skip func(rel string) bool
}

// fileDef is one definition found in a file.
type fileDef struct {
	name  string
	row   int
	start int
	text  string
}

// fileInfo is one walked file with its extracted symbols.
type fileInfo struct {
	rel  string
	defs []fileDef
	refs map[string]int
}

// fileCache is the per-file parse result, keyed by size and modification
// time so unchanged files are not re-parsed.
type fileCache struct {
	size  int64
	modNS int64
	defs  []fileDef
	refs  map[string]int
}

// Mapper builds maps of one repository root and caches parsed files
// between builds. Its methods are safe for concurrent use.
type Mapper struct {
	root   string
	mu     sync.Mutex
	cache  map[string]*fileCache
	parsed int
}

// NewMapper returns a Mapper for the repository at root.
func NewMapper(root string) *Mapper {
	return &Mapper{root: root, cache: map[string]*fileCache{}}
}

// Parsed reports how many files have been parsed across all builds on this
// Mapper.
func (m *Mapper) Parsed() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.parsed
}

// Build walks the repository, ranks its symbols, and renders the map.
func (m *Mapper) Build(ctx context.Context, o Options) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	files, err := m.walk(ctx, o)
	if err != nil {
		return "", err
	}
	return render(rankFiles(files, o.Focus), o.MaxTokens), nil
}

// Build maps the repository at root with no caching between calls.
func Build(ctx context.Context, root string, o Options) (string, error) {
	return NewMapper(root).Build(ctx, o)
}

// walk collects the current state of every source file under the root.
func (m *Mapper) walk(ctx context.Context, o Options) ([]*fileInfo, error) {
	seen := map[string]bool{}
	var files []*fileInfo
	var stale []parseJob
	err := filepath.WalkDir(m.root, func(path string, d fs.DirEntry, werr error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if werr != nil { // unreadable entry: leave it out
			return nil
		}
		rel, rerr := filepath.Rel(m.root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." { // the root itself is not up for skipping
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || skipDirs[name] {
				return filepath.SkipDir
			}
			if o.Skip != nil && o.Skip(rel+"/") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 { // never follow symlinks
			return nil
		}
		li, ok := langIndex[strings.ToLower(filepath.Ext(d.Name()))]
		if !ok {
			return nil
		}
		if o.Skip != nil && o.Skip(rel) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if info.Size() > maxFileBytes {
			return nil
		}
		f := &fileInfo{rel: rel}
		fc, cached := m.cache[rel]
		if cached && fc.size == info.Size() && fc.modNS == info.ModTime().UnixNano() {
			f.defs, f.refs = fc.defs, fc.refs
		} else {
			stale = append(stale, parseJob{file: f, path: path, lang: li, size: info.Size(), modNS: info.ModTime().UnixNano()})
		}
		seen[rel] = true
		files = append(files, f)
		if len(files) >= maxSourceFiles {
			return errFileCap
		}
		return nil
	})
	if errors.Is(err, errFileCap) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if err := m.parse(ctx, stale); err != nil {
		return nil, err
	}
	for rel := range m.cache {
		if !seen[rel] { // forget deleted files
			delete(m.cache, rel)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, nil
}

// parseJob is one file that is new or has changed since the last build.
type parseJob struct {
	file  *fileInfo
	path  string
	lang  int
	size  int64
	modNS int64
}

// maxWorkers bounds the files parsed at once; more gains little and costs
// memory.
const maxWorkers = 8

// parse fills in the symbols of the given files, several at a time, and
// remembers them. Each worker writes only to its own jobs.
func (m *Mapper) parse(ctx context.Context, jobs []parseJob) error {
	next := make(chan parseJob)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), maxWorkers, len(jobs)) {
		wg.Go(func() {
			for j := range next {
				// An unreadable file simply has no symbols.
				if src, err := os.ReadFile(j.path); err == nil {
					j.file.defs, j.file.refs = tagFile(j.lang, src)
				}
			}
		})
	}
	sent := 0
	for sent < len(jobs) && ctx.Err() == nil {
		next <- jobs[sent]
		sent++
	}
	close(next)
	wg.Wait()
	// What was parsed before a timeout is kept, so the next build gets further.
	for _, j := range jobs[:sent] {
		m.cache[j.file.rel] = &fileCache{size: j.size, modNS: j.modNS, defs: j.file.defs, refs: j.file.refs}
	}
	m.parsed += sent
	return ctx.Err()
}

// scoredDef pairs a definition with its final score.
type scoredDef struct {
	file  string
	def   fileDef
	score float64
}

// outFile is one file section of the rendered map.
type outFile struct {
	rel  string
	best float64
	defs []fileDef
}

// render picks definitions in score order until the token budget is spent
// and groups them by file, files ordered by their best chosen definition.
func render(scored []scoredDef, maxTokens int) string {
	if maxTokens <= 0 || len(scored) == 0 {
		return ""
	}
	budget := maxTokens * 4
	chosen := map[string]*outFile{}
	used := 0
	misses := 0
	for _, sd := range scored {
		cost := len(sd.def.text) + 1
		of, ok := chosen[sd.file]
		if !ok {
			cost += len(sd.file) + 2 // heading "path:\n"
		}
		if used+cost > budget {
			misses++
			if misses >= 50 {
				break
			}
			continue
		}
		misses = 0
		used += cost
		if !ok {
			of = &outFile{rel: sd.file}
			chosen[sd.file] = of
		}
		if sd.score > of.best {
			of.best = sd.score
		}
		of.defs = append(of.defs, sd.def)
	}
	if len(chosen) == 0 {
		return ""
	}
	rels := make([]string, 0, len(chosen))
	for rel := range chosen {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	out := make([]*outFile, 0, len(chosen))
	for _, rel := range rels {
		of := chosen[rel]
		sort.Slice(of.defs, func(i, j int) bool {
			if of.defs[i].row != of.defs[j].row {
				return of.defs[i].row < of.defs[j].row
			}
			return of.defs[i].start < of.defs[j].start
		})
		out = append(out, of)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].best != out[j].best {
			return out[i].best > out[j].best
		}
		return out[i].rel < out[j].rel
	})
	var b strings.Builder
	for _, of := range out {
		b.WriteString(of.rel)
		b.WriteString(":\n")
		for _, d := range of.defs {
			b.WriteString(d.text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
