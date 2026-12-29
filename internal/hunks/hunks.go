// Package hunks compares the old and the new text of one file, splits the
// difference into hunks, and rebuilds the file from a selection of them.
//
// A line includes its ending, so changing only "\r\n" to "\n", or adding or
// removing the final newline, is a change.
package hunks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// maxEdits bounds the work of Diff. Texts that need more added and removed
// lines than this are reported as one replacement of everything between their
// common start and end.
const maxEdits = 3000

// Line is one line of a hunk. Op is ' ' for an unchanged line, '-' for a line
// of the old text and '+' for a line of the new text. Text is the line without
// its ending: two lines that differ only there have the same Text.
type Line struct {
	Op   byte
	Text string

	ending string // "\n", "\r\n", or "" at the end of a text without a final newline
}

// Hunk is one region of difference. OldStart and NewStart are 1-based line
// numbers. As in the unified format, the start of a side without any lines is
// the number of the line before the hunk, 0 at the start of the text.
type Hunk struct {
	OldStart, OldLines, NewStart, NewLines int
	Lines                                  []Line
}

// Header returns the hunk header in the form "@@ -a,b +c,d @@".
func (h Hunk) Header() string {
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
}

// from returns the index of the first line of the hunk on both sides.
func (h Hunk) from() (oldFrom, newFrom int) {
	oldFrom, newFrom = h.OldStart, h.NewStart
	if h.OldLines > 0 {
		oldFrom--
	}
	if h.NewLines > 0 {
		newFrom--
	}
	return oldFrom, newFrom
}

// Diff returns the hunks that turn old into new, with up to context unchanged
// lines around each change. Changes separated by fewer than 2*context
// unchanged lines share a hunk. Equal texts give nil.
func Diff(old, new string, context int) []Hunk {
	context = max(context, 0)
	o, n := splitLines(old), splitLines(new)
	pre := 0
	for pre < len(o) && pre < len(n) && o[pre] == n[pre] {
		pre++
	}
	suf := 0
	for suf < len(o)-pre && suf < len(n)-pre && o[len(o)-1-suf] == n[len(n)-1-suf] {
		suf++
	}

	var hs []Hunk
	var last change
	for i, c := range changes(o[pre:len(o)-suf], n[pre:len(n)-suf]) {
		c = change{c.oldFrom + pre, c.oldTo + pre, c.newFrom + pre, c.newTo + pre}
		if i > 0 && c.oldFrom-last.oldTo < 2*context {
			hs[len(hs)-1].add(' ', o[last.oldTo:c.oldFrom])
		} else {
			if i > 0 {
				hs[len(hs)-1].add(' ', o[last.oldTo:last.oldTo+context])
			}
			lead := min(context, c.oldFrom)
			hs = append(hs, Hunk{OldStart: c.oldFrom - lead, NewStart: c.newFrom - lead})
			hs[len(hs)-1].add(' ', o[c.oldFrom-lead:c.oldFrom])
		}
		hs[len(hs)-1].add('-', o[c.oldFrom:c.oldTo])
		hs[len(hs)-1].add('+', n[c.newFrom:c.newTo])
		last = c
	}
	if len(hs) > 0 {
		hs[len(hs)-1].add(' ', o[last.oldTo:min(len(o), last.oldTo+context)])
	}
	for i := range hs {
		// So far the starts are indexes; see from.
		if hs[i].OldLines > 0 {
			hs[i].OldStart++
		}
		if hs[i].NewLines > 0 {
			hs[i].NewStart++
		}
	}
	return hs
}

// add appends lines to the hunk and counts them.
func (h *Hunk) add(op byte, lines []string) {
	for _, l := range lines {
		text := strings.TrimSuffix(l, "\n")
		if len(text) < len(l) {
			text = strings.TrimSuffix(text, "\r")
		}
		h.Lines = append(h.Lines, Line{Op: op, Text: text, ending: l[len(text):]})
	}
	if op != '+' {
		h.OldLines += len(lines)
	}
	if op != '-' {
		h.NewLines += len(lines)
	}
}

