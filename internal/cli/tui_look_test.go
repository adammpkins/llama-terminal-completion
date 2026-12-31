package cli

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const sampleAnswer = "## Title\n\nSome `code` and **bold**.\n\n```go\nfunc a() int { return 1 }\n```\n"

// Every theme draws an answer with a code block: the highlighter refuses
// colours it does not know, and then the whole answer would be lost.
func TestThemesDrawMarkdown(t *testing.T) {
	for _, dark := range []bool{true, false} {
		for _, p := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ANSI256, colorprofile.ANSI, colorprofile.ASCII, colorprofile.NoTTY} {
			th := newTheme(dark, p)
			got := ansi.Strip(th.markdown(sampleAnswer, 60))
			for _, want := range []string{"Title", "func a() int { return 1 }", "bold"} {
				if !strings.Contains(got, want) {
					t.Errorf("dark=%v %v: %q is missing in\n%s", dark, p, want, got)
				}
			}
			if strings.Contains(got, "```") || strings.Contains(got, "**") {
				t.Errorf("dark=%v %v: markdown was not rendered:\n%s", dark, p, got)
			}
		}
	}
}

// Without colours (NO_COLOR, or a terminal without them) nothing on the
// screen sets one; weight still tells things apart.
func TestThemeWithoutColours(t *testing.T) {
	th := newTheme(true, colorprofile.ASCII)
	entries := []*entry{
		{kind: entryUser, text: "hello"},
		{kind: entryTool, tool: "run_command", args: "go test", state: toolFailed, note: "exit 1"},
		{kind: entryAnswer, text: sampleAnswer},
		{kind: entryFailure, text: "it failed"},
	}
	body, _ := drawTranscript(th, entries, 70)
	screen := body + th.pane(paneDanger, "Dangerous command", "rm -rf /", 70, nil) +
		th.horizon(70, "─", th.sky[0], th.sky[1]) + th.meter(1, 3, 6) + th.travellingLight(40, time.Second, true) +
		drawWelcomeArt(th, 100, 30, 0.5) + renderHunk(th, hunks.Diff("a\nb\n", "a\nc\n", 3)[0], 1, 1, 70)
	for _, seq := range []string{"\x1b[3", "\x1b[4", "\x1b[9", "\x1b[10", "38;", "48;"} {
		if strings.Contains(screen, seq) {
			t.Errorf("a colour (%q) is set without colours:\n%q", seq, screen)
		}
	}
	if !strings.Contains(screen, "\x1b[1m") {
		t.Error("nothing is bold: weight should still carry the structure")
	}
}

// The 16-colour themes only name the terminal's own colours.
func TestThemeSixteenColours(t *testing.T) {
	for _, dark := range []bool{true, false} {
		th := newTheme(dark, colorprofile.ANSI)
		body, _ := drawTranscript(th, []*entry{
			{kind: entryUser, text: "hello"},
			{kind: entryTool, tool: "grep", args: "x", state: toolDone},
			{kind: entryAnswer, text: sampleAnswer},
		}, 70)
		body += th.pane(paneAsk, "Approval needed", "x", 70, nil) + th.horizon(70, "─", th.sky[0], th.sky[1])
		if strings.Contains(body, "38;2;") || strings.Contains(body, "48;2;") || strings.Contains(body, "38;5;") || strings.Contains(body, "48;5;") {
			t.Errorf("dark=%v: more than the 16 colours are used:\n%q", dark, body)
		}
	}
}

func TestThemeFollowsTheTerminal(t *testing.T) {
	u := tuiShared{themePref: "auto", dark: true, profile: colorprofile.TrueColor}
	if !u.terminalSaid(tea.BackgroundColorMsg{Color: color.White}) || u.theme().dark {
		t.Error("a white background should give the light theme")
	}
	if !u.terminalSaid(tea.ColorProfileMsg{Profile: colorprofile.ANSI}) || u.theme().profile != colorprofile.ANSI || !u.images.fewColors {
		t.Error("the colour profile of the terminal should be taken over")
	}
	fixed := tuiShared{themePref: "dark", dark: true, profile: colorprofile.TrueColor}
	if fixed.terminalSaid(tea.BackgroundColorMsg{Color: color.White}) || !fixed.theme().dark {
		t.Error("ui.theme: dark must not follow the terminal")
	}
}

