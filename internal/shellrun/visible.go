package shellrun

import (
	"strconv"
	"strings"
	"unicode"
)

// Visible makes text safe to show where someone decides about it. Characters
// that a terminal acts on instead of showing them, such as escape sequences
// that hide or recolor text or change its direction, come out as codes like
// \x1b. Line breaks and tabs stay.
func Visible(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	var before rune
	for _, r := range s {
		unseen := Unseen(before, r)
		before = r
		if r == '\n' || r == '\t' || unicode.IsPrint(r) && !unseen {
			b.WriteRune(r)
			continue
		}
		code := strconv.QuoteRuneToASCII(r)
		b.WriteString(code[1 : len(code)-1])
	}
	return b.String()
}

// Unseen reports whether r, which follows before, is a printable character that
// shows nothing. A row of them can carry a message that only a model reads. One
// that picks the look of an emoji is ordinary writing.
func Unseen(before, r rune) bool {
	look := func(r rune) bool { return r == '\ufe0e' || r == '\ufe0f' }
	if look(r) {
		return before <= ' ' || unicode.Is(unicode.Variation_Selector, before)
	}
	return unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// Display makes text from a model, a file or the web safe to print in a
// terminal, and leaves ordinary writing alone: unlike Visible it keeps the
// special spaces and joiners that languages and emoji need. What a terminal
// would obey, and what reverses the direction of text, comes out as a code.
func Display(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\r':
			// Alone it would let later text overwrite earlier text.
		case r == '\n', r == '\t', r == '\u200c', r == '\u200d', unicode.IsGraphic(r):
			b.WriteRune(r)
		default:
			code := strconv.QuoteRuneToASCII(r)
			b.WriteString(code[1 : len(code)-1])
		}
	}
	return b.String()
}
