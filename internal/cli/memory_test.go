package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/memory"
)

// runMemory runs `lt memory <args...>` in the sandbox and returns its stdout.
func runMemory(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	rootCmd.SetOut(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil) })
	rootCmd.SetErr(io.Discard)
	t.Cleanup(func() { rootCmd.SetErr(nil) })
	rootCmd.SetArgs(append([]string{"memory"}, args...))
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	err := rootCmd.Execute()
	return out.String(), err
}

// resetMemoryFlags restores the package-level flag variables after a test,
// because pflag keeps a bound variable's value when the flag is not repeated.
func resetMemoryFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { memoryJSON, memoryKind, memoryYes = false, "decision", false })
}

// storePath returns the store file path of the sandbox's project folder.
func storePath(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(cwd)
	if err != nil {
		t.Fatal(err)
	}
	return store.Path()
}

// seedStore writes the given entries to the project's store file.
func seedStore(t *testing.T, es []memory.Entry) {
	t.Helper()
	data, err := json.Marshal(es)
	if err != nil {
		t.Fatal(err)
	}
	put(t, storePath(t), string(data))
}

// readStore parses the project's store file.
func readStore(t *testing.T) []memory.Entry {
	t.Helper()
	data, err := os.ReadFile(storePath(t))
	if err != nil {
		t.Fatal(err)
	}
	var es []memory.Entry
	if err := json.Unmarshal(data, &es); err != nil {
		t.Fatal(err)
	}
	return es
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

var addedRe = regexp.MustCompile(`^Added ([0-9a-f]{8}) \[(\w+)\]: (.*)$`)

const emptyListWant = "No notes yet.\n" +
	"Add one with 'lt memory add \"text\"'; agent runs add their own with the remember tool.\n"

func TestMemoryCmdListEmpty(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	out, err := runMemory(t)
	if err != nil {
		t.Fatal(err)
	}
	if out != emptyListWant {
		t.Errorf("lt memory on an empty store = %q, want %q", out, emptyListWant)
	}
	if _, err := os.Stat(storePath(t)); !os.IsNotExist(err) {
		t.Errorf("listing must not create the store file: stat err = %v", err)
	}
}

func TestMemoryCmdListSeeded(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	seedStore(t, []memory.Entry{
		{ID: "bbbbbbbb33334444", Kind: memory.KindDecision, Text: "We store dates in UTC.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-02T09:00:00Z"), UpdatedAt: mustTime(t, "2026-01-02T09:00:00Z")},
		{ID: "aaaaaaaa11112222", Kind: memory.KindFact, Text: "The build needs Go 1.25.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-03T10:00:00Z"), UpdatedAt: mustTime(t, "2026-01-03T10:00:00Z")},
	})
	want := "aaaaaaaa  fact      2026-01-03  The build needs Go 1.25.\n" +
		"bbbbbbbb  decision  2026-01-02  We store dates in UTC.\n"
	for _, args := range [][]string{{}, {"list"}} {
		out, err := runMemory(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if out != want {
			t.Errorf("lt memory %v = %q, want %q", args, out, want)
		}
	}
}

func TestMemoryCmdListJSON(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	es := []memory.Entry{
		{ID: "bbbbbbbb33334444", Kind: memory.KindDecision, Text: "We store dates in UTC.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-02T09:00:00Z"), UpdatedAt: mustTime(t, "2026-01-02T09:00:00Z")},
		{ID: "aaaaaaaa11112222", Kind: memory.KindFact, Text: "The build needs Go 1.25.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-03T10:00:00Z"), UpdatedAt: mustTime(t, "2026-01-03T10:00:00Z")},
	}
	seedStore(t, es)
	out, err := runMemory(t, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []memory.Entry
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json output is not a JSON array of entries: %v\n%s", err, out)
	}
	want := []memory.Entry{es[1], es[0]} // newest UpdatedAt first
	if !reflect.DeepEqual(got, want) {
		t.Errorf("--json entries = %+v, want %+v", got, want)
	}
}

func TestMemoryCmdListJSONEmpty(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	if out, err := runMemory(t, "list", "--json"); err != nil || out != "[]\n" {
		t.Errorf("empty list as JSON = %q, %v", out, err)
	}
}

