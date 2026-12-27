package repomap

import (
	"math"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// prDamping is the PageRank damping factor.
const prDamping = 0.85

// prMaxIters bounds the PageRank iterations.
const prMaxIters = 50

// prEpsilon stops the iteration when the L1 delta drops below it.
const prEpsilon = 1e-6

// minNameLen ignores identifiers shorter than this in the reference graph.
const minNameLen = 3

// focusBoost multiplies the personalization of Focus-matched files.
const focusBoost = 100

// focusScoreBoost multiplies the score of a definition whose name the
// Focus mentions as a whole word.
const focusScoreBoost = 50

// maxDefiners is how many files may define a name before it stops linking
// files together.
const maxDefiners = 50

// testScale lowers definitions in tests: they use the code, and a map is
// about the code. A task that names one still brings it up.
const testScale = 0.02

// isTestFile recognizes the usual test file names and folders.
func isTestFile(rel string) bool {
	base := path.Base(rel)
	stem := strings.TrimSuffix(base, path.Ext(base))
	if strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") ||
		strings.HasSuffix(stem, "_spec") || strings.HasPrefix(stem, "test_") || (strings.HasSuffix(stem, "Test") && stem != "Test") {
		return true
	}
	for _, dir := range strings.Split(path.Dir(rel), "/") {
		if dir == "test" || dir == "tests" || dir == "__tests__" || dir == "spec" {
			return true
		}
	}
	return false
}

// edge is one weighted reference edge between files.
type edge struct {
	from int
	to   int
	w    float64
}

// adjEdge is one entry of a source file's sorted adjacency list.
type adjEdge struct {
	to int
	w  float64
}

// rankFiles scores every definition: its file's personalized PageRank,
// scaled by how much other files reference that exact name, boosted when
// the Focus names it. Results are sorted by score, then path, line, byte.
func rankFiles(files []*fileInfo, task string) []scoredDef {
	focus := newFocus(task)
	n := len(files)
	if n == 0 {
		return nil
	}

	// defFiles[name] lists the files defining it; files arrive sorted by
	// rel path, so the lists stay sorted too.
	defFiles := map[string][]int{}
	for i, f := range files {
		for _, d := range f.defs {
			if len(d.name) < minNameLen {
				continue
			}
			defFiles[d.name] = append(defFiles[d.name], i)
		}
	}

	// refFiles[name] lists the files that use a name defined somewhere.
	refFiles := map[string][]int{}
	for i, f := range files {
		for name := range f.refs {
			if defFiles[name] != nil {
				refFiles[name] = append(refFiles[name], i)
			}
		}
	}

	// One edge per (referrer, definer) pair per name.
	var edges []edge
	names := make([]string, 0, len(defFiles))
	for name := range defFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		defs := defFiles[name]
		if len(defs) > maxDefiners { // says nothing about which file is meant
			continue
		}
		denom := float64(len(defs))
		for _, u := range refFiles[name] {
			w := math.Sqrt(float64(files[u].refs[name])) / denom
			for _, v := range defs {
				edges = append(edges, edge{from: u, to: v, w: w})
			}
		}
	}

	// Merge duplicate (from, to) pairs: sort by (from, to), then sum the
	// weights in that fixed order.
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].from != edges[j].from {
			return edges[i].from < edges[j].from
		}
		return edges[i].to < edges[j].to
	})
	adj := make([][]adjEdge, n)
	for i := 0; i < len(edges); {
		j := i
		for j < len(edges) && edges[j].from == edges[i].from && edges[j].to == edges[i].to {
			j++
		}
		var w float64
		for k := i; k < j; k++ {
			w += edges[k].w
		}
		adj[edges[i].from] = append(adj[edges[i].from], adjEdge{to: edges[i].to, w: w})
		i = j
	}

	ranks := pageRank(n, adj, files, focus)

	// Total references per name, to derive cross-file counts cheaply.
	total := map[string]int{}
	for _, f := range files {
		for name, c := range f.refs {
			total[name] += c
		}
	}

	scored := make([]scoredDef, 0)
	for i, f := range files {
		for _, d := range f.defs {
			cross := total[d.name] - f.refs[d.name]
			// A name many files define (String, Close) shares its uses among
			// them, or such names would fill the map.
			score := ranks[i] * (1 + float64(cross)/float64(max(len(defFiles[d.name]), 1)))
			if isTestFile(f.rel) {
				score *= testScale
			}
			if focus.names(d.name) {
				score *= focusScoreBoost
			}
			scored = append(scored, scoredDef{file: f.rel, def: d, score: score})
		}
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].file != scored[j].file {
			return scored[i].file < scored[j].file
		}
		if scored[i].def.row != scored[j].def.row {
			return scored[i].def.row < scored[j].def.row
		}
		return scored[i].def.start < scored[j].def.start
	})
	return scored
}

// pageRank runs personalized PageRank over the file graph. Every file has
// base personalization 1; Focus-matched files get focusBoost times that.
// Dangling mass is redistributed proportionally to personalization.
func pageRank(n int, adj [][]adjEdge, files []*fileInfo, focus focusText) []float64 {
	p := make([]float64, n)
	sum := 0.0
	for i, f := range files {
		w := 1.0
		if focus.matches(f) {
			w = focusBoost
		}
		p[i] = w
		sum += w
	}
	for i := range p {
		p[i] /= sum
	}

	outW := make([]float64, n)
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			outW[u] += e.w
		}
	}

	r := make([]float64, n)
	copy(r, p)
	for iter := 0; iter < prMaxIters; iter++ {
		nr := make([]float64, n)
		var dangling float64
		for u := 0; u < n; u++ {
			if outW[u] == 0 {
				dangling += r[u]
			}
		}
		for u := 0; u < n; u++ {
			if outW[u] == 0 {
				continue
			}
			share := r[u] / outW[u]
			for _, e := range adj[u] {
				nr[e.to] += share * e.w
			}
		}
		delta := 0.0
		for v := 0; v < n; v++ {
			nr[v] = (1-prDamping)*p[v] + prDamping*(nr[v]+dangling*p[v])
			delta += math.Abs(nr[v] - r[v])
			r[v] = nr[v]
		}
		if delta < prEpsilon {
			break
		}
	}
	return r
}

// focusText is the user's task, split into words once: it may hold whole
// pasted files, and it is compared with every definition.
type focusText struct {
	text  string
	words map[string]bool
}

func newFocus(text string) focusText {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !isWordChar(r) }) {
		words[w] = true
	}
	return focusText{text: text, words: words}
}

// names reports whether the task mentions name as a whole word.
func (f focusText) names(name string) bool { return f.words[name] }

// matches reports whether the task mentions the file's name (or its path,
// which ends in it) or something it defines.
func (f focusText) matches(file *fileInfo) bool {
	if f.text == "" {
		return false
	}
	if mentions(f.text, path.Base(file.rel)) {
		return true
	}
	for _, d := range file.defs {
		if f.names(d.name) {
			return true
		}
	}
	return false
}

// isWordChar reports whether r is part of an identifier.
func isWordChar(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// mentions reports whether text holds the file name base, not merely as the
// end or the start of a longer name.
func mentions(text, base string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], base)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(base)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !isWordChar(before) && !isWordChar(after) {
			return true
		}
		from = end
	}
}
