package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/charmbracelet/x/ansi"
)

// The transcript of a full-screen chat is a list of entries that say what
// happened, not how it looks. They are drawn for the current width and theme
// when the screen is built, so a resized window or a terminal that turns out
// to be light redraws everything correctly.
//
// Everything a model, a tool or a file wrote passes through clean before it
// is drawn: escape sequences and other control characters are shown as codes,
// so they can colour nothing, move nothing and place no image.

type entryKind int

const (
	entryUser    entryKind = iota // what the user sent
	entryAnswer                   // the assistant's text, as Markdown
	entryTool                     // one tool call
	entryNote                     // a quiet remark from the program
	entryFailure                  // something went wrong
	entryDetail                   // an approval too tall for the question pane
	entryHunk                     // one change of a file, under review
	entryImage                    // a picture
	entryArt                      // the llama, on request
	entryRaw                      // text that is styled already
)

type toolState int

const (
	toolRunning toolState = iota
	toolDone
	toolDeclined
	toolFailed
)

type entry struct {
	kind entryKind
	text string

	// A tool call.
	tool    string
	args    string // one line saying what it is called with
	sub     bool   // made by a subagent
	state   toolState
	note    string // why a hook stopped it
	reason  string // why it failed, in short
	started time.Time
	took    time.Duration

	// A change under review.
	hunk     hunks.Hunk
	n, total int

	img *shownImage

	// The drawn form, kept until the width or the theme changes.
	out      string
	outWidth int
	outTheme *theme
}

// clean makes text from outside safe to draw.
func clean(s string) string {
	return shellrun.Visible(strings.ReplaceAll(s, "\t", "    "))
}

// cleanLine is clean for a place that has a single line.
func cleanLine(s string) string {
	return strings.Join(strings.Fields(clean(s)), " ")
}

// imageSpot says where in the drawn transcript a picture belongs.
type imageSpot struct {
	img        *shownImage
	line, col  int
	cols, rows int
}

// drawTranscript draws the entries for width cells, and says where its
// pictures belong.
func drawTranscript(th *theme, entries []*entry, width int) (string, []imageSpot) {
	var b strings.Builder
	var spots []imageSpot
	line := 0
	for i, e := range entries {
		if i > 0 {
			sep := "\n\n"
			if e.kind == entryTool && entries[i-1].kind == entryTool {
				sep = "\n" // a run of calls reads as one group
			}
			b.WriteString(sep)
			line += len(sep)
		}
		out := e.draw(th, width)
		if e.kind == entryImage && e.img != nil && e.img.rows > 0 {
			spots = append(spots, imageSpot{img: e.img, line: line + 1, col: 2, cols: e.img.cols, rows: e.img.rows})
		}
		b.WriteString(out)
		line += strings.Count(out, "\n")
	}
	return b.String(), spots
}

func (e *entry) draw(th *theme, width int) string {
	if e.out != "" && e.outWidth == width && e.outTheme == th && e.kind != entryImage {
		return e.out
	}
	var out string
	switch e.kind {
	case entryUser:
		out = drawUser(th, e.text, width)
	case entryAnswer:
		out = drawAnswer(th, e.text, width, false)
	case entryTool:
		out = e.drawTool(th, width)
	case entryNote:
		out = th.mutedS.Render(ansi.Wrap(e.text, width, ""))
	case entryFailure:
		out = th.dangerS.Render(ansi.Wrap("✗ "+e.text, width, ""))
	case entryDetail:
		out = th.toolName.Render(cleanLine(e.tool)) + "\n" + drawDiffText(th, e.text, width, e.tool != "run_command")
	case entryHunk:
		out = renderHunk(th, e.hunk, e.n, e.total, width)
	case entryImage:
		out = e.img.draw(th, width)
	case entryArt:
		if out = drawWelcomeArt(th, width, 1000, 1); out == "" {
			out = th.mutedS.Render("(the llama needs a wider window)")
		}
		out = strings.TrimLeft(out, "\n")
	default:
		out = ansi.Wrap(e.text, width, "")
	}
	e.out, e.outWidth, e.outTheme = out, width, th
	return out
}

// drawUser shows what the user sent the way it was typed at a prompt.
func drawUser(th *theme, text string, width int) string {
	lines := strings.Split(ansi.Wrap(clean(text), max(width-2, 1), ""), "\n")
	for i, l := range lines {
		lead := "  "
		if i == 0 {
			lead = th.promptS.Render("❯") + " "
		}
		lines[i] = lead + th.strong.Render(l)
	}
	return strings.Join(lines, "\n")
}

