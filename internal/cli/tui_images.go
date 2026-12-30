package cli

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	_ "image/gif" // the formats a chat can show
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Pictures in the full-screen chats.
//
// Bubble Tea draws them: it asks the terminal once what it can do (the Kitty
// graphics protocol in kitty and Ghostty, the iTerm2 one, Sixel, or coloured
// half blocks everywhere else), sends a picture once, and moves, clips and
// removes it afterwards, also on exit. The code here only decides which
// pictures to show, how large, and where; it never writes an escape sequence
// itself, and nothing a model writes can become a picture: only files the
// user names and files the agent has read are decoded, by Go's own decoders,
// within the limits below.

// The llama mark, for terminals that draw real pictures.
//
//go:embed mark.png
var markPNG []byte

const (
	maxImageFileBytes = 16 << 20 // larger files are named, not shown
	maxImagePixels    = 40 << 20 // decoded size limit, in pixels
	maxImageSide      = 1280     // longer sides are scaled down before sending
	maxImagesPerTurn  = 4
)

// imageSupport is what the terminal said about pictures.
type imageSupport struct {
	protocol      tea.ImageProtocol
	cellW, cellH  int
	off           bool // ui.images: off
	fewColors     bool // under 256 colours: half blocks would be noise
	answerArrived bool
}

func newImageSupport(off bool) imageSupport {
	return imageSupport{cellW: 10, cellH: 20, off: off}
}

// sharp reports whether the terminal draws real pictures.
func (s imageSupport) sharp() bool {
	switch s.protocol {
	case tea.ImageProtocolKitty, tea.ImageProtocolSixel, tea.ImageProtocolITerm2:
		return !s.off
	}
	return false
}

// shows reports whether pictures are shown at all: real ones, or half blocks
// where the terminal has the colours for them.
func (s imageSupport) shows() bool {
	return !s.off && s.answerArrived && (s.sharp() || !s.fewColors)
}

// box returns the cells a picture of w by h pixels takes when it may use at
// most maxCols by maxRows, keeping its shape and never enlarging it beyond
// its own pixels.
func (s imageSupport) box(w, h, maxCols, maxRows int) (cols, rows int) {
	if w <= 0 || h <= 0 || maxCols <= 0 || maxRows <= 0 {
		return 0, 0
	}
	cw, ch := max(s.cellW, 1), max(s.cellH, 1)
	cols = min(maxCols, max((w+cw-1)/cw, 1))
	rows = max((cols*cw*h+w*ch/2)/(w*ch), 1)
	if rows > maxRows {
		rows = maxRows
		cols = max((rows*ch*w+h*cw/2)/(h*cw), 1)
	}
	return cols, rows
}

// shownImage is a picture in the transcript. img is nil while it loads and
// when it cannot be shown; note then says why.
type shownImage struct {
	label      string
	img        image.Image
	note       string
	cols, rows int // the box, set when drawn
	sup        imageSupport
}

// draw returns the caption and the empty lines the picture covers.
func (im *shownImage) draw(th *theme, width int) string {
	caption := th.toolS.Render("▣") + " " + th.mutedS.Render(ansi.Truncate(im.label, max(width-4, 1), "…"))
	im.cols, im.rows = 0, 0
	switch {
	case im.img == nil:
		if im.note != "" {
			caption += " " + th.faintS.Render(ansi.Truncate("("+im.note+")", max(width-lipglossWidth(caption)-1, 1), "…"))
		}
		return caption
	case !im.sup.shows():
		return caption
	}
	b := im.img.Bounds()
	caption += th.faintS.Render(fmt.Sprintf("  %d×%d", b.Dx(), b.Dy()))
	maxCols, maxRows := min(width-2, 64), 18
	if !im.sup.sharp() {
		maxCols, maxRows = min(width-2, 48), 14
	}
	im.cols, im.rows = im.sup.box(b.Dx(), b.Dy(), maxCols, maxRows)
	return caption + strings.Repeat("\n", im.rows)
}

func lipglossWidth(s string) int { return ansi.StringWidth(s) }

var (
	markOnce  sync.Once
	markImage image.Image
)

// brandMark is the decoded llama mark, or nil.
func brandMark() image.Image {
	markOnce.Do(func() {
		if img, _, err := image.Decode(bytes.NewReader(markPNG)); err == nil {
			markImage = img
		}
	})
	return markImage
}

// loadImageFile decodes a picture for showing, within the limits above. The
// error is short enough for a caption.
func loadImageFile(path string) (image.Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("not found")
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a file")
	}
	if info.Size() > maxImageFileBytes {
		return nil, fmt.Errorf("too large to show")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot be read")
	}
	conf, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("not a picture this program can decode")
	}
	if conf.Width <= 0 || conf.Height <= 0 || conf.Width*conf.Height > maxImagePixels {
		return nil, fmt.Errorf("too large to show")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("damaged picture")
	}
	return fitImage(img, maxImageSide), nil
}

// fitImage scales img down so that neither side is longer than side.
func fitImage(img image.Image, side int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= side && h <= side {
		return img
	}
	if w >= h {
		w, h = side, max(h*side/w, 1)
	} else {
		w, h = max(w*side/h, 1), side
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

// isImagePath reports whether path names a picture a chat can show.
func isImagePath(path string) bool {
	return imageMIME[strings.ToLower(filepath.Ext(path))] != ""
}

var imageRefPattern = regexp.MustCompile(`(^|[\s(\["'])@(\S+)`)

// imageReferences returns the picture files that input names with @, at most
// maxImagesPerTurn of them.
func imageReferences(input string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range imageRefPattern.FindAllStringSubmatch(input, -1) {
		token := strings.TrimRight(m[2], ".,;:)]}\"'")
		if strings.HasPrefix(token, "http://") || strings.HasPrefix(token, "https://") {
			continue // nothing is fetched to be shown
		}
		if !isImagePath(token) || seen[token] || len(out) == maxImagesPerTurn {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

// imageLoadedMsg brings a decoded picture to the screen.
type imageLoadedMsg struct {
	target *shownImage
	img    image.Image
	err    error
}

// loadImageCmd decodes path away from the event loop.
func loadImageCmd(target *shownImage, path string) tea.Cmd {
	return func() tea.Msg {
		img, err := loadImageFile(path)
		return imageLoadedMsg{target: target, img: img, err: err}
	}
}

// apply puts the result of loading into the picture.
func (msg imageLoadedMsg) apply() {
	if msg.err != nil {
		msg.target.note = msg.err.Error()
		return
	}
	msg.target.img, msg.target.note = msg.img, ""
}

// placeImages turns the spots of a drawn transcript into pictures on the
// screen: top is the first screen row of the transcript, left its first
// column, offset the number of lines scrolled away, and height what is
// visible. Bubble Tea cuts each picture to the visible part.
func placeImages(spots []imageSpot, left, top, width, height, offset int) []tea.Image {
	var out []tea.Image
	clip := image.Rect(left, top, left+width, top+height)
	for _, s := range spots {
		y := top + s.line - offset
		if s.img == nil || s.img.img == nil || s.rows == 0 || y+s.rows <= top || y >= top+height {
			continue
		}
		c := clip
		out = append(out, tea.Image{
			Image: s.img.img, X: left + s.col, Y: y,
			Width: s.cols, Height: s.rows, Clip: &c,
		})
	}
	return out
}
