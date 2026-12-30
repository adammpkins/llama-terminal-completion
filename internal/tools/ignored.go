package tools

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
)

// gitIgnored lists the paths below root that git's ignore rules hide from
// ordinary listings, as '/'-separated paths relative to root without a
// trailing slash; a folder in the map stands for everything in it. It returns
// nil whenever git is missing, root is in no repository, the repository does
// not own its working tree, or git fails: the search then simply sees
// everything. A folder named explicitly is searched even if it is ignored, so
// a root that lies inside an ignored folder also yields nil.
func gitIgnored(ctx context.Context, root string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	if !gitsafe.OwnWorkTree(ctx, root) {
		return nil
	}
	out, err := gitsafe.Command(ctx, root, "ls-files", "--others", "--ignored",
		"--exclude-standard", "--directory", "-z").Output()
	if err != nil {
		return nil
	}
	entries := strings.Split(string(out), "\x00")
	if len(entries) > 0 && entries[len(entries)-1] == "" {
		entries = entries[:len(entries)-1] // trailing NUL terminator
	}
	ignored := make(map[string]bool)
	for _, name := range entries {
		name = strings.TrimSuffix(name, "/")
		if name == "" || name == "." {
			// Root itself lies in an ignored folder; it was named, so search it.
			return nil
		}
		ignored[name] = true
	}
	return ignored
}
