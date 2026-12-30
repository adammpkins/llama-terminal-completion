package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
)

func threeHunks(t *testing.T) []hunks.Hunk {
	t.Helper()
	gap := strings.Repeat("same\n", 10)
	hs := hunks.Diff("a\n"+gap+"b\n"+gap+"c\n", "A\n"+gap+"B\n"+gap+"C\n", 3)
	if len(hs) != 3 {
		t.Fatalf("%d hunks", len(hs))
	}
	return hs
}

func TestReviewPlainAnswers(t *testing.T) {
	setupTestConfig("http://localhost:0")
	cfg.ConfirmCommands = true
	hs := threeHunks(t)
	for input, want := range map[string][]bool{
		"y\n":               {true, true, true},
		"n\n":               nil,
		"":                  nil,
		"r\ny\nn\ny\n":      {true, false, true},
		"r\nn\na\n":         {false, true, true},
		"r\ny\nq\n":         {false, false, false},
		"r\nwhat\ny\nn\nn":  {true, false, false},
		"r\ny\n":            nil,
		"review\nn\nn\nn\n": {false, false, false},
	} {
		var out bytes.Buffer
		_, review := plainApproval(bufio.NewReader(strings.NewReader(input)), &out)
		got, err := review("edit_file", "f", hs)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %v, want %v", input, got, err, want)
		}
	}
}

func TestReviewIsOffWithoutQuestions(t *testing.T) {
	setupTestConfig("http://localhost:0")
	cfg.ConfirmCommands = false
	if c, r := plainApproval(nil, nil); c != nil || r != nil {
		t.Error("asks although confirm_commands is false")
	}
}

func TestReviewInOneShotAgent(t *testing.T) {
	gap := strings.Repeat("same\n", 10)
	args, _ := json.Marshal(map[string]string{"path": "f.txt", "content": "A\n" + gap + "B\n"})
	bodies, _ := agentSandbox(t, toolCall("write_file", string(args)), answer("done"))
	cfg.ConfirmCommands = true
	agentYes = false
	put(t, "f.txt", "a\n"+gap+"b\n")
	stdinForConfirm = strings.NewReader("r\nn\ny\n")
	t.Cleanup(func() { stdinForConfirm = nil })
	if err := runAgent(agentCmd, []string{"upper case"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile("f.txt")
	if string(data) != "a\n"+gap+"B\n" {
		t.Errorf("file = %q", data)
	}
	if !strings.Contains((*bodies)[1], "1 of 2 hunks were written") {
		t.Error("the model is not told what was refused")
	}
}

func TestReviewHunkCannotHideText(t *testing.T) {
	out := renderHunk(defaultTheme, hunks.Diff("a\n", "evil\x1b[8m\r\bcode\n", 3)[0], 1, 1, 80)
	if strings.ContainsAny(out, "\r\b") || strings.Contains(out, "\x1b[8m") || !strings.Contains(out, `evil\x1b[8m\r\bcode`) {
		t.Errorf("%q", out)
	}
	if out := renderHunk(defaultTheme, hunks.Diff("a\n", "a\r\n", 3)[0], 1, 1, 80); !strings.Contains(out, "only the line endings change") {
		t.Errorf("%q", out)
	}
}

func TestReviewInTheTUI(t *testing.T) {
	for keys, want := range map[string][]bool{
		"y":    {true, true, true},
		"n":    {false, false, false},
		"rynx": nil, // x means nothing, the last question stays open
		"ryny": {true, false, true},
		"rna":  {false, true, true},
		"ryq":  {false, false, false},
	} {
		m := newTestTUIModel()
		mi, _ := m.Update(tea.WindowSizeMsg{Width: 50, Height: 24})
		reply := make(chan []bool, 1)
		mi, _ = mi.Update(agentReviewMsg{action: "edit_file", detail: "f.txt", hunks: threeHunks(t), reply: reply})
		if v := screenText(mi); !strings.Contains(v, "review each") {
			t.Errorf("review is not offered:\n%s", v)
		}
		for _, k := range keys {
			mi, _ = mi.Update(tea.KeyPressMsg{Code: k, Text: string(k)})
			if v := screenText(mi); lipgloss.Width(v) > 50 || lipgloss.Height(v) > 24 {
				t.Errorf("%s: the screen is %dx%d", keys, lipgloss.Width(v), lipgloss.Height(v))
			}
		}
		m = mi.(agentChatModel)
		if want == nil {
			if !m.reviewing || len(reply) != 0 || !strings.Contains(screenText(m), "Keep change 3 of 3") {
				t.Errorf("%s: the review ended early:\n%s", keys, screenText(m))
			}
			continue
		}
		if m.awaitConfirm || m.reviewing || m.change != nil {
			t.Errorf("%s: still asking", keys)
		}
		select {
		case got := <-reply:
			if !slices.Equal(got, want) {
				t.Errorf("%s: %v, want %v", keys, got, want)
			}
		default:
			t.Errorf("%s: no answer", keys)
		}
	}
}
