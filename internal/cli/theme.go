package cli

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// Dusk Glass in a terminal: a desert evening behind frosted glass.
//
// This file is the one place the look of the full-screen chats is defined.
// The colours are those of the logo and the website. A terminal owns its
// background and its text colour, so body text keeps the terminal's own
// colour and only accents are coloured; that also keeps the screen readable
// when the background was guessed wrong.
//
// Every colour has four forms: for light and for dark backgrounds, each in
// full colour and in the 16 colours of old terminals. Bubble Tea reduces full
// colour to 256 colours itself and removes colour for NO_COLOR.

// tone is one colour of the palette. ansi 0 to 15 are the terminal's own 16
// colours; -1 means "no colour there".
type tone struct {
	light, dark         string
	ansiLight, ansiDark int
}

var (
	// The sky of the logo, top to bottom.
	tonePeriwinkle = tone{"#5b3fc4", "#9573fd", 4, 12}
	toneViolet     = tone{"#7a35bd", "#b273f8", 5, 13}
	toneOrchid     = tone{"#a02fa1", "#de76df", 5, 13}
	tonePink       = tone{"#b02a86", "#f67acb", 5, 13}
	toneCoral      = tone{"#bd2b6e", "#fe80bd", 1, 9}

	tonePrompt = tone{"#b02a86", "#ff9cc0", 5, 13}
	toneTool   = tone{"#4b46c9", "#adb1fd", 4, 12}
	toneMuted  = tone{"#6b5a80", "#b4a9d0", 8, 8}
	toneFaint  = tone{"#9488a8", "#7d7299", 8, 8}
	toneEdge   = tone{"#cfc4dd", "#4a3b66", 8, 8}
	toneWarn   = tone{"#8a5a00", "#ffd08a", 3, 11}
	toneOK     = tone{"#1f7a3d", "#a8e6b8", 2, 10}
	toneDanger = tone{"#c2183f", "#ff7a90", 1, 9}
	toneCode   = tone{"#8a2170", "#f5b8e6", 5, 13}
	toneCodeBg = tone{"#ebe4f5", "#33244f", -1, -1}
	toneAddBg  = tone{"#dff3e4", "#1b3526", -1, -1}
	toneDelBg  = tone{"#fbe1e6", "#42202c", -1, -1}
	toneChipBg = tone{"#e4d9ff", "#45326b", -1, -1}
	toneChipFg = tone{"#2e1136", "#f7f2ff", -1, -1}

	// Code in answers.
	toneSynText     = tone{"#2e1136", "#e9e2fb", -1, -1}
	toneSynComment  = tone{"#8a7d9e", "#8478a6", 8, 8}
	toneSynKeyword  = tone{"#7a35bd", "#c9a2ff", 5, 13}
	toneSynType     = tone{"#4b46c9", "#adb1fd", 4, 12}
	toneSynFunction = tone{"#b02a86", "#ff9cc0", 5, 13}
	toneSynString   = tone{"#1f7a3d", "#a8e6b8", 2, 10}
	toneSynNumber   = tone{"#8a5a00", "#ffd08a", 3, 11}
)

// theme is the palette resolved for one terminal, with the styles built from
// it. Make one with newTheme; it never changes afterwards.
type theme struct {
	dark    bool
	profile colorprofile.Profile

	sky [5]color.Color // periwinkle, violet, orchid, pink, coral

	prompt, tool, muted, faint, edge color.Color
	warn, ok, danger                 color.Color

	// Text styles. Body text has no style: it is the terminal's own.
	strong, mutedS, faintS, promptS, toolS, toolName lipgloss.Style
	warnS, okS, dangerS, chip                        lipgloss.Style
	added, removed, hunkHead                         lipgloss.Style

	md map[int]*glamour.TermRenderer // markdown renderers by width
}

// defaultTheme is used until the terminal has told its colours, and in tests.
var defaultTheme = newTheme(true, colorprofile.TrueColor)

