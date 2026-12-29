package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	hunkAddedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	hunkRemovedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

// renderHunk shows one hunk for a decision. Control characters in the text are
// removed, so a file cannot disguise what is being approved.
func renderHunk(h hunks.Hunk, n, total int) string {
	var b strings.Builder
	b.WriteString(toolLineStyle.Render(fmt.Sprintf("Change %d of %d  %s", n, total, h.Header())))
	var added, removed []string
	for _, l := range h.Lines {
		text := strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, ansi.Strip(strings.ReplaceAll(l.Text, "\t", "    ")))
		b.WriteString("\n")
		switch l.Op {
		case '+':
			added = append(added, l.Text)
			b.WriteString(hunkAddedStyle.Render("+ " + text))
		case '-':
			removed = append(removed, l.Text)
			b.WriteString(hunkRemovedStyle.Render("- " + text))
		default:
			b.WriteString("  " + text)
		}
	}
	if strings.Join(added, "\n") == strings.Join(removed, "\n") {
		b.WriteString("\n(only the line endings change)")
	}
	return b.String()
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
			_, _ = fmt.Fprintln(out, detail)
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
		for i := c.next(); i >= 0; i = c.next() {
			_, _ = fmt.Fprintln(out, "\n"+renderHunk(hs[i], i+1, len(hs)))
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
