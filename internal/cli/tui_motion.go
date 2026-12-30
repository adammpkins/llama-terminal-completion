package cli

import (
	"os"
	"strings"
)

// Motion in the full-screen chats is little and slow: a light that moves
// along the edge of the pane while the agent works, text that arrives evenly,
// and first light on the llama when a chat opens. All of it can be switched
// off with "ui.motion: off" (or LT_UI_MOTION=off), and it is off by itself
// when the system asks for reduced motion.

// systemReducedMotionFunc asks the system; tests replace it.
var systemReducedMotionFunc = systemReducedMotion

// motionEnabled resolves the ui.motion setting: on, off, or auto, which
// follows the system and keeps still in terminals that cannot show it well.
func motionEnabled(setting string) bool {
	switch strings.ToLower(strings.TrimSpace(setting)) {
	case "on", "true", "yes":
		return true
	case "off", "false", "no", "none", "reduced":
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return !systemReducedMotionFunc()
}

// revealStep says how many more bytes of a streamed text to show in this
// frame: a share of what waits, so that bursts from the server become an even
// flow that never falls far behind.
func revealStep(waiting int) int {
	if waiting <= 0 {
		return 0
	}
	return min(waiting, max(waiting/4, 3))
}

// revealTo moves shown forward in text by the frame's step and returns the
// new position, which never splits a character.
func revealTo(text string, shown int) int {
	shown = min(shown+revealStep(len(text)-shown), len(text))
	for shown < len(text) && text[shown]&0xC0 == 0x80 {
		shown++
	}
	return shown
}