// What a model, a tool or a server writes can never reach the terminal as an
// escape sequence: no forged picture, prompt, colour or cleared screen.
func TestTUIShowsNoEscapeSequencesOfTheModel(t *testing.T) {
	evil := []string{
		"\x1b[2J\x1b[H",                   // clear the screen
		"\x1b]0;owned\a",                  // window title
		"\x1b_Gf=100,a=T;AAAA\x1b\\",      // a picture
		"\x1b]1337;File=inline=1:AAAA\a",  // a picture, the other way
		"\x1bPq#0;2;0;0;0#0~~\x1b\\",      // a picture, the third way
		"\x1b[31mred\x1b[0m",              // a colour
		"\U0010EEEE",                      // the placeholder of a picture
		"\u202Egnp.exe",                   // text direction
		"\x9b2J",                          // the one-byte form
		"line\rApproval needed: y = safe", // overwriting a line
	}
	all := strings.Join(evil, " ")
	m := newTestTUIModel()
	send := func(msg tea.Msg) {
		next, _ := m.Update(msg)
		m = next.(agentChatModel)
	}
	send(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty, CellWidth: 10, CellHeight: 20})
	send(agentEventMsg{ev: agent.Event{Kind: agent.EventToolRequested, Tool: "read" + all, Args: all, RawArgs: []byte(`{"path":"x"}`)}})
	send(agentEventMsg{ev: agent.Event{Kind: agent.EventToolResult, Tool: "read" + all, Args: all, Err: errors.New(all)}})
	send(agentEventMsg{ev: agent.Event{Kind: agent.EventToken, Token: "answer " + all + "\n\n```\n" + all + "\n```\n"}})
	check := func(when string) {
		t.Helper()
		v := m.View()
		for _, text := range []string{v.Content, v.WindowTitle} {
			for _, bad := range []string{"\x1b[2J", "\x1b]0;owned", "\x1b_G", "\x1b]1337", "\x1bP", "\x1b[31mred", "\U0010EEEE", "\u202E", "\x9b", "\r"} {
				if strings.Contains(text, bad) {
					t.Errorf("%s: %q reached the screen", when, bad)
				}
			}
		}
		if len(v.Images) != 0 {
			t.Errorf("%s: text made %d pictures", when, len(v.Images))
		}
	}
	check("while streaming")
	send(agentEventMsg{ev: agent.Event{Kind: agent.EventError, Err: errors.New(all)}})
	send(agentEventMsg{ev: agent.Event{Kind: agent.EventDone}})
	check("after the answer")
	if !strings.Contains(screenText(m), `\x1b`) {
		t.Error("the sequences should be shown as codes, not dropped silently")
	}
	send(agentConfirmMsg{action: "run_command", detail: "echo " + all})
	check("in the approval")
}

func TestAFailureShowsItsReason(t *testing.T) {
	m := newTestTUIModel()
	m.handleEvent(agent.Event{Kind: agent.EventError, Code: string(agent.FailureTruncatedContext), Err: &agent.FailureError{Code: agent.FailureTruncatedContext, Msg: "the answer hit the output limit"}})
	if got := m.entries[len(m.entries)-1].text; got != "failure [truncated_context]: the answer hit the output limit" {
		t.Errorf("shows %q", got)
	}
}

func TestToolLinesShowTheirState(t *testing.T) {
	for state, want := range map[toolState]string{toolRunning: "○", toolDone: "●", toolDeclined: "⊘", toolFailed: "✗"} {
		e := &entry{kind: entryTool, tool: "edit_file", args: "a.go", state: state}
		got := ansi.Strip(e.draw(defaultTheme, 60))
		if !strings.HasPrefix(got, want+" edit_file") || !strings.Contains(got, "a.go") {
			t.Errorf("state %d draws %q, want it to start with %q", state, got, want+" edit_file")
		}
	}
	declined := &entry{kind: entryTool, tool: "edit_file", state: toolDeclined}
	if got := ansi.Strip(declined.draw(defaultTheme, 60)); !strings.Contains(got, "declined") {
		t.Errorf("a declined call must say so in words, got %q", got)
	}
}

func TestToolArgsPutTheMainOneFirst(t *testing.T) {
	got := toolArgs([]byte(`{"old":"a","path":"internal/x.go","new":"b"}`), "summary")
	if !strings.HasPrefix(got, "internal/x.go") || !strings.Contains(got, "new=b") {
		t.Errorf("toolArgs = %q", got)
	}
	if got := toolArgs([]byte(`not json`), "summary"); got != "summary" {
		t.Errorf("toolArgs without JSON = %q, want the summary", got)
	}
}