// newTheme resolves the palette for a dark or light background and for what
// the terminal can show.
func newTheme(dark bool, profile colorprofile.Profile) *theme {
	if profile == colorprofile.Unknown {
		profile = colorprofile.TrueColor
	}
	th := &theme{dark: dark, profile: profile, md: map[int]*glamour.TermRenderer{}}
	c := th.color
	th.sky = [5]color.Color{c(tonePeriwinkle), c(toneViolet), c(toneOrchid), c(tonePink), c(toneCoral)}
	th.prompt, th.tool, th.muted, th.faint = c(tonePrompt), c(toneTool), c(toneMuted), c(toneFaint)
	th.edge = c(toneEdge)
	th.warn, th.ok, th.danger = c(toneWarn), c(toneOK), c(toneDanger)

	s := lipgloss.NewStyle()
	th.strong = s.Bold(true)
	th.mutedS = s.Foreground(th.muted)
	th.faintS = s.Foreground(th.faint)
	th.promptS = s.Foreground(th.prompt).Bold(true)
	th.toolS = s.Foreground(th.tool)
	th.toolName = s.Foreground(th.tool).Bold(true)
	th.warnS = s.Foreground(th.warn)
	th.okS = s.Foreground(th.ok)
	th.dangerS = s.Foreground(th.danger).Bold(true)
	th.hunkHead = s.Foreground(th.tool)
	th.added = s.Foreground(th.ok)
	th.removed = s.Foreground(th.danger)
	if th.fullColor() {
		// Tinted backgrounds need colours that are certain to be dark or
		// light enough; the 16 colours of a terminal are anybody's guess.
		th.added = th.added.Background(c(toneAddBg))
		th.removed = th.removed.Background(c(toneDelBg))
		th.chip = s.Foreground(c(toneChipFg)).Background(c(toneChipBg)).Padding(0, 1)
	} else {
		th.chip = s.Reverse(true).Padding(0, 1)
	}
	return th
}

// fullColor reports whether the terminal shows at least 256 colours.
func (th *theme) fullColor() bool { return th.profile >= colorprofile.ANSI256 }

// color resolves a tone for this terminal.
func (th *theme) color(t tone) color.Color {
	if s := th.colorString(t); s != "" {
		return lipgloss.Color(s)
	}
	return lipgloss.NoColor{}
}

