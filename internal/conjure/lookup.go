package conjure

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// Typo returns the known name that name most likely meant, or "" if there is
// no plausible one. A match is exactly one edit; a swap beats any other
// edit, then the first match in known wins.
func Typo(name string, known []string) string {
	if len(name) < 2 {
		return ""
	}
	for _, k := range known {
		if k == name {
			return "" // it is the program, not a typo
		}
	}
	for _, k := range known {
		if swapped(name, k) {
			return k
		}
	}
	for _, k := range known {
		if edited(name, k) {
			return k
		}
	}
	return ""
}

// swapped reports whether a and b differ by one swap of two neighbours.
func swapped(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 2 || len(ra) != len(rb) {
		return false
	}
	first, second := -1, -1
	for i := range ra {
		if ra[i] != rb[i] {
			if first < 0 {
				first = i
			} else if second < 0 {
				second = i
			} else {
				return false
			}
		}
	}
	return second == first+1 && ra[first] == rb[second] && ra[second] == rb[first]
}

// edited reports whether name and k differ by one missing, extra or replaced
// character, subject to the stricter rules for short names.
func edited(name, k string) bool {
	if len(name) <= 3 {
		return extraRepeat(name, k)
	}
	if len(k) < 3 {
		return false
	}
	switch {
	case len(name) == len(k)+1:
		return dropOne(name, k)
	case len(k) == len(name)+1:
		return dropOne(k, name)
	case len(name) == len(k) && len(k) >= 5:
		return oneReplaced(name, k)
	}
	return false
}

// extraRepeat reports whether name is k plus one character that repeats its
// neighbour, as "goo" is "go".
func extraRepeat(name, k string) bool {
	n := []rune(name)
	if len(n) != len(k)+1 {
		return false
	}
	for i := range n {
		rest := make([]rune, 0, len(n)-1)
		rest = append(rest, n[:i]...)
		rest = append(rest, n[i+1:]...)
		if string(rest) != k {
			continue
		}
		return (i > 0 && n[i] == n[i-1]) || (i+1 < len(n) && n[i] == n[i+1])
	}
	return false
}

// dropOne reports whether dropping a single character from long gives short.
func dropOne(long, short string) bool {
	l, s := []rune(long), []rune(short)
	if len(l) != len(s)+1 {
		return false
	}
	i := 0
	for i < len(s) && l[i] == s[i] {
		i++
	}
	return slices.Equal(l[i+1:], s[i:])
}

// oneReplaced reports whether a and b differ in exactly one position, by keys
// that are next to each other. Other words that differ by one letter are words
// of their own, such as "shout" and "shopt".
func oneReplaced(a, b string) bool {
	diff := 0
	for i := range len(a) {
		if a[i] != b[i] {
			if diff++; diff > 1 || !neighbours(a[i], b[i]) {
				return false
			}
		}
	}
	return diff == 1
}