// A long command is shown in full, wrapped, and a wrapped piece that begins
// with a minus is not coloured as a removed line.
func TestApprovalShowsTheWholeCommand(t *testing.T) {
	cmd := "rm -rf / --no-preserve-root && git push --force origin main"
	for _, width := range []int{50, 80, 110} {
		m := newTestTUIModel()
		next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m = next.(agentChatModel)
		next, _ = m.Update(agentConfirmMsg{action: "run_command", detail: cmd})
		m = next.(agentChatModel)
		flat := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "\n", " ").Replace(screenText(m))), " ")
		for _, want := range []string{cmd, "Dangerous command", "this command can destroy data", "y = approve", "n = decline"} {
			if !strings.Contains(flat, want) {
				t.Errorf("width %d: %q is missing in\n%s", width, want, screenText(m))
			}
		}
	}
	if got := drawDiffText(defaultTheme, "git push origin main --force-with-lease --tags", 30, false); got != ansi.Strip(got) {
		t.Errorf("a command got diff colours: %q", got)
	}
	if got := drawDiffText(defaultTheme, "-old\n+new", 30, true); got == ansi.Strip(got) {
		t.Error("a diff lost its colours")
	}
}

func TestFlowBreaksBetweenParts(t *testing.T) {
	got := flow([]string{"one two", "three four", "five"}, " · ", 14)
	if got != "one two\nthree four\nfive" {
		t.Errorf("flow = %q", got)
	}
	if got := flow([]string{"a", "b"}, " · ", 14); got != "a · b" {
		t.Errorf("flow = %q", got)
	}
}

// --- motion ---

func TestMotionSetting(t *testing.T) {
	old := systemReducedMotionFunc
	t.Cleanup(func() { systemReducedMotionFunc = old })
	t.Setenv("TERM", "xterm-256color")

	systemReducedMotionFunc = func() bool { return true }
	if motionEnabled("auto") || motionEnabled("") {
		t.Error("auto must follow a system that asks for reduced motion")
	}
	if !motionEnabled("on") {
		t.Error("on is the user's word against the system's")
	}
	systemReducedMotionFunc = func() bool { return false }
	if !motionEnabled("auto") {
		t.Error("auto moves when the system does not object")
	}
	if motionEnabled("off") || motionEnabled("OFF ") || motionEnabled("reduced") {
		t.Error("off is off")
	}
	t.Setenv("TERM", "dumb")
	if motionEnabled("auto") {
		t.Error("a dumb terminal gets no motion")
	}
}

func TestRevealNeverSplitsACharacter(t *testing.T) {
	text := strings.Repeat("añ→🦙", 12)
	shown, steps := 0, 0
	for shown < len(text) {
		next := revealTo(text, shown)
		if next <= shown {
			t.Fatalf("reveal stands still at %d", shown)
		}
		shown = next
		if shown < len(text) && text[shown]&0xC0 == 0x80 {
			t.Fatalf("reveal stopped inside a character at %d", shown)
		}
		steps++
	}
	if steps > 40 {
		t.Errorf("%d frames for %d bytes: the reveal falls behind", steps, len(text))
	}
}

// Frames run while there is something to show and end by themselves: an idle
// chat costs no timer at all.
func TestFramesStopWhenNothingMoves(t *testing.T) {
	u := tuiShared{motion: true}
	if u.startFrames() == nil || !u.ticking {
		t.Fatal("frames should start")
	}
	if u.startFrames() != nil {
		t.Error("a second start would double the frames")
	}
	if u.frame(frameMsg(time.Now()), true) == nil {
		t.Error("a busy screen needs the next frame")
	}
	if u.frame(frameMsg(time.Now()), false) != nil || u.ticking {
		t.Error("an idle screen must end the frames")
	}

	welcome := tuiShared{motion: true, welcome: time.Now(), ticking: true}
	if welcome.frame(frameMsg(time.Now()), false) == nil {
		t.Error("the welcome moment needs its frames")
	}
	if welcome.frame(frameMsg(time.Now().Add(2*welcomeTakes)), false) != nil || welcome.ticking {
		t.Error("the welcome moment must end")
	}

	still := tuiShared{}
	if still.frameInterval() != paintEvery {
		t.Error("without motion the screen is only repainted now and then")
	}
}

func TestTUIIsStillAfterATurn(t *testing.T) {
	m := newTestTUIModel()
	m.ui.motion = true
	m.running = true
	m.ui.startFrames()
	next, cmd := m.Update(frameMsg(time.Now()))
	m = next.(agentChatModel)
	if cmd == nil {
		t.Fatal("a running turn needs frames")
	}
	next, _ = m.Update(agentEventMsg{ev: agent.Event{Kind: agent.EventToken, Token: "done"}})
	m = next.(agentChatModel)
	next, _ = m.Update(agentTurnDoneMsg{final: "done"})
	m = next.(agentChatModel)
	for i := 0; i < 50 && m.ui.ticking; i++ {
		next, _ = m.Update(frameMsg(time.Now()))
		m = next.(agentChatModel)
	}
	if m.ui.ticking {
		t.Error("frames go on after the turn ended")
	}
	if !strings.Contains(m.transcriptText(), "done") {
		t.Errorf("the answer is not on the screen:\n%s", m.transcriptText())
	}
}