func TestMemoryCmdAdd(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	out, err := runMemory(t, "add", "We store dates in UTC.")
	if err != nil {
		t.Fatal(err)
	}
	m := addedRe.FindStringSubmatch(strings.TrimSuffix(out, "\n"))
	if m == nil || m[2] != "decision" || m[3] != "We store dates in UTC." {
		t.Fatalf("lt memory add output = %q", out)
	}
	got := readStore(t)
	if len(got) != 1 || got[0].ID[:8] != m[1] || got[0].Kind != memory.KindDecision ||
		got[0].Text != "We store dates in UTC." || got[0].Source != "user" ||
		!regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got[0].ID) {
		t.Errorf("stored entry = %+v", got)
	}
	list, err := runMemory(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(list, m[1]+"  decision  ") || !strings.Contains(list, "We store dates in UTC.") {
		t.Errorf("the new note is missing from the list:\n%s", list)
	}
}

func TestMemoryCmdAddRedactsSecrets(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	out, err := runMemory(t, "add", "The deploy token is password=hunter2secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "Warning: the text contained a secret and was redacted.\n") {
		t.Errorf("add did not announce the redaction:\n%s", out)
	}
	if strings.Contains(out, "hunter2secret") {
		t.Errorf("the secret leaked into the output:\n%s", out)
	}
	got := readStore(t)
	if len(got) != 1 || got[0].Text != "The deploy token is password=[redacted]" {
		t.Errorf("stored entry = %+v", got)
	}
}

func TestMemoryCmdAddAlreadyKnown(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	first, err := runMemory(t, "add", "Tabs, not spaces.")
	if err != nil {
		t.Fatal(err)
	}
	m := addedRe.FindStringSubmatch(strings.TrimSuffix(first, "\n"))
	if m == nil {
		t.Fatalf("first add output = %q", first)
	}
	second, err := runMemory(t, "add", "tabs,  NOT spaces.")
	if err != nil {
		t.Fatal(err)
	}
	want := "Already known, refreshed " + m[1] + " [decision]: Tabs, not spaces.\n"
	if second != want {
		t.Errorf("second add = %q, want %q", second, want)
	}
	if got := readStore(t); len(got) != 1 {
		t.Errorf("an identical note must not duplicate the entry: %+v", got)
	}
}

func TestMemoryCmdAddKindsAndErrors(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	out, err := runMemory(t, "add", "--kind", "fix", "The export breaks on Windows paths.")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[fix]: The export breaks on Windows paths.") {
		t.Errorf("--kind fix output = %q", out)
	}
	if _, err := runMemory(t, "add", "--kind", "bogus", "text"); err == nil || !strings.Contains(err.Error(), `unknown kind "bogus"`) {
		t.Errorf("bad kind: err = %v", err)
	}
	memoryKind = "decision" // pflag keeps the bound value when --kind is not repeated
	if _, err := runMemory(t, "add", "   "); err == nil || !strings.Contains(err.Error(), "text must not be blank") {
		t.Errorf("blank text: err = %v", err)
	}
}

func TestMemoryCmdSearch(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	seedStore(t, []memory.Entry{
		{ID: "cccccccc55556666", Kind: memory.KindDecision, Text: "The store uses UTC dates everywhere.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-05T08:00:00Z"), UpdatedAt: mustTime(t, "2026-01-05T08:00:00Z")},
		{ID: "dddddddd77778888", Kind: memory.KindFact, Text: "Dates are stored in UTC.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-04T08:00:00Z"), UpdatedAt: mustTime(t, "2026-01-04T08:00:00Z")},
	})
	out, err := runMemory(t, "search", "utc dates")
	if err != nil {
		t.Fatal(err)
	}
	// The shorter document scores higher, so it comes first.
	want := "dddddddd  fact      2026-01-04  Dates are stored in UTC.\n" +
		"cccccccc  decision  2026-01-05  The store uses UTC dates everywhere.\n"
	if out != want {
		t.Errorf("search output = %q, want %q", out, want)
	}
	out, err = runMemory(t, "search", "zebra")
	if err != nil {
		t.Fatal(err)
	}
	if out != `No notes match "zebra".`+"\n" {
		t.Errorf("no-match search = %q", out)
	}
}

