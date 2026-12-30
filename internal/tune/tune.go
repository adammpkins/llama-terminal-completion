// Package tune reads the agent's audit log (the JSONL file the CLI appends
// every tool call to) and suggests additions to a role's system prompt from
// recurring failure patterns. It only suggests: it never changes anything and
// never calls a model.
package tune

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Finding is one recurring pattern in the audit log, with the sentence
// proposed for the system prompt.
type Finding struct {
	ID      string // stable, e.g. "edit-not-unique"
	Count   int
	Example string // at most 160 bytes, one line
	Advice  string // the sentence proposed for the system prompt
}

// Stable finding IDs.
const (
	idUnknownTool   = "unknown-tool"
	idTextCall      = "text-call"
	idEditNotUnique = "edit-not-unique"
	idEditNotFound  = "edit-not-found"
	idBadArguments  = "bad-arguments"
	idFileMissing   = "file-missing"
	idLoop          = "loop"
	idTooManySteps  = "too-many-steps"
	idBlocked       = "blocked"
	prefixDeclined  = "declined:"
)

// marker introduces the learned section that Propose appends to a system
// prompt.
const marker = "# Learned from your own runs"

// minOccurrences is how many times a pattern must occur before it becomes a
// finding.
const minOccurrences = 3

// maxExampleBytes caps Finding.Example.
const maxExampleBytes = 160

// row is one line of the audit log. Fields the analyzer does not need
// (result, usage, model, agent, ...) are ignored by json.Unmarshal.
type row struct {
	Time     string `json:"time"`
	Tool     string `json:"tool"`
	Args     string `json:"args"`
	Decision string `json:"decision"`
	Error    string `json:"error"`
}