// --- the command palette ---

func keyPress(code rune, mod tea.KeyMod) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Mod: mod}
}

func typed(s string) tea.KeyPressMsg {
	r := []rune(s)
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

func TestPaletteFiltersAndRuns(t *testing.T) {
	p := &palette{items: []paletteItem{
		{title: "Plan first", hint: "/plan", run: "/plan"},
		{title: "Help: keys and commands", hint: "/help", run: "/help"},
		{title: "List the tools", hint: "/tools", run: "/tools"},
	}}
	if len(p.matches()) != 3 {
		t.Fatalf("an empty query shows everything, got %d", len(p.matches()))
	}
	for _, r := range "hel" {
		p.key(typed(string(r)))
	}
	if got := p.matches(); len(got) == 0 || got[0].run != "/help" {
		t.Fatalf("matches for hel = %+v", got)
	}
	if run, closed := p.key(keyPress(tea.KeyEnter, 0)); run != "/help" || !closed {
		t.Errorf("enter = %q, %v", run, closed)
	}
	p.query = "zzz"
	if run, closed := p.key(keyPress(tea.KeyEnter, 0)); run != "" || !closed {
		t.Errorf("enter without a match = %q, %v", run, closed)
	}
	if _, closed := p.key(keyPress(tea.KeyEscape, 0)); !closed {
		t.Error("esc closes")
	}
	p.query = ""
	p.key(keyPress(tea.KeyUp, 0))
	if p.cursor != 2 {
		t.Errorf("up from the first goes to the last, cursor = %d", p.cursor)
	}
	box := ansi.Strip(p.view(defaultTheme, 80, 24))
	if !strings.Contains(box, "Commands") || !strings.Contains(box, "/tools") {
		t.Errorf("palette view:\n%s", box)
	}
	if got := overlay(strings.Repeat(strings.Repeat("x", 80)+"\n", 23)+strings.Repeat("x", 80), p.view(defaultTheme, 80, 24), 80, 24); strings.Count(got, "\n") != 23 {
		t.Errorf("the overlay changes the height of the screen: %d lines", strings.Count(got, "\n")+1)
	}
}

func TestTUIPaletteOpensRunsAndCloses(t *testing.T) {
	m := newTestTUIModel()
	press := func(k tea.KeyPressMsg) {
		next, _ := m.Update(k)
		m = next.(agentChatModel)
	}
	press(keyPress('k', tea.ModCtrl))
	if m.ui.palette == nil || !strings.Contains(screenText(m), "Commands") {
		t.Fatalf("ctrl+k should open the palette:\n%s", screenText(m))
	}
	for _, r := range "help" {
		press(typed(string(r)))
	}
	if m.textarea.Value() != "" {
		t.Errorf("typing in the palette reached the message: %q", m.textarea.Value())
	}
	press(keyPress(tea.KeyEnter, 0))
	if m.ui.palette != nil {
		t.Error("enter should close the palette")
	}
	if !strings.Contains(m.transcriptText(), "/plan") || !strings.Contains(m.transcriptText(), "Keys") {
		t.Errorf("the help was not shown:\n%s", m.transcriptText())
	}
	press(keyPress('k', tea.ModCtrl))
	press(keyPress(tea.KeyEscape, 0))
	if m.ui.palette != nil {
		t.Error("esc should close the palette")
	}
}

// While an approval waits, ctrl+k does nothing: it neither answers nor opens
// something over the question.
func TestTUIPaletteStaysOutOfApprovals(t *testing.T) {
	m := newTestTUIModel()
	next, _ := m.Update(agentConfirmMsg{action: "run_command", detail: "go test"})
	m = next.(agentChatModel)
	next, _ = m.Update(keyPress('k', tea.ModCtrl))
	m = next.(agentChatModel)
	if m.ui.palette != nil {
		t.Fatal("the palette opened over an approval")
	}
	if len(m.decision) != 0 || !m.awaitConfirm {
		t.Error("ctrl+k answered the question")
	}

	running := newTestTUIModel()
	running.running = true
	next, _ = running.Update(keyPress('k', tea.ModCtrl))
	if next.(agentChatModel).ui.palette != nil {
		t.Error("the palette opened during a turn")
	}
}

// Only y approves and only n and Esc decline; the question outlasts any other
// key.
func TestTUIApprovalIgnoresStrayKeys(t *testing.T) {
	for _, last := range []struct {
		key  tea.KeyPressMsg
		want bool
	}{
		{keyPress('y', 0), true},
		{keyPress('n', 0), false},
		{keyPress(tea.KeyEscape, 0), false},
	} {
		m := newTestTUIModel()
		next, _ := m.Update(agentConfirmMsg{action: "run_command", detail: "go test"})
		for _, stray := range []tea.KeyPressMsg{keyPress(tea.KeyEnter, 0), keyPress(tea.KeySpace, 0), keyPress('x', 0), keyPress('r', 0), keyPress(tea.KeyTab, 0)} {
			next, _ = next.Update(stray)
			if m = next.(agentChatModel); len(m.decision) != 0 || !m.awaitConfirm {
				t.Fatalf("%q answered the question", stray.String())
			}
		}
		next, _ = next.Update(last.key)
		if m = next.(agentChatModel); m.awaitConfirm || len(m.decision) != 1 {
			t.Fatalf("%q did not answer", last.key.String())
		}
		if got := <-m.decision; got != last.want {
			t.Errorf("%q = %v, want %v", last.key.String(), got, last.want)
		}
	}
}

// --- pictures ---

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestImageBoxKeepsTheShape(t *testing.T) {
	s := imageSupport{cellW: 10, cellH: 20}
	for _, c := range []struct{ w, h, maxCols, maxRows, cols, rows int }{
		{480, 270, 64, 18, 48, 14},   // fits: its own size
		{4000, 2000, 64, 18, 64, 16}, // too wide: the width decides
		{200, 4000, 64, 18, 2, 18},   // too tall: the height decides
		{5, 5, 64, 18, 1, 1},         // tiny
		{0, 10, 64, 18, 0, 0},
		{10, 10, 0, 18, 0, 0},
	} {
		cols, rows := s.box(c.w, c.h, c.maxCols, c.maxRows)
		if cols != c.cols || rows != c.rows {
			t.Errorf("box(%d×%d in %d×%d) = %d×%d, want %d×%d", c.w, c.h, c.maxCols, c.maxRows, cols, rows, c.cols, c.rows)
		}
	}
}

func TestImageSupportDecides(t *testing.T) {
	kitty := imageSupport{protocol: tea.ImageProtocolKitty, answerArrived: true}
	if !kitty.sharp() || !kitty.shows() {
		t.Error("kitty graphics show real pictures")
	}
	kitty.off = true
	if kitty.sharp() || kitty.shows() {
		t.Error("ui.images: off shows nothing")
	}
	blocks := imageSupport{protocol: tea.ImageProtocolHalfBlocks, answerArrived: true}
	if blocks.sharp() || !blocks.shows() {
		t.Error("half blocks are shown, but are not sharp")
	}
	blocks.fewColors = true
	if blocks.shows() {
		t.Error("half blocks in 16 colours are noise")
	}
	if (imageSupport{protocol: tea.ImageProtocolKitty}).shows() {
		t.Error("nothing is shown before the terminal answered")
	}
}

func TestImageReferences(t *testing.T) {
	got := imageReferences("look at @a.png and @docs/b.JPG, not @notes.md or @https://example.com/c.png; again @a.png (@d.webp)")
	want := []string{"a.png", "docs/b.JPG", "d.webp"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("imageReferences = %v, want %v", got, want)
	}
	many := imageReferences("@1.png @2.png @3.png @4.png @5.png @6.png")
	if len(many) != maxImagesPerTurn {
		t.Errorf("%d pictures in one turn, want at most %d", len(many), maxImagesPerTurn)
	}
	if got := imageReferences("mail me@x.png"); len(got) != 0 {
		t.Errorf("an @ inside a word is no reference: %v", got)
	}
}

func TestLoadImageFileKeepsItsLimits(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "ok.png")
	writePNG(t, ok, 40, 20)
	img, err := loadImageFile(ok)
	if err != nil || img.Bounds().Dx() != 40 {
		t.Fatalf("loadImageFile = %v, %v", img, err)
	}

	wide := filepath.Join(dir, "wide.png")
	writePNG(t, wide, 2600, 20)
	img, err = loadImageFile(wide)
	if err != nil || img.Bounds().Dx() != maxImageSide || img.Bounds().Dy() < 1 {
		t.Fatalf("a wide picture should be scaled to %d, got %v, %v", maxImageSide, img, err)
	}

	text := filepath.Join(dir, "text.png")
	if err := os.WriteFile(text, []byte("not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{text, dir, filepath.Join(dir, "missing.png")} {
		if _, err := loadImageFile(path); err == nil || len(err.Error()) > 60 {
			t.Errorf("loadImageFile(%s) = %v, want a short error", filepath.Base(path), err)
		}
	}

	// A header that promises more pixels than the limit is refused before
	// anything of that size is decoded.
	var huge bytes.Buffer
	huge.WriteString("\x89PNG\r\n\x1a\n")
	huge.Write([]byte{0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0x40, 0, 0, 0, 0x40, 0, 8, 6, 0, 0, 0, 0x56, 0x77, 0x5e, 0x9e})
	bomb := filepath.Join(dir, "bomb.png")
	if err := os.WriteFile(bomb, huge.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadImageFile(bomb); err == nil {
		t.Error("a picture of 16384 by 16384 was accepted")
	}
}

func TestPlaceImagesFollowsTheScroll(t *testing.T) {
	im := &shownImage{img: image.NewRGBA(image.Rect(0, 0, 10, 10))}
	spots := []imageSpot{{img: im, line: 5, col: 2, cols: 8, rows: 4}}
	got := placeImages(spots, 2, 3, 76, 10, 0)
	if len(got) != 1 || got[0].X != 4 || got[0].Y != 8 || got[0].Width != 8 || got[0].Height != 4 {
		t.Fatalf("placeImages = %+v", got)
	}
	if c := got[0].Clip; c == nil || *c != image.Rect(2, 3, 78, 13) {
		t.Errorf("the picture is not cut to the transcript: %v", got[0].Clip)
	}
	if got := placeImages(spots, 2, 3, 76, 10, 7); len(got) != 1 || got[0].Y != 1 {
		t.Errorf("half scrolled away: %+v", got)
	}
	if got := placeImages(spots, 2, 3, 76, 10, 9); len(got) != 0 {
		t.Errorf("scrolled away, but still placed: %+v", got)
	}
	if got := placeImages(spots, 2, 3, 76, 4, 0); len(got) != 0 {
		t.Errorf("below the window, but placed: %+v", got)
	}
	if got := placeImages([]imageSpot{{img: &shownImage{}, line: 1, rows: 3}}, 0, 0, 80, 20, 0); len(got) != 0 {
		t.Error("a picture that did not load was placed")
	}
}

// The mark greets on terminals with real pictures, the 2023 llama everywhere
// else; the palette and "off" take pictures away.
func TestWelcomeMarkOrLlama(t *testing.T) {
	big := func() agentChatModel {
		m := newTestTUIModel()
		next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 60})
		return next.(agentChatModel)
	}
	plain := big()
	if v := plain.View(); len(v.Images) != 0 || !strings.Contains(screenText(plain), llamaEar) {
		t.Errorf("before the terminal answers the llama is drawn in text, with no picture (%d)", len(v.Images))
	}

	m := big()
	next, _ := m.Update(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty, CellWidth: 9, CellHeight: 18})
	m = next.(agentChatModel)
	v := m.View()
	if len(v.Images) != 1 {
		t.Fatalf("a terminal with graphics shows the mark, got %d pictures", len(v.Images))
	}
	img := v.Images[0]
	if img.Width <= 0 || img.Height <= 0 || img.X < 0 || img.X+img.Width > 110 || img.Y < 0 || img.Y+img.Height > 60 {
		t.Errorf("the mark is outside the window: %+v", img)
	}
	if got := float64(img.Width*9) / float64(img.Height*18); got < 0.85 || got > 1.15 {
		t.Errorf("the mark is not round: %d×%d cells of 9×18", img.Width, img.Height)
	}

	next, _ = m.Update(keyPress('k', tea.ModCtrl))
	if v := next.(agentChatModel).View(); len(v.Images) != 0 {
		t.Error("a picture would cover the palette")
	}

	off := big()
	off.ui.images.off = true
	next, _ = off.Update(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty})
	if v := next.(agentChatModel).View(); len(v.Images) != 0 || !strings.Contains(screenText(next.(agentChatModel)), llamaEar) {
		t.Error("ui.images: off keeps the llama in text")
	}

	small := newTestTUIModel() // 80×24: no room for the mark
	next, _ = small.Update(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty})
	for _, im := range next.(agentChatModel).View().Images {
		if im.Y+im.Height > 24 || im.X+im.Width > 80 {
			t.Errorf("the mark leaves a small window: %+v", im)
		}
	}
}

