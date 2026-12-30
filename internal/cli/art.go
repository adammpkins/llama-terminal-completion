package cli

import (
	_ "embed"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/compat"
)

// The llama and the name from the first release, unchanged.
//
//go:embed art.txt
var artText string

// artColors run from top to bottom like the evening sky in the logo:
// periwinkle, violet, orchid, pink, coral.
var artColors = []compat.AdaptiveColor{
	{Light: lipgloss.Color("#5b3fc4"), Dark: lipgloss.Color("#9573fd")},
	{Light: lipgloss.Color("#7a35bd"), Dark: lipgloss.Color("#b273f8")},
	{Light: lipgloss.Color("#a02fa1"), Dark: lipgloss.Color("#de76df")},
	{Light: lipgloss.Color("#b02a86"), Dark: lipgloss.Color("#f67acb")},
	{Light: lipgloss.Color("#bd2b6e"), Dark: lipgloss.Color("#fe80bd")},
}

// welcomeArt fills an empty chat of width by height: the llama above the name,
// only the name when the llama is too tall, or "" when that does not fit
// either.
func welcomeArt(width, height int) string {
	text := strings.TrimRight(strings.ReplaceAll(artText, "\r\n", "\n"), "\n")
	lines := strings.Split(text, "\n")
	if height < len(lines) {
		_, name, _ := strings.Cut(text, "\n\n")
		lines = strings.Split(name, "\n")
	}
	if width < lipgloss.Width(text) || height < len(lines) {
		return ""
	}
	left := strings.Repeat(" ", (width-lipgloss.Width(text))/2)
	for i, line := range lines {
		style := lipgloss.NewStyle().Foreground(artColors[i*len(artColors)/len(lines)])
		lines[i] = left + style.Render(line)
	}
	return strings.Repeat("\n", (height-len(lines))/2) + strings.Join(lines, "\n")
}
