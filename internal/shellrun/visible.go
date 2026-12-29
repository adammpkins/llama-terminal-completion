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
	for _, r := range s {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		code := strconv.QuoteRune(r)
		b.WriteString(code[1 : len(code)-1])
	}
	return b.String()
}
