package tools

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// indentRule is how the indentation of the matched lines in the file relates
// to the one in the search text; exactly one kind must fit every non-blank
// line so the replacement can be re-indented the same way.
type indentRule struct {
	kind     int // 0 same, 1 fileExtra, 2 searchExtra, 3 tabsSpaces
	prefix   string
	fileTabs bool
	tabWidth int
}

func (r indentRule) convert(line string) (string, error) {
	if strings.TrimSpace(line) == "" {
		return line, nil
	}
	ind := indent(line)
	rest := line[len(ind):]
	switch r.kind {
	case 0:
		return line, nil
	case 1:
		return r.prefix + line, nil
	case 2:
		if !strings.HasPrefix(ind, r.prefix) {
			return "", fmt.Errorf("not found")
		}
		return ind[len(r.prefix):] + rest, nil
	default:
		if r.fileTabs {
			if !allSpaces(ind) || len(ind)%r.tabWidth != 0 {
				return "", fmt.Errorf("not found")
			}
			return strings.Repeat("\t", len(ind)/r.tabWidth) + rest, nil
		}
		if !allTabs(ind) {
			return "", fmt.Errorf("not found")
		}
		return strings.Repeat(" ", r.tabWidth*len(ind)) + rest, nil
	}
}

// deriveIndentRule tries each kind of rule and returns the first that fits
// every non-blank line pair; none fitting means no forgiveness.
func deriveIndentRule(pairs [][2]string) (indentRule, error) {
	for _, kind := range []int{0, 1, 2, 3} {
		if r, ok := fitRule(kind, pairs); ok {
			return r, nil
		}
	}
	return indentRule{}, fmt.Errorf("no rule")
}

func fitRule(kind int, pairs [][2]string) (indentRule, bool) {
	var r indentRule
	r.kind = kind
	dirSet := false
	for _, p := range pairs {
		f, s := p[0], p[1]
		switch kind {
		case 0: // the same indentation on both sides
			if f != s {
				return r, false
			}
		case 1: // the file carries one fixed extra prefix
			if f == s || !strings.HasPrefix(f, s) || (r.prefix != "" && r.prefix != f[len(s):]) {
				return r, false
			}
			r.prefix = f[len(s):]
		case 2: // the search text carries one fixed extra prefix
			if s == f || !strings.HasPrefix(s, f) || (r.prefix != "" && r.prefix != s[len(f):]) {
				return r, false
			}
			r.prefix = s[len(f):]
		case 3: // tabs on one side, spaces on the other, one fixed width
			if f == "" && s == "" {
				continue
			}
			if f == "" || s == "" {
				return r, false
			}
			var fileTabs bool
			switch {
			case allTabs(f) && allSpaces(s):
				fileTabs = true
			case allSpaces(f) && allTabs(s):
				fileTabs = false
			default:
				return r, false
			}
			if dirSet && fileTabs != r.fileTabs {
				return r, false
			}
			r.fileTabs, dirSet = fileTabs, true
			tabs, spaces := f, s
			if !fileTabs {
				tabs, spaces = s, f
			}
			w := len(spaces) / len(tabs)
			if w < 1 || len(spaces)%len(tabs) != 0 {
				return r, false
			}
			if r.tabWidth != 0 && r.tabWidth != w {
				return r, false
			}
			r.tabWidth = w
		}
	}
	return r, true
}

// forgivingMatch finds old in text when the exact match fails: whole lines
// must be equal after trimming their ends, so only whitespace may differ.
// It returns the span of the match in text and the re-indented replacement,
// or start -1 when nothing matches.
func forgivingMatch(path, text, old, repl string) (start, end int, newRepl string, err error) {
	fileLines := splitTextLines(text)
	searchLines, oldEndsBreak := linesOf(old)
	searchLines, before, after := coreLines(searchLines)
	if len(searchLines) == 0 {
		return -1, 0, "", nil // nothing to compare on
	}
	var hits []int
	for i := 0; i+len(searchLines) <= len(fileLines); i++ {
		if !lineWindowMatches(fileLines, searchLines, i) {
			continue
		}
		if oldEndsBreak && fileLines[i+len(searchLines)-1].breakLen == 0 {
			continue
		}
		hits = append(hits, i)
	}
	switch len(hits) {
	case 0:
		return -1, 0, "", nil
	case 1:
		// unique — fall through
	default:
		return -1, 0, "", fmt.Errorf("'old' text matches %d times in %s; include more surrounding context so it is unique", len(hits), path)
	}
	i := hits[0]
	last := i + len(searchLines) - 1
	rule, err := deriveIndentRule(indentPairs(fileLines, searchLines, i))
	if err != nil {
		return -1, 0, "", nil
	}
	newLines, newEnds := linesOf(repl)
	// Blank lines around the search text are not part of the match, so the same
	// ones around the replacement would be added to the file.
	for ; before > 0 && len(newLines) > 1 && strings.TrimSpace(newLines[0]) == ""; before-- {
		newLines = newLines[1:]
	}
	for ; after > 0 && len(newLines) > 1 && strings.TrimSpace(newLines[len(newLines)-1]) == ""; after-- {
		newLines = newLines[:len(newLines)-1]
	}
	out := make([]string, len(newLines))
	for j, l := range newLines {
		c, err := rule.convert(l)
		if err != nil {
			return -1, 0, "", nil
		}
		out[j] = c
	}
	converted := strings.Join(out, "\n")
	if newEnds {
		converted += "\n"
	}
	end = fileLines[last].end
	if oldEndsBreak {
		end += fileLines[last].breakLen
	}
	return fileLines[i].start, end, converted, nil
}

