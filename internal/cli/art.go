package cli

import (
	_ "embed"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The llama and the name from the first release, unchanged.
//
//go:embed art.txt
var artText string

// artColors run from top to bottom like the evening sky in the logo:
// periwinkle, violet, orchid, pink, coral.
var artColors = []lipgloss.AdaptiveColor{
	{Light: "#5b3fc4", Dark: "#9573fd"},
	{Light: "#7a35bd", Dark: "#b273f8"},
	{Light: "#a02fa1", Dark: "#de76df"},
	{Light: "#b02a86", Dark: "#f67acb"},
	{Light: "#bd2b6e", Dark: "#fe80bd"},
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
