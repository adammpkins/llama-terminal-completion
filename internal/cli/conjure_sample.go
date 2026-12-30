package cli

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

// A command that is made without a look at the real text works on made-up text
// only. So lt asks for some: a pipe, --sample, or a file that the wish is about.

// conjureMaxSample is the most text that a new command is tried on.
const conjureMaxSample = 8 << 20

var (
	conjureSamplePath string // --sample
	// conjureConsole opens the keyboard when standard input is a pipe.
	conjureConsole = func() (io.Reader, error) {
		if getOS() == "windows" {
			return os.OpenFile("CONIN$", os.O_RDWR, 0)
		}
		return os.Open("/dev/tty")
	}
	conjureConsoleOpen bool
)

// conjureKeyboard reports whether the user can answer questions.
func conjureKeyboard() bool { return conjureTerminal() || conjureConsoleOpen }

// conjureGiven returns the sample that the user gave, or nil, and makes sure
// that questions can be answered. what names the command in the error.
func conjureGiven(what string) (*conjure.Sample, error) {
	var s *conjure.Sample
	if !conjureTerminal() {
		noKeyboard := fmt.Errorf("%s asks you to check the results: run it in a terminal", what)
		if !conjureShown() {
			return nil, noKeyboard
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, conjureMaxSample+1))
		if err != nil {
			return nil, fmt.Errorf("standard input: %w", err)
		}
		if text := conjureText8(string(b)); strings.TrimSpace(text) != "" {
			if err := conjureSampleText("standard input", text); err != nil {
				return nil, err
			}
			s = &conjure.Sample{Text: text}
		}
		keys, err := conjureConsole()
		if err != nil {
			return nil, noKeyboard
		}
		conjureIn, conjureConsoleOpen = bufio.NewReader(keys), true
	}
	if conjureSamplePath != "" {
		return conjureReadSample(conjureSamplePath)
	}
	return s, nil
}

func conjureReadSample(name string) (*conjure.Sample, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, conjureMaxSample+1))
	if err != nil {
		return nil, err
	}
	text := conjureText8(string(b))
	if err := conjureSampleText(name, text); err != nil {
		return nil, err
	}
	return &conjure.Sample{Name: name, Text: text}, nil
}

func conjureSampleText(name, text string) error {
	switch {
	case len(text) > conjureMaxSample:
		return fmt.Errorf("%s is too big for a sample (more than %d MB): give a part of it", name, conjureMaxSample>>20)
	case strings.TrimSpace(text) == "":
		return fmt.Errorf("%s is empty, so it is no sample", name)
	case !utf8.ValidString(text) || strings.Contains(text, "\x00"):
		return fmt.Errorf("%s is not UTF-8 text, so it is no sample", name)
	}
	return nil
}

var conjureKinds = regexp.MustCompile(`(?i)\b(csv|tsv|jsonl?|ndjson|xml|ya?ml|toml|ini|logs?|txt|md|markdown|html?|srt|ics)\b`)

// conjureFindSample offers the files of this folder that a wish is about: one
// that it names, or else those of a kind that it names, the newest first.
func conjureFindSample(wish string) (*conjure.Sample, error) {
	usable := func(name string) bool {
		info, err := os.Stat(name)
		return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= conjureMaxSample
	}
	var files []string
	for _, w := range strings.Fields(wish) {
		if w = strings.Trim(w, "\"'`,;:()"); strings.Contains(w, ".") {
			w = strings.TrimRight(w, ".!?") // Windows finds "a.csv." too
			if usable(w) && !slices.Contains(files, w) {
				files = append(files, w)
			}
		}
	}
	if len(files) == 0 {
		entries, err := os.ReadDir(".")
		if err != nil {
			return nil, nil // no look at the folder, no offer
		}
		kinds := map[string]bool{}
		for _, k := range conjureKinds.FindAllString(wish, -1) {
			kinds[conjureKind(k)] = true
		}
		times := map[string]int64{}
		for _, e := range entries {
			name := e.Name()
			if !kinds[conjureKind(strings.TrimPrefix(filepath.Ext(name), "."))] || strings.HasPrefix(name, ".") || !usable(name) {
				continue
			}
			if info, err := e.Info(); err == nil {
				times[name] = info.ModTime().UnixNano()
			}
			files = append(files, name)
		}
		slices.SortStableFunc(files, func(a, b string) int { return cmp.Compare(times[b], times[a]) })
	}
	var good []*conjure.Sample
	for _, f := range files {
		if s, err := conjureReadSample(f); err == nil {
			good = append(good, s)
		}
		if len(good) == 5 {
			break
		}
	}
	if len(good) == 0 {
		return nil, nil
	}
	why := fmt.Sprintf("Its first lines and the shapes of its values go to your model (%s), and you see what the command gives for it.", conjureHost())
	if len(good) == 1 {
		a, err := conjureLine(fmt.Sprintf("Use %s as a sample? %s [Y/n] ", cleanLine(good[0].Name), why))
		if a = strings.ToLower(a); err != nil || a != "" && a != "y" && a != "yes" {
			return nil, err
		}
		return good[0], nil
	}
	conjureSay("Use one of these as a sample? %s\n", why)
	for i, s := range good {
		conjureSay("  %d  %s\n", i+1, cleanLine(s.Name))
	}
	a, err := conjureLine("Number, or Enter for none: ")
	if err != nil {
		return nil, err
	}
	if n, err := strconv.Atoi(a); err == nil && n >= 1 && n <= len(good) {
		return good[n-1], nil
	}
	return nil, nil
}

// conjureKind gives the names of one kind of file the same form.
func conjureKind(k string) string {
	k = strings.ToLower(k)
	if same := map[string]string{"logs": "log", "markdown": "md", "yml": "yaml", "htm": "html"}[k]; same != "" {
		return same
	}
	return k
}

func conjureHost() string {
	if u, err := url.Parse(cfg.BaseURL); err == nil && u.Host != "" {
		return cleanLine(u.Host)
	}
	return cleanLine(cfg.Model)
}

// conjureSample is the sample for a wish: the given one, or one from the folder.
func conjureSample(given *conjure.Sample, wish string) (*conjure.Sample, error) {
	if given != nil {
		return given, nil
	}
	return conjureFindSample(wish)
}

// conjureExpects lets the user check what the model takes for granted about
// text that it has not seen. It returns how the text really is, or "".
func conjureExpects(expects string) (string, error) {
	conjureSay("lt has not seen your text. It takes this for granted:\n  %s\n", cleanLine(expects))
	a, err := conjureLine("Enter = that is right, or type how it really is: ")
	if err != nil {
		return "", err
	}
	switch strings.ToLower(a) {
	case "", "y", "yes":
		return "", nil
	case "n", "no":
		if a, err = conjureLine("How is it really? "); err == nil && a == "" {
			err = errConjureStopped
		}
	}
	return a, err
}

// conjureOwnTextWrong is what a correction of a result for the user's own text
// becomes: words for the model. The text itself is never kept in the recipe.
func conjureOwnTextWrong(gives, want string) string {
	return fmt.Sprintf("For the user's real text it gives %q, but it should give %q", conjureCut(gives), conjureCut(want))
}

func conjureCut(s string) string {
	if r := []rune(strings.TrimRight(s, "\n")); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return strings.TrimRight(s, "\n")
}
