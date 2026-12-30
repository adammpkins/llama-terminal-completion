package cli

import (
	"errors"
	"fmt"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

// conjureOtherModel says how to try a command with a different model. It names
// one of the user's own, if one is on the same server: -m does not change the
// server. lt does not know which model is stronger.
func conjureOtherModel() string {
	for _, m := range cfg.Models {
		if m.Model != "" && m.Model != cfg.Model && (m.BaseURL == "" || m.BaseURL == cfg.BaseURL) {
			return "A stronger one does better; you could try: lt -m " + cleanLine(m.Model) + " conjure ..."
		}
	}
	return "A stronger one does better: lt -m <model> conjure ..."
}

// conjureFailed adds that advice when the model could not get the code to fit.
func conjureFailed(err error) error {
	if errors.Is(err, conjure.ErrNoFit) {
		return fmt.Errorf("%w\n%s", err, conjureOtherModel())
	}
	return err
}
