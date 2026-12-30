package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/textenc"
)

// Shared helpers for the grep and glob search tools.

// errWalkStopped tells the search walk to halt early once the result cap has
// been exceeded (one extra match proves there is more to truncate).
var errWalkStopped = errors.New("result cap reached")

// junkDirs are directory names the search tools never descend into. A junk
// directory given explicitly as the search root is still searched.
var junkDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"bin":          true,
	"dist":         true,
	"target":       true,
}

// binaryProbeSize is how many leading bytes are scanned for a NUL byte when
// deciding whether a file is binary.
const binaryProbeSize = 8 * 1024

// looksBinary reports whether data looks like a binary file: a NUL byte in
// the first 8 KB.
func looksBinary(data []byte) bool {
	if len(data) > binaryProbeSize {
		data = data[:binaryProbeSize]
	}
	return bytes.IndexByte(data, 0) >= 0
}

// walkSearchFiles visits every regular file under root (which must already be
// workspace-resolved) and calls fn with the file's '/'-separated path relative
// to root and its absolute path. Junk directories are skipped, entries listed
// in ignored (a folder stands for everything in it) are skipped too, symlinks
// are not followed (so the walk cannot escape the workspace through them), and
// unreadable entries are ignored except for the root itself. It reports
// whether anything was skipped because of ignored. fn may return
// errWalkStopped to halt the walk early.
func walkSearchFiles(ctx context.Context, root string, ignored map[string]bool, fn func(rel, abs string) error) (bool, error) {
	skipped := false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // skip unreadable entries
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel := ""
		if p != root {
			r, err := filepath.Rel(root, p)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(r)
			if ignored[rel] {
				skipped = true
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			if p != root && junkDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		return fn(rel, p)
	})
	return skipped, err
}

// noMatches is the answer when nothing matched; if ignored files were left
// out it says so, so the model can ask for them with include_ignored.
func noMatches(skippedIgnored bool) string {
	if skippedIgnored {
		return "(no matches; files ignored by git were not searched, set include_ignored to true to search them)"
	}
	return "(no matches)"
}

// grepTool recursively searches file contents for a regular expression.
type grepTool struct{ ws *Workspace }

// defaultGrepMaxResults caps grep output when max_results is not given.
const defaultGrepMaxResults = 200

func (t *grepTool) Name() string { return "grep" }
func (t *grepTool) Description() string {
	return "Recursively search file contents for a Go regular expression. Output: one 'path:line: text' line per match (paths relative to the search root, '/' separated), sorted by path then line number, capped at max_results with a truncation note. Skips binary files and junk directories (.git, node_modules, vendor, bin, dist, target). Files ignored by git are left out unless include_ignored is true."
}
func (t *grepTool) Risk() RiskLevel { return RiskRead }
func (t *grepTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"pattern": {"type": "string", "description": "Regular expression (Go syntax) matched against each line."},
			"path": {"type": "string", "description": "Directory or file to search, relative to the working directory. Defaults to the workspace root."},
			"include": {"type": "string", "description": "Optional file-name glob filter, e.g. \"*.go\" (matched against the file name only)."},
			"case_sensitive": {"type": "boolean", "description": "Match case-sensitively. Defaults to true."},
			"max_results": {"type": "integer", "description": "Maximum number of matching lines to return. Defaults to 200."},
			"include_ignored": {"type": "boolean", "description": "Also search files that .gitignore leaves out. Defaults to false."}
		},
		"required": ["pattern"]
	}`)
}

// grepMatch is one matching line.
type grepMatch struct {
	rel  string
	line int
	text string
}

func (t *grepTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Pattern        string `json:"pattern"`
		Path           string `json:"path"`
		Include        string `json:"include"`
		CaseSensitive  *bool  `json:"case_sensitive"`
		MaxResults     int    `json:"max_results"`
		IncludeIgnored bool   `json:"include_ignored"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	if a.Pattern == "" {
		return "", fmt.Errorf("pattern is required")
	}
	expr := a.Pattern
	if a.CaseSensitive != nil && !*a.CaseSensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return "", fmt.Errorf("invalid pattern %q: %w", a.Pattern, err)
	}
	if a.Include != "" {
		if _, err := path.Match(a.Include, ""); err != nil {
			return "", fmt.Errorf("invalid include filter %q: %v", a.Include, err)
		}
	}
	maxResults := a.MaxResults
	if maxResults <= 0 {
		maxResults = defaultGrepMaxResults
	}
	if a.Path == "" {
		a.Path = "."
	}
	root, err := t.ws.resolve(a.Path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("grep %s: %w", a.Path, err)
	}

	var matches []grepMatch
	var skippedIgnored bool
	if st.IsDir() {
		var ignored map[string]bool
		if !a.IncludeIgnored {
			ignored = gitIgnored(ctx, root)
		}
		skippedIgnored, err = walkSearchFiles(ctx, root, ignored, func(rel, abs string) error {
			return t.scanFile(re, a.Include, rel, abs, &matches, maxResults)
		})
	} else {
		err = t.scanFile(re, a.Include, filepath.ToSlash(st.Name()), root, &matches, maxResults)
	}
	if err != nil && !errors.Is(err, errWalkStopped) {
		return "", fmt.Errorf("grep: %w", err)
	}

	truncated := len(matches) > maxResults
	if truncated {
		matches = matches[:maxResults]
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].rel != matches[j].rel {
			return matches[i].rel < matches[j].rel
		}
		return matches[i].line < matches[j].line
	})
	if len(matches) == 0 {
		return noMatches(skippedIgnored), nil
	}
	var b strings.Builder
	for _, m := range matches {
		fmt.Fprintf(&b, "%s:%d: %s\n", m.rel, m.line, m.text)
	}
	if truncated {
		fmt.Fprintf(&b, "... truncated at %d matches\n", maxResults)
	}
	return t.ws.truncate(strings.TrimRight(b.String(), "\n")), nil
}

