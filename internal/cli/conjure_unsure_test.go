package cli

import (
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/config"
)

func TestConjureOtherModel(t *testing.T) {
	c := cfg
	t.Cleanup(func() { cfg = c })
	cfg = &config.Config{Model: "small", BaseURL: "http://a"}
	if got := conjureOtherModel(); !strings.Contains(got, "lt -m <model> conjure") {
		t.Errorf("none configured: %q", got)
	}
	cfg.Models = []config.ModelEntry{{Model: "small"}, {Model: "elsewhere", BaseURL: "http://b"}, {Model: "big", BaseURL: "http://a"}}
	if got := conjureOtherModel(); !strings.Contains(got, "lt -m big conjure") {
		t.Errorf("%q", got)
	}
}

func TestConjureSaysUnsure(t *testing.T) {
	fails := "```js\nfunction main(args, stdin) { if (!args.length) throw new Error('no'); return read(args[0]).toUpperCase() }\n```"
	conjureSetup(t, "y\n", shoutPlan, fails, fails, fails, fails, fails, fails)
	text, err := newShout(t, "loud")
	if err != nil || strings.Count(text, "This model seems unsure here.") != 1 {
		t.Errorf("%v\n%s", err, text)
	}
	conjureSetup(t, "y\n", shoutPlan, shoutCode, shoutCode)
	if text, err = newShout(t, "loud"); err != nil || strings.Contains(text, "unsure") {
		t.Errorf("%v\n%s", err, text)
	}
}

func TestConjureNoFitNamesAnotherModel(t *testing.T) {
	bad := "```js\nfunction main() { return 'no' }\n```"
	conjureSetup(t, "1\nHI!\n", shoutPlan, shoutCode, shoutCode, bad, bad, bad)
	cfg.Models = []config.ModelEntry{{Model: "big"}}
	// An answer that stays wrong after a correction ends the flow.
	_, err := newShout(t, "loud")
	if err == nil || !strings.Contains(err.Error(), "did not get it right") || !strings.Contains(err.Error(), "lt -m big conjure") {
		t.Errorf("%v", err)
	}
}
