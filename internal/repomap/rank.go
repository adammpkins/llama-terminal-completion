package repomap

import (
	"math"
	"sort"
	"strings"
	"unicode"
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
func rankFiles(files []*fileInfo, focus string) []scoredDef {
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

	// One edge per (referrer, definer) pair per name.
	var edges []edge
	names := make([]string, 0, len(defFiles))
	for name := range defFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		defs := defFiles[name]
		denom := float64(len(defs))
		for u, f := range files {
			c := f.refs[name]
			if c == 0 {
				continue
			}
			w := math.Sqrt(float64(c)) / denom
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
			score := ranks[i] * (1 + float64(cross))
			if wholeWord(focus, d.name) {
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
func pageRank(n int, adj [][]adjEdge, files []*fileInfo, focus string) []float64 {
	p := make([]float64, n)
	sum := 0.0
	for i, f := range files {
		w := 1.0
		if focusMatch(f, focus) {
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

// focusMatch reports whether a file matches the Focus: the Focus contains
// its relative path, its base name as a whole word, or the name of
// something it defines as a whole word.
func focusMatch(f *fileInfo, focus string) bool {
	if focus == "" {
		return false
	}
	if strings.Contains(focus, f.rel) {
		return true
	}
	base := f.rel
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if wholeWord(focus, base) {
		return true
	}
	for _, d := range f.defs {
		if wholeWord(focus, d.name) {
			return true
		}
	}
	return false
}

// isWordChar reports whether c is part of an identifier word.
func isWordChar(c rune) bool {
	return c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

// runesEqual reports whether two rune slices hold the same runes.
func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// wholeWord reports whether word occurs in haystack bounded by non-word
// characters on both sides.
func wholeWord(haystack, word string) bool {
	if word == "" {
		return false
	}
	h := []rune(haystack)
	w := []rune(word)
	for i := 0; i+len(w) <= len(h); {
		idx := -1
		for j := i; j+len(w) <= len(h); j++ {
			if runesEqual(h[j:j+len(w)], w) {
				idx = j
				break
			}
		}
		if idx < 0 {
			return false
		}
		before := idx == 0 || !isWordChar(h[idx-1])
		after := idx+len(w) == len(h) || !isWordChar(h[idx+len(w)])
		if before && after {
			return true
		}
		i = idx + 1
	}
	return false
}
