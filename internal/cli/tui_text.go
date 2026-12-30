package cli

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// prose is clean for what people read, such as an answer. Models like special
// spaces ("5 MB" with a narrow one) and invisible joiners, which clean shows
// as codes. Here a space is a space and what nobody can see is left out.
//
// It is not for commands, paths or changes that somebody approves: there such
// a character can matter, so it has to be seen.
func prose(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		switch {
		case r == '\u200d' && i > 0 && i < len(runes)-1 && joinsPicture(runes[i-1]) && joinsPicture(runes[i+1]):
			// Kept from clean: it makes one picture of two.
			b.WriteRune(joinerStandIn)
		case unicode.Is(unicode.Zs, r):
			b.WriteByte(' ')
		case r == '\u00ad', r == '\u200b', r == '\u200c', r == '\u200d', r == '\u2060', r == '\ufeff':
		case r == joinerStandIn:
		default:
			b.WriteRune(r)
		}
	}
	return strings.ReplaceAll(clean(b.String()), string(joinerStandIn), "\u200d")
}

// joinerStandIn takes the place of a joiner while clean runs, which lets it
// pass: the replacement character is printable.
const joinerStandIn = '\ufffd'

// joinsPicture reports whether r can stand beside the joiner of an emoji.
func joinsPicture(r rune) bool {
	return unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) || r == '\ufe0f'
}

// styledTags are the tags that the renderer handles, or that only say how
// text looks: nothing is lost when they are not shown.
var styledTags = []string{"br", "img", "b", "i", "u", "em", "strong", "sub", "sup", "kbd", "details", "summary"}

var tagStart = regexp.MustCompile(`<[/!?]?([a-zA-Z][a-zA-Z0-9-]*)?`)

// answerParser finds the HTML in an answer as the renderer would.
var answerParser = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList)).Parser()

// showTags makes tags in Markdown literal text. The renderer drops them, and
// with them words such as <file> in "open <file>".
func showTags(md string) string {
	if !strings.Contains(md, "<") {
		return md
	}
	src := []byte(md)
	var at []int // the "<" to escape
	find := func(seg text.Segment) {
		for _, m := range tagStart.FindAllSubmatchIndex(seg.Value(src), -1) {
			name := ""
			if m[2] >= 0 {
				name = strings.ToLower(string(src[seg.Start+m[2] : seg.Start+m[3]]))
			}
			if m[1]-m[0] > 1 && !slices.Contains(styledTags, name) {
				at = append(at, seg.Start+m[0])
			}
		}
	}
	_ = ast.Walk(answerParser.Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.RawHTML:
			// One tag; what follows its name is not looked at.
			first := n.Segments.At(0)
			before := len(at)
			find(first)
			at = at[:min(len(at), before+1)]
		case *ast.HTMLBlock:
			for i := range n.Lines().Len() {
				find(n.Lines().At(i))
			}
			if n.HasClosure() {
				find(n.ClosureLine)
			}
		}
		return ast.WalkContinue, nil
	})
	slices.Sort(at)
	var b strings.Builder
	last := 0
	for _, p := range slices.Compact(at) {
		b.WriteString(md[last:p] + `\`)
		last = p
	}
	return b.String() + md[last:]
}
