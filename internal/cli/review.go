package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// renderHunk shows one hunk for a decision, for width cells (0: lines are
// left as long as they are). Control characters in the text are shown as
// codes, so a file cannot disguise what is being approved.
func renderHunk(th *theme, h hunks.Hunk, n, total, width int) string {
	var b strings.Builder
	b.WriteString(th.strong.Render(fmt.Sprintf("Change %d of %d", n, total)) + "  " + th.hunkHead.Render(h.Header()))
	var after, before []string
	row := func(style lipgloss.Style, sign, text string) {
		parts := []string{text}
		if width > 4 {
			parts = strings.Split(ansi.Wrap(text, width-2, ""), "\n")
		}
		for i, p := range parts {
			lead := sign + " "
			if i > 0 {
				lead = "  "
			}
			line := lead + p
			if width > 4 && sign != " " {
				// The tint runs to the edge, so a change reads as a band.
				line += strings.Repeat(" ", max(width-ansi.StringWidth(line), 0))
			}
			b.WriteString("\n" + style.Render(line))
		}
	}
	for _, l := range h.Lines {
		text := shellrun.Visible(strings.ReplaceAll(strings.TrimSuffix(l.Text, "\r"), "\t", "    "))
		switch l.Op {
		case '+':
			after = append(after, l.Text)
			row(th.added, "+", text)
		case '-':
			before = append(before, l.Text)
			row(th.removed, "-", text)
		default:
			after, before = append(after, l.Text), append(before, l.Text)
			row(lipgloss.NewStyle(), " ", text)
		}
	}
	if strings.Join(after, "\n") == strings.Join(before, "\n") { // not so for a line that moved
		b.WriteString("\n" + th.mutedS.Render("(only the line endings change)"))
	}
	return b.String()
}

// plainTheme is the theme of the line-based frontends: the terminal's own 16
// colours at most, and none when out is not a terminal.
func plainTheme(out io.Writer) *theme {
	return newTheme(true, min(colorprofile.Detect(out, os.Environ()), colorprofile.ANSI))
}

// hunkChoice collects the answers to the hunks of one change.
type hunkChoice struct {
	hs     []hunks.Hunk
	accept []bool
}

// next returns the index of the hunk to ask about, or -1 when all are decided.
func (c *hunkChoice) next() int {
	if len(c.accept) < len(c.hs) {
		return len(c.accept)
	}
	return -1
}

// answer takes y, n, a (this and all the rest) or q (none at all, also not the
// ones kept before). It reports whether the answer was one of these.
func (c *hunkChoice) answer(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "y", "yes":
		c.accept = append(c.accept, true)
	case "n", "no":
		c.accept = append(c.accept, false)
	case "a", "all":
		for len(c.accept) < len(c.hs) {
			c.accept = append(c.accept, true)
		}
	case "q", "quit":
		c.accept = make([]bool, len(c.hs))
	default:
		return false
	}
	return true
}

// plainApproval returns the approval questions of the line-based frontends.
// Both are nil when the user wants no questions. They read from the caller's
// reader, so no input is lost in a second buffer.
func plainApproval(in *bufio.Reader, out io.Writer) (agent.ConfirmFunc, agent.ReviewFunc) {
	if agentYes || !cfg.ConfirmCommands {
		return nil, nil
	}
	ask := func(prompt string) (string, error) {
		_, _ = fmt.Fprint(out, prompt)
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if err != nil && line == "" {
			return "", io.EOF
		}
		return strings.ToLower(strings.TrimSpace(line)), nil
	}
	show := func(action, detail string) {
		_, _ = fmt.Fprintln(out)
		printInfo(fmt.Sprintf("%s\n", action))
		if detail != "" {
			_, _ = fmt.Fprintln(out, shellrun.Visible(detail))
		}
		if action == "run_command" && shellrun.IsDangerous(detail) {
			printWarning("⚠️  This command may be dangerous!")
		}
	}
	confirm := func(action, detail string) (bool, error) {
		show(action, detail)
		s, err := ask("Proceed? [y/N]: ")
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return s == "y" || s == "yes", err
	}
	review := func(action, detail string, hs []hunks.Hunk) ([]bool, error) {
		show(action, detail)
		c := &hunkChoice{hs: hs}
		s, err := ask("Proceed? [y/N/r = review each change]: ")
		switch {
		case errors.Is(err, io.EOF):
			return nil, nil
		case err != nil:
			return nil, err
		case s == "y" || s == "yes":
			c.answer("a")
			return c.accept, nil
		case s != "r" && s != "review":
			return nil, nil
		}
		th := plainTheme(out)
		for i := c.next(); i >= 0; i = c.next() {
			text := renderHunk(th, hs[i], i+1, len(hs), 0)
			if th.profile <= colorprofile.NoTTY {
				text = ansi.Strip(text) // a file or a pipe gets no styling at all
			}
			_, _ = fmt.Fprintln(out, "\n"+text)
			for {
				s, err := ask("Keep this change? [y/n/a = all the rest/q = none]: ")
				if errors.Is(err, io.EOF) {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				if c.answer(s) {
					break
				}
			}
		}
		return c.accept, nil
	}
	return confirm, review
}
