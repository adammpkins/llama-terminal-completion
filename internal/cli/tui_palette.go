package cli

import (
	"cmp"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The command palette (Ctrl+K): everything a chat can do, found by typing a
// few letters. Choosing an entry does exactly what typing its command does.

// paletteItem is one entry. run is the text that is submitted, as if typed.
type paletteItem struct {
	title string
	hint  string // the command or key that does the same
	run   string
}

type palette struct {
	title  string // "" is Commands
	items  []paletteItem
	query  string
	cursor int
}

// matches returns the entries that fit the query, best first.
func (p *palette) matches() []paletteItem {
	if strings.TrimSpace(p.query) == "" {
		return p.items
	}
	type scored struct {
		item  paletteItem
		score int
	}
	var found []scored
	for _, it := range p.items {
		if s := fuzzyScore(p.query, it.title+" "+it.hint); s > 0 {
			found = append(found, scored{it, s})
		}
	}
	// Few entries: a stable insertion sort keeps the listed order among equals.
	for i := 1; i < len(found); i++ {
		for j := i; j > 0 && found[j].score > found[j-1].score; j-- {
			found[j], found[j-1] = found[j-1], found[j]
		}
	}
	out := make([]paletteItem, len(found))
	for i, f := range found {
		out[i] = f.item
	}
	return out
}

// fuzzyScore is above 0 when the letters of query appear in text in order.
// Letters at the start of a word and letters in a row count more.
func fuzzyScore(query, text string) int {
	q := []rune(strings.ToLower(strings.Join(strings.Fields(query), "")))
	t := []rune(strings.ToLower(text))
	if len(q) == 0 {
		return 1
	}
	score, qi, last := 0, 0, -2
	for i, r := range t {
		if qi == len(q) {
			break
		}
		if r != q[qi] {
			continue
		}
		score++
		if i == 0 || !unicode.IsLetter(t[i-1]) {
			score += 3
		}
		if last == i-1 {
			score += 2
		}
		last = i
		qi++
	}
	if qi < len(q) {
		return 0
	}
	return score
}

// key takes a key press. It returns the command to submit when one was
// chosen, and whether the palette closes.
func (p *palette) key(msg tea.KeyPressMsg) (run string, closed bool) {
	switch msg.String() {
	case "esc", "ctrl+k", "ctrl+c":
		return "", true
	case "enter":
		if m := p.matches(); len(m) > 0 {
			return m[min(p.cursor, len(m)-1)].run, true
		}
		return "", true
	case "up", "ctrl+p", "shift+tab":
		p.cursor--
	case "down", "ctrl+n", "tab":
		p.cursor++
	case "backspace":
		if r := []rune(p.query); len(r) > 0 {
			p.query = string(r[:len(r)-1])
		}
		p.cursor = 0
	default:
		if msg.Text != "" {
			p.query += msg.Text
			p.cursor = 0
		}
	}
	if n := len(p.matches()); n > 0 {
		p.cursor = (p.cursor + n) % n
	} else {
		p.cursor = 0
	}
	return "", false
}

// view draws the palette for a screen of width by height.
func (p *palette) view(th *theme, width, height int) string {
	w := min(width-4, 58)
	inner := w - 4
	if inner < 16 || height < 8 {
		return ""
	}
	var lines []string
	query := p.query
	if query == "" {
		query = th.faintS.Render("type to filter")
	} else {
		query = ansi.Truncate(clean(query), inner-3, "…")
	}
	lines = append(lines, th.promptS.Render("❯")+" "+query, "")
	found := p.matches()
	room := max(min(height-8, 10), 1)
	start := 0
	if p.cursor >= room {
		start = p.cursor - room + 1
	}
	for i := start; i < len(found) && i < start+room; i++ {
		it := found[i]
		hint := th.faintS.Render(it.hint)
		title := ansi.Truncate(it.title, max(inner-lipgloss.Width(it.hint)-4, 4), "…")
		gap := strings.Repeat(" ", max(inner-2-lipgloss.Width(title)-lipgloss.Width(it.hint), 1))
		if i == p.cursor {
			lines = append(lines, lipgloss.NewStyle().Foreground(th.sky[3]).Render("▎")+" "+th.strong.Render(title)+gap+hint)
		} else {
			lines = append(lines, "  "+title+gap+hint)
		}
	}
	if len(found) == 0 {
		lines = append(lines, th.mutedS.Render("  nothing fits"))
	}
	lines = append(lines, "", th.keyHints(inner, [2]string{"↑↓", "choose"}, [2]string{"Enter", "run"}, [2]string{"Esc", "close"}))
	return th.pane(paneInput, cmp.Or(p.title, "Commands"), strings.Join(lines, "\n"), w, nil)
}

// overlay puts box in the middle of screen, which is width by height.
func overlay(screen, box string, width, height int) string {
	if box == "" {
		return screen
	}
	x := max((width-lipgloss.Width(box))/2, 0)
	y := max((height-lipgloss.Height(box))/3, 0)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(screen),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	).Render()
}