type textLine struct {
	content  string
	start    int // first byte in text
	end      int // byte after the last content byte
	breakLen int // bytes of the line break after the line, 0 for the last one
}

func splitTextLines(text string) []textLine {
	var lines []textLine
	s := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '\n' {
			continue
		}
		breakLen := 1
		if i > s && text[i-1] == '\r' {
			breakLen = 2
		}
		lines = append(lines, textLine{content: text[s:i], start: s, end: i, breakLen: breakLen})
		s = i + 1
	}
	if s < len(text) {
		lines = append(lines, textLine{content: text[s:], start: s, end: len(text)})
	}
	return lines
}

// linesOf splits s into its lines; the second result says whether s ends with
// a line break, which then belongs to the match.
func linesOf(s string) ([]string, bool) {
	ends := strings.HasSuffix(s, "\n")
	if ends {
		s = s[:len(s)-1]
	}
	return strings.Split(s, "\n"), ends
}

// coreLines drops the leading and trailing blank lines of a search text;
// they do not take part in the comparison. It also says how many it dropped.
func coreLines(lines []string) (core []string, before, after int) {
	a, b := 0, len(lines)
	for a < b && strings.TrimSpace(lines[a]) == "" {
		a++
	}
	for b > a && strings.TrimSpace(lines[b-1]) == "" {
		b--
	}
	return lines[a:b], a, len(lines) - b
}

// indentPairs is the indentation of each non-blank search line next to the
// one of the file line it matches at window start at.
func indentPairs(file []textLine, search []string, at int) [][2]string {
	var pairs [][2]string
	for j, want := range search {
		if strings.TrimSpace(want) == "" {
			continue
		}
		pairs = append(pairs, [2]string{indent(file[at+j].content), indent(want)})
	}
	return pairs
}

func lineWindowMatches(file []textLine, search []string, at int) bool {
	for j, want := range search {
		got := file[at+j].content
		if strings.TrimSpace(got) != strings.TrimSpace(want) {
			return false
		}
	}
	return true
}

// indent is the run of spaces and tabs at the start of a line.
func indent(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func allTabs(s string) bool {
	return !strings.ContainsAny(s, " ")
}

func allSpaces(s string) bool {
	return !strings.ContainsAny(s, "\t")
}

// notFoundError builds the error for an edit whose text is nowhere in the
// file, pointing at the change already being there or the closest lines.
func notFoundError(path, text, old, repl string) error {
	msg := fmt.Sprintf("'old' text not found in %s", path)
	if strings.TrimSpace(repl) != "" && strings.Contains(text, repl) {
		msg += "; the new text is already in the file, so the change may be done"
	}
	if full := closestLines(text, old, msg); full != "" {
		return errors.New(full)
	}
	return errors.New(msg)
}

// closestLines suggests the window of file lines that comes closest to the
// search text, or nothing when nothing is close enough to be useful.
func closestLines(text, old, base string) string {
	fileLines := splitTextLines(text)
	sl, _ := linesOf(old)
	searchLines, _, _ := coreLines(sl)
	w := len(searchLines)
	if w == 0 || len(fileLines) < w {
		return ""
	}
	best, bestScore := -1, 0
	for i := 0; i+w <= len(fileLines); i++ {
		score := 0
		for j, want := range searchLines {
			if strings.TrimSpace(fileLines[i+j].content) == strings.TrimSpace(want) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return ""
	}
	// Only suggest when a real line matches: at least one equal line with a
	// letter or digit, and at least a third of the non-blank search lines.
	nonBlank, meaningful := 0, false
	for j, want := range searchLines {
		if strings.TrimSpace(want) == "" {
			continue
		}
		nonBlank++
		eq := strings.TrimSpace(fileLines[best+j].content) == strings.TrimSpace(want)
		if eq && hasLetterOrDigit(want) {
			meaningful = true
		}
	}
	if !meaningful || 3*bestScore < nonBlank {
		return ""
	}
	header := "; the closest lines are:\n"
	var b strings.Builder
	b.WriteString(base + header)
	for j := 0; j < w && j < 12; j++ {
		line := fmt.Sprintf("%d: %s\n", best+j+1, fileLines[best+j].content)
		if b.Len()+len(line) > 1500 {
			break
		}
		b.WriteString(line)
	}
	if b.Len() == len(base)+len(header) {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