// Apply rebuilds the file: accepted hunks come from new, everything else from
// old, byte for byte. All accepted gives exactly new, none exactly old. It is
// an error when accept and hs differ in length or when the hunks are not the
// difference of these two texts.
func Apply(old, new string, hs []Hunk, accept []bool) (string, error) {
	if len(accept) != len(hs) {
		return "", fmt.Errorf("there are %d decisions for %d hunks", len(accept), len(hs))
	}
	o, n := splitLines(old), splitLines(new)
	var out strings.Builder
	oi, ni := 0, 0
	for i, h := range hs {
		oldFrom, newFrom := h.from()
		oldTo, newTo := oldFrom+h.OldLines, newFrom+h.NewLines
		if h.OldLines < 0 || h.NewLines < 0 || oldFrom < oi || newFrom < ni || oldTo > len(o) || newTo > len(n) ||
			!slices.Equal(o[oi:oldFrom], n[ni:newFrom]) || !h.matches(o[oldFrom:oldTo], n[newFrom:newTo]) {
			return "", fmt.Errorf("hunk %d (%s) does not belong to these texts", i+1, h.Header())
		}
		write(&out, o[oi:oldFrom])
		if accept[i] {
			write(&out, n[newFrom:newTo])
		} else {
			write(&out, o[oldFrom:oldTo])
		}
		oi, ni = oldTo, newTo
	}
	if !slices.Equal(o[oi:], n[ni:]) {
		return "", errors.New("the hunks do not cover the whole difference between these texts")
	}
	write(&out, o[oi:])
	return out.String(), nil
}

func write(out *strings.Builder, lines []string) {
	for _, l := range lines {
		out.WriteString(l)
	}
}

// matches reports whether the hunk consists of exactly these lines.
func (h Hunk) matches(o, n []string) bool {
	for _, l := range h.Lines {
		if l.Op != '+' {
			if len(o) == 0 || o[0] != l.Text+l.ending {
				return false
			}
			o = o[1:]
		}
		if l.Op != '-' {
			if len(n) == 0 || n[0] != l.Text+l.ending {
				return false
			}
			n = n[1:]
		}
	}
	return len(o) == 0 && len(n) == 0
}

// Unified renders the hunks as a patch for path (with forward slashes) that
// "git apply" accepts.
func Unified(path string, hs []Hunk) string {
	if len(hs) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	for _, h := range hs {
		b.WriteString(h.Header() + "\n")
		for _, l := range h.Lines {
			b.WriteByte(l.Op)
			b.WriteString(l.Text + l.ending)
			if l.ending == "" {
				b.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	return b.String()
}

// splitLines splits s into lines that keep their ending.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// change says that o[oldFrom:oldTo] became n[newFrom:newTo].
type change struct{ oldFrom, oldTo, newFrom, newTo int }

// changes finds a shortest list of changes with the algorithm of Myers. They
// are in order, with at least one unchanged line between two of them.
func changes(o, n []string) []change {
	if len(o) == 0 && len(n) == 0 {
		return nil
	}
	whole := []change{{0, len(o), 0, len(n)}}
	if len(o) == 0 || len(n) == 0 {
		return whole
	}
	a, b := number(o, n)
	limit := min(len(a)+len(b), maxEdits)
	// v[k+limit+1] is how far into a the best path on diagonal k (x-y) gets.
	// before[d] is the part of v that step d started from, diagonals -d to d.
	v := make([]int32, 2*limit+3)
	var before [][]int32
	mid := limit + 1
	for d := 0; d <= limit; d++ {
		before = append(before, slices.Clone(v[mid-d:mid+d+1]))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[mid+k-1] < v[mid+k+1]) {
				x = int(v[mid+k+1])
			} else {
				x = int(v[mid+k-1]) + 1
			}
			y := x - k
			for x < len(a) && y < len(b) && x >= 0 && y >= 0 && a[x] == b[y] {
				x++
				y++
			}
			v[mid+k] = int32(x)
			if x >= len(a) && y >= len(b) {
				return trace(before, len(a), len(b))
			}
		}
	}
	return whole
}

// trace walks back from the end and collects the changes.
func trace(before [][]int32, x, y int) []change {
	var out []change
	for d := len(before) - 1; d > 0; d-- {
		// Step d started from the diagonals -(d-1) to d-1.
		at := func(k int) int {
			if k < -(d-1) || k > d-1 {
				return -1
			}
			return int(before[d][k+d])
		}
		k := x - y
		prev := k - 1
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			prev = k + 1
		}
		px := at(prev)
		py := px - prev
		// The edit goes from (px,py) one step right or down, equal lines follow.
		ex, ey := px, py
		if prev == k-1 {
			ex++
		} else {
			ey++
		}
		if len(out) > 0 && out[len(out)-1].oldFrom == ex && out[len(out)-1].newFrom == ey {
			out[len(out)-1].oldFrom, out[len(out)-1].newFrom = px, py
		} else {
			out = append(out, change{px, ex, py, ey})
		}
		x, y = px, py
	}
	slices.Reverse(out)
	return out
}

// number gives equal lines equal numbers, which are faster to compare.
func number(o, n []string) (a, b []int32) {
	ids := make(map[string]int32, len(o))
	convert := func(lines []string) []int32 {
		out := make([]int32, len(lines))
		for i, l := range lines {
			id, ok := ids[l]
			if !ok {
				id = int32(len(ids))
				ids[l] = id
			}
			out[i] = id
		}
		return out
	}
	return convert(o), convert(n)
}
