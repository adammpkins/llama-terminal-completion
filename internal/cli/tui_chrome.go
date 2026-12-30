package cli

import (
	"image"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// What the two full-screen chats share: the theme and what the terminal said
// about itself, the frames of the few things that move, the top line, the
// welcome screen and the command palette.

// tuiShared is embedded in both chat models. Its zero value works: the dark
// theme in full colour, no motion, no pictures.
type tuiShared struct {
	th        *theme
	themePref string // auto, dark or light
	dark      bool
	profile   colorprofile.Profile

	motion  bool
	images  imageSupport
	notify  bool
	blurred bool // the window is not focused

	// Frames. now is the time of the last one: everything that moves is
	// drawn from it, so two draws between frames look the same.
	ticking bool
	now     time.Time
	welcome time.Time // start of the welcome moment; zero when it is over

	palette *palette // open when not nil
}

// newTUIShared reads the look from the configuration.
func newTUIShared() tuiShared {
	u := tuiShared{dark: true, profile: colorprofile.TrueColor, themePref: "auto"}
	if cfg != nil {
		u.themePref = strings.ToLower(strings.TrimSpace(cfg.UI.Theme))
		u.motion = motionEnabled(cfg.UI.Motion)
		u.images = newImageSupport(strings.EqualFold(strings.TrimSpace(cfg.UI.Images), "off"))
		u.notify = cfg.UI.Notify
	}
	if u.themePref == "light" {
		u.dark = false
	}
	u.th = newTheme(u.dark, u.profile)
	u.now = time.Now()
	if u.motion {
		u.welcome = u.now
		u.ticking = true
	}
	return u
}

// theme returns the theme in use.
func (u *tuiShared) theme() *theme {
	if u.th == nil {
		return defaultTheme
	}
	return u.th
}

// init asks the terminal what the look depends on. The answers arrive as
// messages; until then the dark theme without pictures is shown.
func (u tuiShared) init() tea.Cmd {
	var cmds []tea.Cmd
	if u.themePref != "dark" && u.themePref != "light" {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	if !u.images.off {
		cmds = append(cmds, tea.RequestImageSupport)
	}
	if u.ticking {
		cmds = append(cmds, frameCmd(frameEvery))
	}
	return tea.Batch(cmds...)
}

// terminalSaid takes the terminal's answers. It reports whether msg was one
// and the screen must be drawn again.
func (u *tuiShared) terminalSaid(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		if u.themePref == "dark" || u.themePref == "light" {
			return false
		}
		u.dark = msg.IsDark()
	case tea.ColorProfileMsg:
		u.profile = msg.Profile
		u.images.fewColors = msg.Profile < colorprofile.ANSI256
	case tea.ImageSupportMsg:
		u.images.protocol, u.images.answerArrived = msg.Protocol, true
		if msg.CellWidth > 0 && msg.CellHeight > 0 {
			u.images.cellW, u.images.cellH = msg.CellWidth, msg.CellHeight
		}
		return true
	case tea.FocusMsg:
		u.blurred = false
		return false
	case tea.BlurMsg:
		u.blurred = true
		return false
	default:
		return false
	}
	if u.th == nil || u.th.dark != u.dark || u.th.profile != u.profile {
		u.th = newTheme(u.dark, u.profile)
	}
	return true
}

// notifyCmd tells the desktop something, but only when the user looks
// elsewhere and wants to be told.
func (u *tuiShared) notifyCmd(title, body string) tea.Cmd {
	if !u.notify || !u.blurred {
		return nil
	}
	return tea.Notify(title, body)
}

// --- frames ---

// frameMsg is one frame of what moves on the screen.
type frameMsg time.Time

const (
	frameEvery = 80 * time.Millisecond
	// Without motion the screen is still repainted while an answer arrives,
	// just not often enough to be an animation.
	paintEvery = 250 * time.Millisecond
)

func frameCmd(every time.Duration) tea.Cmd {
	return tea.Tick(every, func(t time.Time) tea.Msg { return frameMsg(t) })
}

// startFrames returns the command that starts the frames, or nil when they
// run already. They stop by themselves when nothing needs them.
func (u *tuiShared) startFrames() tea.Cmd {
	if u.ticking {
		return nil
	}
	u.ticking = true
	u.now = time.Now()
	return frameCmd(u.frameInterval())
}

func (u *tuiShared) frameInterval() time.Duration {
	if u.motion {
		return frameEvery
	}
	return paintEvery
}

// frame takes a frame. busy says whether the caller needs more of them; the
// welcome moment needs its own. The command is nil when the frames stop.
func (u *tuiShared) frame(msg frameMsg, busy bool) tea.Cmd {
	u.now = time.Time(msg)
	if !u.welcome.IsZero() && u.now.Sub(u.welcome) > welcomeTakes {
		u.welcome = time.Time{}
	}
	if !busy && u.welcome.IsZero() {
		u.ticking = false
		return nil
	}
	return frameCmd(u.frameInterval())
}

// --- the top line ---

// headerLine is the top of the screen: the name and what is in use on the
// left, the figures on the right, and a hairline in the colours of the top of
// the sky below. Narrow windows get the figures on a line of their own.
func (u *tuiShared) headerLine(width int, parts []string, figures string) string {
	th := u.theme()
	left := lipgloss.NewStyle().Foreground(th.sky[1]).Bold(true).Render("LlamaTerm")
	sep := th.faintS.Render(" · ")
	for i, p := range parts {
		if i == 0 {
			left += "  " + p
		} else {
			left += sep + p
		}
	}
	rule := th.horizon(width, "─", th.sky[0], th.sky[1])
	gap := width - lipgloss.Width(left) - lipgloss.Width(figures)
	switch {
	case figures == "":
		return ansi.Truncate(left, width, "…") + "\n" + rule
	case gap >= 2:
		return left + strings.Repeat(" ", gap) + figures + "\n" + rule
	}
	return ansi.Truncate(left, width, "…") + "\n" + ansi.Truncate(figures, width, "…") + "\n" + rule
}

// --- the welcome screen ---

const welcomeTakes = 900 * time.Millisecond

// welcomeProgress is how far the welcome moment is, from 0 to 1.
func (u *tuiShared) welcomeProgress() float64 {
	if u.welcome.IsZero() {
		return 1
	}
	return min(max(float64(u.now.Sub(u.welcome))/float64(welcomeTakes), 0.0), 1.0)
}

// welcomeScreen fills an empty chat. Terminals that draw real pictures get
// the llama mark above the name; all others the llama of the first release.
// hint is a line for below, shown when there is room.
func (u *tuiShared) welcomeScreen(width, height int, hint string) (string, *imageSpot) {
	th := u.theme()
	if mark := brandMark(); mark != nil && u.images.sharp() {
		name := drawArt(th, artNameLines(), width, 1, 3)
		rows := min(height-6, 14)
		cols, rows := u.images.box(mark.Bounds().Dx(), mark.Bounds().Dy(), width, rows)
		if name != "" && rows >= 5 {
			lines := append(make([]string, rows+1), strings.Split(name, "\n")...)
			if hint != "" && lipgloss.Width(hint) <= width {
				lines = append(lines, "", center(hint, width))
			}
			top := max((height-len(lines))/2, 0)
			spot := &imageSpot{
				img:  &shownImage{img: mark},
				line: top, col: (width - cols) / 2, cols: cols, rows: rows,
			}
			return strings.Repeat("\n", top) + strings.Join(lines, "\n"), spot
		}
	}
	art := drawWelcomeArt(th, width, height, u.welcomeProgress())
	if hint == "" || lipgloss.Width(hint) > width {
		return art, nil
	}
	switch {
	case art == "" && height >= 3:
		// Too small for the llama and its name: the name in plain letters.
		name := lipgloss.NewStyle().Foreground(th.sky[1]).Bold(true).Render("LlamaTerm")
		return strings.Repeat("\n", (height-3)/2) + center(name, width) + "\n\n" + center(hint, width), nil
	case art != "" && lipgloss.Height(art)+2 <= height:
		art += "\n\n" + center(hint, width)
	}
	return art, nil
}

func center(s string, width int) string {
	return strings.Repeat(" ", max((width-lipgloss.Width(s))/2, 0)) + s
}

// screenImages places pictures of the transcript on the screen.
func screenImages(spots []imageSpot, vp image.Rectangle, offset int) []tea.Image {
	return placeImages(spots, vp.Min.X, vp.Min.Y, vp.Dx(), vp.Dy(), offset)
}

// travellingLight draws the light edge of the pane of a working agent: the
// quiet edge with one soft light moving along it, slowly. at is the time
// since the work began.
func (th *theme) travellingLight(width int, at time.Duration, moving bool) string {
	if width <= 0 {
		return ""
	}
	if !moving || !th.fullColor() {
		return lipgloss.NewStyle().Foreground(th.edge).Render(strings.Repeat("─", width))
	}
	const span = 9 // half the width of the light, in cells
	// One pass takes about four seconds, whatever the width.
	period := 4 * time.Second
	pos := float64(at%period)/float64(period)*float64(width+4*span) - 2*span
	var b strings.Builder
	var run strings.Builder
	var runColor color.Color
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(lipgloss.NewStyle().Foreground(runColor).Render(run.String()))
			run.Reset()
		}
	}
	for i := range width {
		d := float64(i) - pos
		if d < 0 {
			d = -d
		}
		c := th.edge
		if d < span {
			c = mix(th.edge, th.sky[3], 1-d/span)
		}
		if c != runColor {
			flush()
			runColor = c
		}
		run.WriteString("─")
	}
	flush()
	return b.String()
}

// mix blends from a to b by t (0 to 1), in plain RGB: it is only used for
// small steps between neighbouring colours.
func mix(a, b color.Color, t float64) color.Color {
	t = min(max(t, 0.0), 1.0)
	// Eight steps are enough for the eye and keep the terminal's work small.
	t = float64(int(t*8+0.5)) / 8
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	f := func(x, y uint32) uint8 { return uint8((float64(x)*(1-t) + float64(y)*t) / 257) }
	return color.RGBA{R: f(ar, br), G: f(ag, bg), B: f(ab, bb), A: 255}
}

// appStyle is the margin of a full-screen chat.
var appStyle = lipgloss.NewStyle().Padding(0, 2)