// Analyze scans the audit log r and returns the findings that occurred at
// least minOccurrences times, most frequent first (ties by ID). Rows with a
// time before since are ignored; a zero since means no filtering. Broken
// lines (not valid JSON, unparsable time, or no tool name) are skipped. Lines
// may be megabytes long. Each row counts for at most one finding.
func Analyze(r io.Reader, since time.Time) ([]Finding, error) {
	counts := map[string]int{}
	examples := map[string]string{}
	invented := map[string]bool{}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rw row
		if err := json.Unmarshal([]byte(line), &rw); err != nil {
			continue // broken line
		}
		t, err := time.Parse(time.RFC3339, rw.Time)
		if err != nil || rw.Tool == "" {
			continue // broken line
		}
		if !since.IsZero() && t.Before(since) {
			continue
		}
		id, ok := classify(rw)
		if !ok {
			continue
		}
		if id == idUnknownTool {
			invented[rw.Tool] = true
		}
		if counts[id] == 0 {
			examples[id] = exampleOf(rw)
		}
		counts[id]++
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("tune: read audit log: %w", err)
	}

	out := make([]Finding, 0, len(counts))
	for id, n := range counts {
		if n < minOccurrences {
			continue
		}
		out = append(out, Finding{ID: id, Count: n, Example: examples[id], Advice: adviceFor(id, invented)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// classify reports which finding a row counts for, if any. The order is the
// priority when a row could match more than one pattern.
func classify(rw row) (string, bool) {
	switch {
	case rw.Tool == "task_metrics" && strings.HasPrefix(rw.Error, "loop_stopped") && mentions(rw.Error, "max iterations"):
		return idTooManySteps, true
	case rw.Tool == "task_metrics" && strings.HasPrefix(rw.Error, "loop_stopped"):
		return idLoop, true
	case rw.Decision == "blocked":
		return idBlocked, true
	case rw.Decision == "declined":
		return prefixDeclined + rw.Tool, true
	case rw.Decision == "unknown_tool":
		return idUnknownTool, true
	case rw.Decision == "text_call":
		return idTextCall, true
	case rw.Decision == "error":
		// The lines below the first can quote the file, whose words say nothing
		// about the error.
		first, _, _ := strings.Cut(rw.Error, "\n")
		switch {
		case rw.Tool == "edit_file" && mentions(first, "unique", "multiple", "matches"):
			return idEditNotUnique, true
		case rw.Tool == "edit_file" && mentions(first, "not found"):
			return idEditNotFound, true
		case mentions(rw.Error, "invalid arguments", "schema", "malformed"):
			return idBadArguments, true
		case (rw.Tool == "read_file" || rw.Tool == "list_dir") && mentions(rw.Error, "no such file", "cannot find", "does not exist"):
			return idFileMissing, true
		}
	}
	return "", false
}

// mentions reports whether s contains any of subs, ignoring case.
func mentions(s string, subs ...string) bool {
	s = strings.ToLower(s)
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// adviceFor builds the system-prompt sentence for a finding ID.
func adviceFor(id string, invented map[string]bool) string {
	switch {
	case strings.HasPrefix(id, prefixDeclined):
		return fmt.Sprintf("The user often declines %s; explain why it is needed before calling it, and prefer another way when there is one.",
			strings.TrimPrefix(id, prefixDeclined))
	case id == idUnknownTool:
		names := make([]string, 0, len(invented))
		for n := range invented {
			names = append(names, n)
		}
		sort.Strings(names)
		shown, extra := names, 0
		if len(names) > 3 {
			shown, extra = names[:3], len(names)-3
		}
		namesPart := strings.Join(shown, ", ")
		if extra > 0 {
			namesPart += fmt.Sprintf(" (and %d more)", extra)
		}
		return "Call only tools that are offered to you; invented tools seen in the log: " + namesPart + "."
	case id == idTextCall:
		return "Make tool calls through the tool interface; never write them as text in the answer."
	case id == idEditNotUnique:
		return "Include more surrounding lines in edits so the old text matches exactly one place."
	case id == idEditNotFound:
		return "Read the file again right before editing it, so the old text matches the current content."
	case id == idBadArguments:
		return "Send valid JSON with every required field; check the tool's parameter schema before calling."
	case id == idFileMissing:
		return "Check paths with list_dir or glob before reading a file."
	case id == idLoop:
		return "Stop repeating a call that gave the same result; change the approach instead."
	case id == idTooManySteps:
		return "Send several independent tool calls in one answer, such as reading all files you need, and finish as soon as the task is done; runs ended at the step limit."
	case id == idBlocked:
		return "Do not retry what a rule blocks; say what was blocked."
	}
	return ""
}

// exampleOf picks the text shown in Finding.Example: the error when there is
// one, else the arguments, else the tool name.
func exampleOf(rw row) string {
	s := rw.Error
	if s == "" {
		s = rw.Args
	}
	if s == "" {
		s = rw.Tool
	}
	return clip(oneLine(s))
}

// oneLine folds newlines and tabs of s into spaces.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return s
}

// clip shortens b to at most maxExampleBytes without splitting a UTF-8 rune.
func clip(b string) string {
	if len(b) <= maxExampleBytes {
		return b
	}
	cut := maxExampleBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return b[:cut]
}

// Propose returns system with a "# Learned from your own runs" section
// holding one "- advice" line per finding, appended after the existing prompt
// and separated from it by a blank line. An existing section is replaced, not
// doubled; text before it is untouched. With no findings the section is
// removed if present, and a prompt without a section is returned unchanged.
// The second return value is the findings written into the proposed prompt
// (nil when there are none).
func Propose(system string, f []Finding) (string, []Finding) {
	prefix, suffix, had := splitSection(system)
	if len(f) == 0 {
		if !had {
			return system, nil
		}
		// Trim the separator whitespace left behind, so proposing and then
		// clearing the findings returns the original prompt exactly.
		return strings.TrimRight(joinParts(prefix, suffix), " \t\r\n"), nil
	}
	base := joinParts(prefix, suffix)
	var b strings.Builder
	if p := strings.TrimRight(base, " \t\r\n"); p != "" {
		b.WriteString(p)
		b.WriteString("\n\n")
	}
	b.WriteString(marker)
	for _, fd := range f {
		b.WriteString("\n- ")
		b.WriteString(fd.Advice)
	}
	return b.String(), f
}

// splitSection splits s around the marker line and the "- " lines directly
// after it, returning the text before and after the section. ok is false when
// s has no marker line.
func splitSection(s string) (prefix, suffix string, ok bool) {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != marker {
			continue
		}
		j := i + 1
		for j < len(lines) && strings.HasPrefix(lines[j], "- ") {
			j++
		}
		return strings.Join(lines[:i], "\n"), strings.Join(lines[j:], "\n"), true
	}
	return s, "", false
}

// joinParts recombines the text around a removed section.
func joinParts(prefix, suffix string) string {
	if suffix == "" {
		return prefix
	}
	return prefix + "\n" + suffix
}
