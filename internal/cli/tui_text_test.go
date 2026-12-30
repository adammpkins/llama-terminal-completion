package cli

import (
	"strings"
	"testing"
)

func TestProse(t *testing.T) {
	for in, want := range map[string]string{
		"5\u202fMB\u00a0big":          "5 MB big",
		"zero\u200bwidth\u2060\ufeff": "zerowidth",
		"soft\u00adhyphen":            "softhyphen",
		"root\u2011folder":            "root\u2011folder",
		"👨\u200d👩 ❤\ufe0f\u200d🔥":     "👨\u200d👩 ❤\ufe0f\u200d🔥",
		"a\u200db":                    "ab",
		"lost \ufffd character":       "lost  character",
		"\x1b[31mred":                 `\x1b[31mred`,
		"right\u202eleft":             `right\u202eleft`,
	} {
		if got := prose(in); got != want {
			t.Errorf("prose(%q) = %q, want %q", in, got, want)
		}
	}
}

// An approval still shows what a command really holds.
func TestApprovalShowsSpecialSpaces(t *testing.T) {
	m := newTestTUIModel()
	next, _ := m.Update(agentConfirmMsg{action: "run_command", detail: "rm\u00a0x"})
	if got := stripped(next.(agentChatModel).footerView()); !strings.Contains(got, `rm\u00a0x`) {
		t.Errorf("the approval hides a special space:\n%s", got)
	}
}

func TestAnswerKeepsUnknownTags(t *testing.T) {
	for in, want := range map[string]string{
		"open <file> now":                "open <file> now",
		"## About <project-root>":        "About <project-root>",
		`C:\Users\me <x>`:                `C:\Users\me <x>`,
		"type `cat <file>` or <b>go</b>": "or go",
		"use the <div class=\"a\"> tag":  `use the <div class="a"> tag`,
		"<think>\nhm\n</think>":          "</think>",
		"one<br>two":                     "two",
		"| a |\n|---|\n| <name> |":       "<name>",
		"see <https://example.com/x>":    "https://example.com/x",
		"1 < 2 and 3 > 2":                "1 < 2 and 3 > 2",
	} {
		got := stripped(drawAnswer(defaultTheme, in, 76, false))
		if !strings.Contains(got, want) {
			t.Errorf("%q shows as %q, want %q in it", in, got, want)
		}
		if strings.Contains(got, `\<`) || strings.Contains(got, "<br") || strings.Contains(got, "<b>") {
			t.Errorf("%q shows as %q", in, got)
		}
	}
	code := "```html\n<div>\n  <x/>\n</div>\n```"
	if showTags(code) != code {
		t.Errorf("a code block changed: %q", showTags(code))
	}
}