func neighbours(a, b byte) bool {
	rows := []string{"1234567890", "qwertyuiop", "asdfghjkl", "zxcvbnm"}
	for r, row := range rows {
		x := strings.IndexByte(row, a)
		if x < 0 {
			continue
		}
		for q := max(r-1, 0); q <= min(r+1, len(rows)-1); q++ {
			// A row sits half a key to the right of the one above it.
			if y := strings.IndexByte(rows[q], b); y >= 0 && y-x >= min(r-q, 0)-b2i(r == q) && y-x <= max(r-q, 0)+b2i(r == q) {
				return true
			}
		}
	}
	return false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Programs lists the programs on the user's PATH.
func Programs() []string {
	pathext := ""
	if runtime.GOOS == "windows" {
		pathext = os.Getenv("PATHEXT")
		if pathext == "" {
			pathext = ".COM;.EXE;.BAT;.CMD"
		}
	}
	return programsIn(os.Getenv("PATH"), pathext)
}

// programsIn lists the program names in the folders of path, sorted without
// duplicates. With pathext set, only files with one of those extensions
// count, returned lower case without the extension; otherwise executable
// files count as they are.
func programsIn(path, pathext string) []string {
	seen := map[string]bool{}
	var names []string
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // unreadable folder: skip it
		}
		for _, e := range entries {
			name := programName(e, pathext)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// programName returns the program name an entry stands for, or "" if the
// entry is not a program under the given pathext rule.
func programName(e os.DirEntry, pathext string) string {
	info, err := e.Info()
	if err != nil || e.IsDir() {
		return ""
	}
	if pathext == "" {
		if info.Mode()&0o111 == 0 {
			return ""
		}
		return e.Name()
	}
	ext := filepath.Ext(e.Name())
	for _, want := range strings.Split(pathext, ";") {
		if strings.EqualFold(ext, want) {
			return strings.ToLower(strings.TrimSuffix(e.Name(), ext))
		}
	}
	return ""
}

// Package describes a package that provides a command.
type Package struct {
	Name      string
	Publisher string
	About     string
	Install   string
	// Guess is set when only the name of the package matches: it may not have
	// a command of this name.
	Guess bool
}

// Finder looks up packages through the manager programs on the system.
// Exec returns standard output, and also returns it together with an error
// when the program ends with a non-zero exit code. Both fields are always
// set by the caller.
type Finder struct {
	Look func(program string) bool
	Exec func(ctx context.Context, name string, args ...string) (string, error)
}

// managers in the order to try them.
var managers = []string{"winget", "brew", "apt-cache"}

// Package finds the package whose command is name, or nil, nil when no
// manager knows it.
func (f Finder) Package(ctx context.Context, name string) (*Package, error) {
	if err := ValidName(name); err != nil {
		return nil, err // a bad name must never reach a program
	}
	for _, m := range managers {
		if !f.Look(m) {
			continue
		}
		switch m {
		case "winget":
			return f.winget(ctx, name)
		case "brew":
			return f.brew(ctx, name)
		default:
			return f.apt(ctx, name)
		}
	}
	return nil, nil
}

var wingetID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

func (f Finder) winget(ctx context.Context, name string) (*Package, error) {
	out, err := f.Exec(ctx, "winget", "search", "--command", name, "--exact", "--source", "winget", "--disable-interactivity")
	ls := lines(out)
	dash := dashLine(ls)
	if dash < 1 || dash+1 >= len(ls) {
		if err != nil && strings.TrimSpace(out) == "" {
			return nil, fmt.Errorf("winget search for %s: %w", name, err)
		}
		return nil, nil // winget exits non-zero when it finds nothing
	}
	id := column(ls[dash+1], ls[dash-1], 1)
	if !wingetID.MatchString(id) {
		return nil, fmt.Errorf("winget reported unusable ID %q", id)
	}
	pkg := &Package{Name: column(ls[dash+1], ls[dash-1], 0), Install: "winget install --id " + id + " --exact"}
	show, err := f.Exec(ctx, "winget", "show", "--id", id, "--exact", "--source", "winget", "--disable-interactivity")
	pub := publisher(show)
	if err != nil || pub == "" {
		pub = strings.SplitN(id, ".", 2)[0]
	}
	pkg.Publisher = pub
	return pkg, nil
}

// dashLine returns the index of the first line made only of three or more
// dashes, or -1.
func dashLine(ls []string) int {
	for i, l := range ls {
		if len(l) >= 3 && strings.Trim(l, "-") == "" {
			return i
		}
	}
	return -1
}

// column cuts row at the column starts taken from the header: columns start
// at the first character and at each non-space character that follows a
// space. Positions are runes; the value is trimmed.
func column(row, header string, col int) string {
	h := []rune(header)
	starts := []int{0}
	for i := 1; i < len(h); i++ {
		if h[i-1] == ' ' && h[i] != ' ' {
			starts = append(starts, i)
		}
	}
	if col >= len(starts) {
		return ""
	}
	r := []rune(row)
	lo := starts[col]
	if lo > len(r) {
		return ""
	}
	hi := len(r)
	if col+1 < len(starts) && starts[col+1] < hi {
		hi = starts[col+1]
	}
	return strings.TrimSpace(string(r[lo:hi]))
}

// publisher picks the text after "Publisher:" at the start of a line.
func publisher(out string) string {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "Publisher:") {
			return strings.TrimSpace(strings.TrimPrefix(l, "Publisher:"))
		}
	}
	return ""
}

// brewNamed looks for a formula or cask of this name or alias.
func (f Finder) brewNamed(ctx context.Context, name string) (*Package, error) {
	out, err := f.Exec(ctx, "brew", "info", "--json=v2", name)
	if err != nil {
		return nil, nil // brew exits non-zero when it finds nothing
	}
	var data struct {
		Formulae []struct {
			Name string `json:"name"`
			Desc string `json:"desc"`
			Tap  string `json:"tap"`
		} `json:"formulae"`
		Casks []struct {
			Token string `json:"token"`
			Desc  string `json:"desc"`
			Tap   string `json:"tap"`
		} `json:"casks"`
	}
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		return nil, fmt.Errorf("brew info for %s: %w", name, err)
	}
	if len(data.Formulae) > 0 {
		x := data.Formulae[0]
		return &Package{Name: x.Name, Publisher: x.Tap, About: x.Desc, Install: "brew install " + name, Guess: true}, nil
	}
	if len(data.Casks) > 0 {
		x := data.Casks[0]
		return &Package{Name: x.Token, Publisher: x.Tap, About: x.Desc, Install: "brew install " + name, Guess: true}, nil
	}
	return nil, nil
}

func (f Finder) aptCache(ctx context.Context, name string) (*Package, error) {
	out, err := f.Exec(ctx, "apt-cache", "show", name)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var publisher, about string
	for _, l := range lines(out) {
		if l == "" {
			break // only the first block
		}
		switch {
		case strings.HasPrefix(l, "Maintainer:"):
			v := strings.TrimPrefix(l, "Maintainer:")
			if i := strings.Index(v, " <"); i >= 0 {
				v = v[:i]
			}
			publisher = strings.TrimSpace(v)
		case strings.HasPrefix(l, "Description-en:"):
			about = strings.TrimSpace(strings.TrimPrefix(l, "Description-en:"))
		case strings.HasPrefix(l, "Description:"):
			if about == "" {
				about = strings.TrimSpace(strings.TrimPrefix(l, "Description:"))
			}
		}
	}
	return &Package{Name: name, Publisher: publisher, About: about, Install: "sudo apt install " + name, Guess: true}, nil
}

// lines splits output on line ends. A program that draws its progress writes
// over a line after a carriage return: only the last text counts.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, "\r")
		out = append(out, l[strings.LastIndex(l, "\r")+1:])
	}
	return out
}