// drawAnswer renders Markdown beside a thin bar that runs through the sky
// from the first line to the last. live adds the caret of a text that is
// still being written.
func drawAnswer(th *theme, text string, width int, live bool) string {
	body := th.markdown(showTags(prose(text)), max(width-2, 10))
	lines := strings.Split(body, "\n")
	if live {
		last := len(lines) - 1
		lines[last] = strings.TrimRight(lines[last], " ") + lipgloss.NewStyle().Foreground(th.sky[3]).Render("▍")
	}
	// A short answer stays at the top of the sky; a long one reaches the
	// horizon.
	ramp := th.skyRamp(max(len(lines), 16))
	for i, l := range lines {
		lines[i] = lipgloss.NewStyle().Foreground(ramp[i]).Render("▎") + " " + l
	}
	return strings.Join(lines, "\n")
}

func (e *entry) drawTool(th *theme, width int) string {
	lead := ""
	if e.sub {
		lead = "  " + th.faintS.Render("↳") + " "
	}
	var mark string
	switch e.state {
	case toolRunning:
		mark = th.toolS.Render("○")
	case toolDone:
		mark = th.okS.Render("●")
	case toolDeclined:
		mark = th.warnS.Render("⊘")
	default:
		mark = th.dangerS.Render("✗")
	}
	head := lead + mark + " " + th.toolName.Render(e.tool)
	tail := ""
	switch {
	case e.state == toolDeclined:
		tail = "  " + th.warnS.Render("(declined)")
	case e.reason != "":
		tail = "  " + th.faintS.Render(ansi.Truncate(e.reason, max(width/3, 12), "…"))
	case e.took >= time.Second:
		tail = "  " + th.faintS.Render(e.took.Round(100*time.Millisecond).String())
	}
	room := width - lipgloss.Width(head) - lipgloss.Width(tail) - 2
	out := head
	if e.args != "" && room > 3 {
		out += "  " + th.mutedS.Render(ansi.Truncate(e.args, room, "…"))
	}
	out += tail
	if e.note != "" {
		out += "\n" + th.dangerS.Render(ansi.Wrap("  ("+e.note+")", width, ""))
	}
	return out
}

// toolArgs says in one line what a tool is called with: the argument a person
// would name first, then the others. raw is the call's JSON; summary is used
// when it cannot be read.
func toolArgs(raw json.RawMessage, summary string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return cleanLine(summary)
	}
	show := func(v any) string {
		switch v := v.(type) {
		case string:
			return cleanLine(v)
		case []any:
			return fmt.Sprintf("%d items", len(v))
		case map[string]any:
			return fmt.Sprintf("%d fields", len(v))
		default:
			return cleanLine(fmt.Sprint(v))
		}
	}
	var parts []string
	for _, k := range []string{"command", "path", "file_path", "file", "pattern", "query", "url", "task", "name"} {
		if v, ok := m[k]; ok {
			parts = append(parts, show(v))
			delete(m, k)
			break
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := show(m[k])
		if len(v) > 40 {
			v = ansi.Truncate(v, 40, "…")
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "  ")
}

// drawDiffText wraps text for width cells and colours it when it is a diff:
// added and removed lines, and hunk headers. A line keeps its colour where it
// wraps, and a wrapped piece never gets one of its own: "--force" at the
// start of the second row of a long command is not a removed line.
func drawDiffText(th *theme, text string, width int, diff bool) string {
	var out []string
	for _, l := range strings.Split(clean(text), "\n") {
		wrapped := ansi.Wrap(l, width, "")
		switch {
		case !diff:
		case strings.HasPrefix(l, "@@"):
			wrapped = th.hunkHead.Render(wrapped)
		case strings.HasPrefix(l, "+"):
			wrapped = th.added.Render(wrapped)
		case strings.HasPrefix(l, "-"):
			wrapped = th.removed.Render(wrapped)
		}
		out = append(out, wrapped)
	}
	return strings.Join(out, "\n")
}

// flow sets parts side by side with sep between them and starts a new line
// where the next part does not fit in width; a part is never broken.
func flow(parts []string, sep string, width int) string {
	var b strings.Builder
	used := 0
	for i, p := range parts {
		w := lipgloss.Width(p)
		switch {
		case i == 0:
		case used+lipgloss.Width(sep)+w > width:
			b.WriteString("\n")
			used = 0
		default:
			b.WriteString(sep)
			used += lipgloss.Width(sep)
		}
		b.WriteString(p)
		used += w
	}
	return b.String()
}