// A picture the user names with @, and one the agent reads, appear in the
// transcript; resizing and scrolling move or drop the placement.
func TestTUIShowsReferencedPictures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	writePNG(t, path, 300, 200)

	m := newTestTUIModel()
	send := func(msg tea.Msg) tea.Cmd {
		next, cmd := m.Update(msg)
		m = next.(agentChatModel)
		return cmd
	}
	send(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty, CellWidth: 10, CellHeight: 20})
	cmd := m.showImage("shot.png", path)
	if cmd == nil {
		t.Fatal("showImage gave no command to load the picture")
	}
	m.refresh()
	if len(m.View().Images) != 0 {
		t.Error("a picture is placed before it is loaded")
	}
	if m.showImage("again", filepath.Join(dir, ".", "shot.png")) != nil {
		t.Error("the same picture is shown twice in one turn")
	}
	send(cmd())
	v := m.View()
	if len(v.Images) != 1 {
		t.Fatalf("%d pictures on the screen, want 1\n%s", len(v.Images), screenText(m))
	}
	if !strings.Contains(screenText(m), "shot.png") || !strings.Contains(screenText(m), "300×200") {
		t.Errorf("the caption is missing:\n%s", screenText(m))
	}
	first := v.Images[0]
	if first.Clip == nil || first.Width != 30 || first.Height != 10 {
		t.Errorf("placement = %+v, want 30×10 cells with a clip", first)
	}

	send(tea.WindowSizeMsg{Width: 30, Height: 24})
	if v := m.View(); len(v.Images) != 1 || v.Images[0].X+v.Images[0].Width > 30 {
		t.Errorf("after a resize the picture does not fit: %+v", v.Images)
	}

	// Push it out of sight.
	send(tea.WindowSizeMsg{Width: 80, Height: 24})
	for i := 0; i < 40; i++ {
		m.note("line")
	}
	m.refresh()
	m.viewport.GotoBottom()
	if v := m.View(); len(v.Images) != 0 {
		t.Errorf("a picture scrolled away is still placed: %+v", v.Images)
	}

	// The agent reads a picture.
	a := newTestTUIModel()
	next, _ := a.Update(tea.ImageSupportMsg{Protocol: tea.ImageProtocolKitty})
	a = next.(agentChatModel)
	raw := []byte(`{"path":` + strings.ReplaceAll(`"`+path+`"`, `\`, `\\`) + `}`)
	next, _ = a.Update(agentEventMsg{ev: agent.Event{Kind: agent.EventToolRequested, Tool: "read_file", RawArgs: raw}})
	a = next.(agentChatModel)
	next, cmd = a.Update(agentEventMsg{ev: agent.Event{Kind: agent.EventToolResult, Tool: "read_file", RawArgs: raw}})
	a = next.(agentChatModel)
	found := false
	for _, e := range a.entries {
		found = found || e.kind == entryImage
	}
	if !found || cmd == nil {
		t.Error("a picture the agent read is not shown")
	}
	next, _ = a.Update(agentEventMsg{ev: agent.Event{Kind: agent.EventToolResult, Tool: "read_file", RawArgs: raw, Declined: true}})
	n := 0
	for _, e := range next.(agentChatModel).entries {
		if e.kind == entryImage {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a declined read showed a picture (%d entries)", n)
	}
}

func TestPictureWithoutGraphicsIsNamedOnly(t *testing.T) {
	im := &shownImage{label: "a.png", img: image.NewRGBA(image.Rect(0, 0, 100, 100))}
	if got := im.draw(defaultTheme, 80); strings.Contains(got, "\n") || im.rows != 0 {
		t.Errorf("without an answer from the terminal a picture takes no room: %q", got)
	}
	im.sup = imageSupport{protocol: tea.ImageProtocolHalfBlocks, answerArrived: true, cellW: 10, cellH: 20}
	if got := im.draw(defaultTheme, 80); im.rows == 0 || strings.Count(got, "\n") != im.rows {
		t.Errorf("half blocks get their rows: %q (%d rows)", got, im.rows)
	}
	failed := &shownImage{label: "b.png", note: "too large to show"}
	if got := ansi.Strip(failed.draw(defaultTheme, 80)); !strings.Contains(got, "b.png") || !strings.Contains(got, "too large to show") {
		t.Errorf("a picture that cannot be shown says why: %q", got)
	}
}

// A picture named with @ is not pasted into the message as bytes.
func TestReferencedPictureIsNotInlinedAsText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	writePNG(t, path, 64, 64)
	content, label, err := resolveReference(path)
	if err != nil || label != path {
		t.Fatalf("resolveReference = %q, %q, %v", content, label, err)
	}
	if strings.Contains(content, "PNG") || len(content) > 120 || !strings.Contains(content, "picture") {
		t.Errorf("content = %q", content)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// runForOutput runs the agent chat as a real program that writes to a
// buffer, until its output holds want, and returns everything it wrote
// including what it sends on leaving.
func runForOutput(t *testing.T, protocol tea.ImageProtocol, want string) string {
	t.Helper()
	out := &lockedBuffer{}
	p := tea.NewProgram(newTestTUIModel(), tea.WithInput(nil), tea.WithOutput(out),
		tea.WithImageProtocol(protocol), tea.WithColorProfile(colorprofile.TrueColor),
		tea.WithWindowSize(100, 40), tea.WithoutSignals())
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), want) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	p.Quit()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the program ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		p.Kill()
		t.Fatal("the program did not end")
	}
	return out.String()
}

// On a terminal with the kitty graphics protocol (kitty, Ghostty) the mark is
// sent as a picture that answers nothing back, and is deleted on leaving.
func TestProgramSendsAndRemovesKittyPictures(t *testing.T) {
	out := runForOutput(t, tea.ImageProtocolKitty, "\x1b_G")
	first := strings.Index(out, "\x1b_G")
	if first < 0 {
		t.Fatal("no picture was sent")
	}
	head := out[first:min(first+80, len(out))]
	if !strings.Contains(head, "q=2") {
		t.Errorf("the picture asks the terminal to answer, which would end up as typed text: %q", head)
	}
	if !strings.Contains(head, "U=1") {
		t.Errorf("the picture is not placed with placeholders, so it would not scroll or work in tmux: %q", head)
	}
	last := strings.LastIndex(out, "\x1b_G")
	if tail := out[last:min(last+60, len(out))]; !strings.Contains(tail, "a=d") {
		t.Errorf("the last graphics command should delete the pictures, got %q", tail)
	}
}

func TestProgramSendsSixelWhereThatIsWhatThereIs(t *testing.T) {
	out := runForOutput(t, tea.ImageProtocolSixel, "\x1bP")
	if !strings.Contains(out, "\x1bP") || strings.Contains(out, "\x1b_G") {
		t.Error("a sixel terminal should get sixel and nothing of the kitty protocol")
	}
}

func TestProgramWithoutGraphicsSendsNone(t *testing.T) {
	out := runForOutput(t, tea.ImageProtocolHalfBlocks, "LlamaTerm")
	if strings.Contains(out, "\x1b_G") || strings.Contains(out, "\x1bP") || strings.Contains(out, "\x1b]1337") {
		t.Error("a terminal without graphics got a graphics sequence")
	}
}

// --- the plain chat ---

func newTestChatModel(t *testing.T) chatModel {
	t.Helper()
	old := cfg
	t.Cleanup(func() { cfg = old })
	cfg = &config.Config{Model: "test-model", BaseURL: "http://127.0.0.1:1/v1"}
	m := newChatModel(nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return next.(chatModel)
}

func TestChatStreamsTheAnswerToTheScreen(t *testing.T) {
	m := newTestChatModel(t)
	send := func(msg tea.Msg) {
		next, _ := m.Update(msg)
		m = next.(chatModel)
	}
	if cmd, quit := m.submit("say hello"); cmd == nil || quit {
		t.Fatal("a message should start a request")
	}
	m.updateViewport()
	send(chatTokenMsg("Hello "))
	send(chatTokenMsg("there \x1b[2J"))
	for i := 0; i < 20; i++ {
		send(frameMsg(time.Now()))
	}
	if got := screenText(m); !strings.Contains(got, "Hello there") {
		t.Errorf("the streamed text is not on the screen:\n%s", got)
	}
	if strings.Contains(m.View().Content, "\x1b[2J") {
		t.Error("an escape sequence of the model reached the screen")
	}
	send(responseMsg{content: "Hello there, **friend**."})
	if m.loading || m.stream != "" {
		t.Error("the answer should end the turn")
	}
	if got := screenText(m); !strings.Contains(got, "friend") || strings.Contains(got, "**") {
		t.Errorf("the final answer should be rendered:\n%s", got)
	}
	if n := len(m.apiMessages); n == 0 || m.apiMessages[n-1].Content != "Hello there, **friend**." {
		t.Errorf("the answer is not in the conversation: %+v", m.apiMessages)
	}
}

func TestChatPaletteAndSmallWindows(t *testing.T) {
	m := newTestChatModel(t)
	next, _ := m.Update(keyPress('k', tea.ModCtrl))
	m = next.(chatModel)
	if m.ui.palette == nil || !strings.Contains(screenText(m), "Commands") {
		t.Fatalf("ctrl+k should open the palette:\n%s", screenText(m))
	}
	next, _ = m.Update(keyPress(tea.KeyEscape, 0))
	m = next.(chatModel)
	if m.ui.palette != nil {
		t.Fatal("esc should close the palette, and only that")
	}
	for _, size := range [][2]int{{110, 36}, {80, 24}, {50, 24}, {40, 12}} {
		next, _ = m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = next.(chatModel)
		lines := strings.Split(screenText(m), "\n")
		if len(lines) > size[1] {
			t.Errorf("%d×%d: the screen has %d lines", size[0], size[1], len(lines))
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("%d×%d: a line is %d wide: %q", size[0], size[1], w, l)
			}
		}
	}
}

// llamaEar is a line of the 2023 llama, as it appears on the screen.
var llamaEar = func() string {
	all, _ := artLines()
	for _, l := range all {
		if s := strings.TrimSpace(l); len(s) > 3 {
			return s
		}
	}
	return "?"
}()