func TestMemoryCmdForget(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	seedStore(t, []memory.Entry{
		{ID: "aaaaaaaa11112222", Kind: memory.KindFact, Text: "The build needs Go 1.25.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-03T10:00:00Z"), UpdatedAt: mustTime(t, "2026-01-03T10:00:00Z")},
		{ID: "bbbbbbbb33334444", Kind: memory.KindDecision, Text: "We store dates in UTC.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-02T09:00:00Z"), UpdatedAt: mustTime(t, "2026-01-02T09:00:00Z")},
	})
	out, err := runMemory(t, "forget", "aaaa") // unique prefix
	if err != nil {
		t.Fatal(err)
	}
	if out != "Forgot aaaaaaaa [fact]: The build needs Go 1.25.\n" {
		t.Errorf("forget by prefix = %q", out)
	}
	if got := readStore(t); len(got) != 1 || got[0].ID != "bbbbbbbb33334444" {
		t.Errorf("remaining entries = %+v", got)
	}
	if _, err := runMemory(t, "forget", "bbbbbbbb33334444"); err != nil { // full id
		t.Errorf("forget by full id: %v", err)
	}
	if got := readStore(t); len(got) != 0 {
		t.Errorf("entries after clearing the last one = %+v", got)
	}
	if _, err := runMemory(t, "forget", "ffff"); err == nil || !strings.Contains(err.Error(), `no memory entry with id "ffff"`) {
		t.Errorf("unknown id: err = %v", err)
	}
	seedStore(t, []memory.Entry{
		{ID: "eeeeeeee11112222", Kind: memory.KindTask, Text: "Write the docs.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-01T00:00:00Z"), UpdatedAt: mustTime(t, "2026-01-01T00:00:00Z")},
		{ID: "eeeeeeee33334444", Kind: memory.KindTask, Text: "Ship the release.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-01T00:00:00Z"), UpdatedAt: mustTime(t, "2026-01-01T00:00:00Z")},
	})
	if _, err := runMemory(t, "forget", "eeee"); err == nil || !strings.Contains(err.Error(), "ambiguous id prefix") {
		t.Errorf("ambiguous prefix: err = %v", err)
	}
}

func TestMemoryCmdClear(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	if out, err := runMemory(t, "clear"); err != nil || out != "No notes to clear.\n" {
		t.Fatalf("clear on an empty store = %q, %v", out, err)
	}
	seedStore(t, []memory.Entry{
		{ID: "aaaaaaaa11112222", Kind: memory.KindFact, Text: "The build needs Go 1.25.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-03T10:00:00Z"), UpdatedAt: mustTime(t, "2026-01-03T10:00:00Z")},
		{ID: "bbbbbbbb33334444", Kind: memory.KindDecision, Text: "We store dates in UTC.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-02T09:00:00Z"), UpdatedAt: mustTime(t, "2026-01-02T09:00:00Z")},
	})

	old := memoryConfirm
	defer func() { memoryConfirm = old }()

	var asked string
	memoryConfirm = func(q string) bool { asked = q; return false }
	out, err := runMemory(t, "clear")
	if err != nil || out != "Kept the notes.\n" {
		t.Fatalf("declined clear = %q, %v", out, err)
	}
	if asked != "Remove all 2 notes? [y/N]: " {
		t.Errorf("question = %q", asked)
	}
	if got := readStore(t); len(got) != 2 {
		t.Errorf("declining must keep the notes: %+v", got)
	}

	memoryConfirm = func(string) bool { return true }
	out, err = runMemory(t, "clear")
	if err != nil || out != "Cleared 2 notes.\n" {
		t.Fatalf("confirmed clear = %q, %v", out, err)
	}
	if _, err := os.Stat(storePath(t)); !os.IsNotExist(err) {
		t.Errorf("the store file must be gone after a clear: stat err = %v", err)
	}

	seedStore(t, []memory.Entry{
		{ID: "cccccccc55556666", Kind: memory.KindSession, Text: "Fixed the login flow.", Source: "user",
			CreatedAt: mustTime(t, "2026-01-06T12:00:00Z"), UpdatedAt: mustTime(t, "2026-01-06T12:00:00Z")},
	})
	memoryConfirm = func(string) bool { t.Error("clear --yes must not ask"); return false }
	out, err = runMemory(t, "clear", "--yes")
	if err != nil || out != "Cleared 1 notes.\n" {
		t.Fatalf("clear --yes = %q, %v", out, err)
	}
	if _, err := os.Stat(storePath(t)); !os.IsNotExist(err) {
		t.Errorf("the store file must be gone after clear --yes: stat err = %v", err)
	}
}

func TestMemoryCmdPath(t *testing.T) {
	agentSandbox(t)
	resetMemoryFlags(t)
	out, err := runMemory(t, "path")
	if err != nil {
		t.Fatal(err)
	}
	if out != storePath(t)+"\n" {
		t.Errorf("lt memory path = %q, want %q", out, storePath(t)+"\n")
	}
	if !strings.HasSuffix(filepath.Base(storePath(t)), ".json") {
		t.Errorf("store file name = %q", storePath(t))
	}
}
