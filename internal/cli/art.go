package cli

import (
	_ "embed"
	"strings"

	"charm.land/lipgloss/v2"
)

// The llama and the name from the first release, unchanged.
//
//go:embed art.txt
var artText string

// artLines returns the llama above the name, and the name alone.
func artLines() (all, name []string) {
	text := strings.TrimRight(strings.ReplaceAll(artText, "\r\n", "\n"), "\n")
	_, nameText, _ := strings.Cut(text, "\n\n")
	return strings.Split(text, "\n"), strings.Split(nameText, "\n")
}

func artNameLines() []string {
	_, name := artLines()
	return name
}

// welcomeArt fills an empty chat of width by height: the llama above the name,
// only the name when the llama is too tall, or "" when that does not fit
// either.
func welcomeArt(width, height int) string {
	return drawWelcomeArt(defaultTheme, width, height, 1)
}

// drawWelcomeArt is welcomeArt in the colours of a theme. progress below 1
// draws a moment of the welcome: the picture comes up from the top like
// first light, and what the light has not reached yet is left out.
func drawWelcomeArt(th *theme, width, height int, progress float64) string {
	lines, name := artLines()
	if height < len(lines) {
		lines = name
	}
	return drawArt(th, lines, width, progress, height)
}

// drawArt colours lines from top to bottom like the evening sky in the logo:
// periwinkle, violet, orchid, pink, coral. It returns "" when they do not fit.
func drawArt(th *theme, lines []string, width int, progress float64, height int) string {
	w := 0
	for _, l := range lines {
		w = max(w, lipgloss.Width(l))
	}
	// The name is the widest line of the whole picture; a window too narrow
	// for it gets nothing, also not the llama alone.
	all, _ := artLines()
	for _, l := range all {
		w = max(w, lipgloss.Width(l))
	}
	if width < w || height < len(lines) {
		return ""
	}
	left := strings.Repeat(" ", (width-w)/2)
	ramp := th.skyRamp(len(lines))
	front := progress * float64(len(lines)+4)
	out := make([]string, len(lines))
	for i, line := range lines {
		switch d := front - float64(i); {
		case progress >= 1 || d >= 4 || !th.fullColor():
			out[i] = left + lipgloss.NewStyle().Foreground(ramp[i]).Render(line)
		case d > 0:
			out[i] = left + lipgloss.NewStyle().Foreground(mix(th.edge, ramp[i], d/4)).Render(line)
		}
	}
	return strings.Repeat("\n", (height-len(lines))/2) + strings.Join(out, "\n")
}