// colorString is color in the form style sheets take: "#rrggbb", a number
// from 0 to 15, or "" for no colour.
func (th *theme) colorString(t tone) string {
	if th.profile <= colorprofile.ASCII {
		return ""
	}
	if !th.fullColor() {
		n := t.ansiLight
		if th.dark {
			n = t.ansiDark
		}
		if n < 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	if th.dark {
		return t.dark
	}
	return t.light
}

// skyRamp returns n colours running through the sky, periwinkle first. With
// 16 colours it is the nearest of the five, so it never dithers.
func (th *theme) skyRamp(n int) []color.Color {
	if n <= 0 {
		return nil
	}
	out := make([]color.Color, n)
	if !th.fullColor() || n < 2 {
		for i := range out {
			out[i] = th.sky[i*len(th.sky)/n]
		}
		return out
	}
	return lipgloss.Blend1D(n, th.sky[:]...)
}

// horizon is a hairline of width cells that starts in the colours from and
// to, two neighbours in the sky, and runs out into the quiet edge colour. It
// is the "one fine light edge" of a pane. The screen as a whole follows the
// sky from top to bottom: the line under the title has its first colours, the
// edge of the input pane its last.
func (th *theme) horizon(width int, glyph string, from, to color.Color) string {
	if width <= 0 {
		return ""
	}
	if !th.fullColor() {
		lit := min(width, max(width/3, 4))
		return lipgloss.NewStyle().Foreground(from).Render(strings.Repeat(glyph, lit)) +
			lipgloss.NewStyle().Foreground(th.edge).Render(strings.Repeat(glyph, width-lit))
	}
	lit := min(width, max(width*2/3, 6))
	ramp := lipgloss.Blend1D(lit, from, to, to, th.edge)
	var b strings.Builder
	for i := range lit {
		b.WriteString(lipgloss.NewStyle().Foreground(ramp[i]).Render(glyph))
	}
	b.WriteString(lipgloss.NewStyle().Foreground(th.edge).Render(strings.Repeat(glyph, width-lit)))
	return b.String()
}

// paneKind picks the edge of a pane.
type paneKind int

const (
	paneInput  paneKind = iota // the last colours of the sky
	panePlan                   // periwinkle: nothing is changed in plan mode
	paneAsk                    // amber: waits for an answer
	paneDanger                 // red all round
	paneQuiet                  // no light of its own
)

// pane draws content in a glass pane of width cells in all: quiet sides and
// bottom, and one light edge on top that can carry a title. Content must be
// wrapped to width-4 already. rule, when given, draws the top edge beside the
// title instead of the kind's own.
func (th *theme) pane(kind paneKind, title, content string, width int, rule func(n int) string) string {
	inner := max(width-4, 1)
	side := lipgloss.NewStyle().Foreground(th.edge)
	titleStyle := th.strong
	edge := th.edge
	switch kind {
	case paneInput:
		edge = th.sky[3]
	case panePlan:
		edge = th.sky[0]
		titleStyle = lipgloss.NewStyle().Foreground(th.sky[0]).Bold(true)
	case paneAsk:
		edge = th.warn
		titleStyle = th.warnS.Bold(true)
	case paneDanger:
		edge = th.danger
		side = lipgloss.NewStyle().Foreground(th.danger)
		titleStyle = th.dangerS
	}
	lit := lipgloss.NewStyle().Foreground(edge)
	if rule == nil {
		switch kind {
		case paneInput:
			rule = func(n int) string { return th.horizon(n, "─", th.sky[3], th.sky[4]) }
		case panePlan:
			rule = func(n int) string { return th.horizon(n, "─", th.sky[0], th.sky[1]) }
		default:
			rule = func(n int) string { return lit.Render(strings.Repeat("─", max(n, 0))) }
		}
	}
	rest := width - 2
	top := lit.Render("╭")
	if title != "" && rest > 8 {
		title = ansi.Truncate(title, rest-4, "…")
		top += lit.Render("─") + " " + titleStyle.Render(title) + " "
		rest -= lipgloss.Width(title) + 3
	}
	closing := side
	if kind == paneAsk {
		closing = lit
	}
	top += rule(rest) + closing.Render("╮")
	var b strings.Builder
	b.WriteString(top)
	for _, line := range strings.Split(content, "\n") {
		pad := strings.Repeat(" ", max(inner-lipgloss.Width(line), 0))
		b.WriteString("\n" + side.Render("│") + " " + line + pad + " " + side.Render("│"))
	}
	b.WriteString("\n" + side.Render("╰"+strings.Repeat("─", max(width-2, 0))+"╯"))
	return b.String()
}

// keyHints renders "key label" pairs on one line, as many as fit in width.
// The first pairs are the important ones.
func (th *theme) keyHints(width int, pairs ...[2]string) string {
	var b strings.Builder
	used := 0
	for i, p := range pairs {
		item := th.strong.Render(p[0]) + " " + th.mutedS.Render(p[1])
		w := lipgloss.Width(item)
		if i > 0 {
			w += 3
		}
		if used+w > width && i > 0 {
			break
		}
		if i > 0 {
			b.WriteString(th.faintS.Render(" · "))
		}
		b.WriteString(item)
		used += w
	}
	return b.String()
}

// meter is a small bar of cells that fills with the sky as part of a whole is
// used; the last stretch turns to the warning colour.
func (th *theme) meter(used, total, cells int) string {
	if total <= 0 || cells <= 0 {
		return ""
	}
	frac := min(max(float64(used)/float64(total), 0.0), 1.0)
	full := int(frac*float64(cells) + 0.5)
	if used > 0 && full == 0 {
		full = 1
	}
	ramp := th.skyRamp(cells)
	var b strings.Builder
	for i := range cells {
		switch {
		case i >= full:
			b.WriteString(lipgloss.NewStyle().Foreground(th.edge).Render("▱"))
		case frac >= 0.85:
			b.WriteString(lipgloss.NewStyle().Foreground(th.warn).Render("▰"))
		default:
			b.WriteString(lipgloss.NewStyle().Foreground(ramp[i]).Render("▰"))
		}
	}
	return b.String()
}

// markdown renders an answer for width cells. Renderers are kept per width.
func (th *theme) markdown(text string, width int) string {
	width = max(width, 10)
	r := th.md[width]
	if r == nil {
		var err error
		r, err = glamour.NewTermRenderer(
			glamour.WithStylesFromJSONBytes([]byte(th.markdownStyle())),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			return ansi.Wrap(text, width, "")
		}
		if len(th.md) > 8 { // a window being dragged makes many widths
			clear(th.md)
		}
		th.md[width] = r
	}
	out, err := r.Render(text)
	if err != nil {
		return ansi.Wrap(text, width, "")
	}
	if !th.fullColor() {
		// The highlighter of code blocks knows no small palettes: bring
		// its colours down to what the terminal has.
		var b strings.Builder
		w := &colorprofile.Writer{Forward: &b, Profile: max(th.profile, colorprofile.ASCII)}
		if _, err := w.WriteString(out); err == nil {
			out = b.String()
		}
	}
	return strings.Trim(out, "\n")
}

// markdownStyle is the Glamour style sheet of the theme.
func (th *theme) markdownStyle() string {
	q := func(t tone) string {
		if s := th.colorString(t); s != "" {
			return fmt.Sprintf(`"color": %q,`, s)
		}
		return ""
	}
	// The highlighter of code blocks only reads "#rrggbb"; the terminal
	// output is reduced to the 16 colours afterwards.
	hq := func(t tone) string {
		if th.profile <= colorprofile.ASCII {
			return ""
		}
		if th.dark {
			return fmt.Sprintf(`"color": %q,`, t.dark)
		}
		return fmt.Sprintf(`"color": %q,`, t.light)
	}
	codeLook := `"prefix": " ", "suffix": " "`
	if !th.fullColor() {
		codeLook = `"bold": true` // no tint to set it apart
	}
	bg := func(t tone) string {
		if s := th.colorString(t); s != "" {
			return fmt.Sprintf(`"background_color": %q,`, s)
		}
		return ""
	}
	return fmt.Sprintf(`{
	"document": { "margin": 0 },
	"block_quote": { %[1]s "indent": 1, "indent_token": "│ " },
	"paragraph": {},
	"list": { "level_indent": 2 },
	"heading": { "block_suffix": "\n", "bold": true },
	"h1": { %[2]s "bold": true },
	"h2": { %[3]s "bold": true },
	"h3": { "bold": true },
	"h4": { "bold": true },
	"h5": { %[1]s "bold": true },
	"h6": { %[1]s "bold": false },
	"text": {},
	"strikethrough": { "crossed_out": true },
	"emph": { "italic": true },
	"strong": { "bold": true },
	"hr": { %[4]s "format": "\n────────\n" },
	"item": { "block_prefix": "• " },
	"enumeration": { "block_prefix": ". " },
	"task": { "ticked": "[✓] ", "unticked": "[ ] " },
	"link": { %[5]s "underline": true },
	"link_text": { %[5]s "bold": true },
	"image": { %[5]s "underline": true },
	"image_text": { %[1]s "format": "image: {{.text}}" },
	"code": { %[6]s %[7]s %[16]s },
	"code_block": { "margin": 2, "chroma": {
		"text": { %[8]s "bold": false },
		"error": { %[9]s "bold": false },
		"comment": { %[10]s "italic": true },
		"keyword": { %[11]s "bold": false },
		"keyword_reserved": { %[11]s "bold": false },
		"keyword_namespace": { %[11]s "bold": false },
		"keyword_type": { %[12]s "bold": false },
		"operator": { %[13]s "bold": false },
		"punctuation": { %[17]s "bold": false },
		"name_builtin": { %[12]s "bold": false },
		"name_tag": { %[11]s "bold": false },
		"name_attribute": { %[13]s "bold": false },
		"name_class": { %[12]s "bold": false },
		"name_decorator": { %[13]s "bold": false },
		"name_function": { %[13]s "bold": false },
		"literal_number": { %[14]s "bold": false },
		"literal_string": { %[15]s "bold": false },
		"literal_string_escape": { %[14]s "bold": false },
		"generic_deleted": { %[9]s "bold": false },
		"generic_inserted": { %[15]s "bold": false },
		"generic_emph": { "italic": true },
		"generic_strong": { "bold": true },
		"generic_subheading": { %[17]s "bold": false }
	}},
	"table": {},
	"definition_description": { "block_prefix": "\n  " },
	"html_block": {},
	"html_span": {}
}`,
		q(toneMuted), q(toneViolet), q(tonePeriwinkle), q(toneEdge), q(toneTool),
		q(toneCode), bg(toneCodeBg),
		hq(toneSynText), hq(toneDanger), hq(toneSynComment), hq(toneSynKeyword), hq(toneSynType),
		hq(toneSynFunction), hq(toneSynNumber), hq(toneSynString), codeLook, hq(toneMuted))
}