// scanFile appends the lines of the file at abs (reported under rel) that
// match re to matches. Files excluded by the include filter, unreadable
// files, and binary files are skipped. It returns errWalkStopped once more
// than maxResults matches have been collected, so the walk can stop early.
func (t *grepTool) scanFile(re *regexp.Regexp, include, rel, abs string, matches *[]grepMatch, maxResults int) error {
	if include != "" {
		ok, err := path.Match(include, filepath.Base(abs))
		if err != nil || !ok {
			return nil
		}
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil
	}
	text := textenc.Text(data)
	if looksBinary([]byte(text)) {
		return nil
	}
	for i, line := range strings.Split(text, "\n") {
		if !re.MatchString(line) {
			continue
		}
		*matches = append(*matches, grepMatch{rel: rel, line: i + 1, text: strings.TrimSpace(line)})
		if len(*matches) > maxResults {
			return errWalkStopped
		}
	}
	return nil
}

// globTool finds files whose names match a glob pattern.
type globTool struct{ ws *Workspace }

// maxGlobResults caps glob output.
const maxGlobResults = 500

func (t *globTool) Name() string { return "glob" }
func (t *globTool) Description() string {
	return "Find files by name pattern, e.g. \"*.go\" or \"src/**/*.go\". '**' spans any number of path segments; '*' and '?' match within one segment; matching is case-insensitive. A pattern with no '/' or wildcard matches files in the search root only. Files ignored by git are left out unless include_ignored is true. Output: sorted '/'-separated paths relative to the search root, one per line, capped at 500."
}
func (t *globTool) Risk() RiskLevel { return RiskRead }
func (t *globTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"pattern": {"type": "string", "description": "Glob pattern using '/' separators, e.g. \"*.go\" or \"src/**/*.go\". '**' spans directories."},
			"path": {"type": "string", "description": "Directory to search, relative to the working directory. Defaults to the workspace root."},
			"include_ignored": {"type": "boolean", "description": "Also search files that .gitignore leaves out. Defaults to false."}
		},
		"required": ["pattern"]
	}`)
}

func (t *globTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Pattern        string `json:"pattern"`
		Path           string `json:"path"`
		IncludeIgnored bool   `json:"include_ignored"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return "", err
	}
	if a.Pattern == "" {
		return "", fmt.Errorf("pattern is required")
	}
	pat := strings.ReplaceAll(a.Pattern, "\\", "/")
	if err := validateGlobPattern(pat); err != nil {
		return "", err
	}
	if a.Path == "" {
		a.Path = "."
	}
	root, err := t.ws.resolve(a.Path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("glob %s: %w", a.Path, err)
	}

	var files []string
	var skippedIgnored bool
	if st.IsDir() {
		var ignored map[string]bool
		if !a.IncludeIgnored {
			ignored = gitIgnored(ctx, root)
		}
		skippedIgnored, err = walkSearchFiles(ctx, root, ignored, func(rel, _ string) error {
			if globMatch(rel, pat) {
				files = append(files, rel)
				if len(files) > maxGlobResults {
					return errWalkStopped
				}
			}
			return nil
		})
	} else if globMatch(filepath.ToSlash(st.Name()), pat) {
		files = append(files, filepath.ToSlash(st.Name()))
	}
	if err != nil && !errors.Is(err, errWalkStopped) {
		return "", fmt.Errorf("glob: %w", err)
	}

	truncated := len(files) > maxGlobResults
	if truncated {
		files = files[:maxGlobResults]
	}
	sort.Strings(files)
	if len(files) == 0 {
		return noMatches(skippedIgnored), nil
	}
	out := strings.Join(files, "\n")
	if truncated {
		out += fmt.Sprintf("\n... truncated at %d files", maxGlobResults)
	}
	return t.ws.truncate(out), nil
}

// validateGlobPattern reports an error if pat contains a malformed segment
// (for example an unterminated character class).
func validateGlobPattern(pat string) error {
	for _, seg := range strings.Split(pat, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("invalid pattern %q: %v", pat, err)
		}
	}
	return nil
}

// globMatch reports whether the '/'-separated path p matches the '/'-separated
// pattern pat. A "**" segment spans zero or more path segments (so "**/*.go"
// also matches files directly under the search root); "*" and "?" match
// within a single segment using path.Match semantics (including [classes]).
// Matching is case-insensitive on every platform so the tool behaves
// identically on case-insensitive filesystems (Windows, macOS) and Linux.
func globMatch(p, pat string) bool {
	return globSegments(strings.Split(p, "/"), strings.Split(pat, "/"))
}

func globSegments(p, pat []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			for len(rest) > 0 && rest[0] == "**" {
				rest = rest[1:] // collapse consecutive "**"
			}
			if len(rest) == 0 {
				return true // trailing "**" matches everything remaining
			}
			for i := 0; i <= len(p); i++ {
				if globSegments(p[i:], rest) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 || !segmentMatch(p[0], pat[0]) {
			return false
		}
		p, pat = p[1:], pat[1:]
	}
	return len(p) == 0
}

func segmentMatch(name, seg string) bool {
	ok, err := path.Match(strings.ToLower(seg), strings.ToLower(name))
	return err == nil && ok
}
