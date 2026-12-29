package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// useConfigDir points configDirFunc at dir for the rest of the test.
func useConfigDir(t *testing.T, dir string) {
	t.Helper()
	old := configDirFunc
	configDirFunc = func() (string, error) { return dir, nil }
	t.Cleanup(func() { configDirFunc = old })
}

// openStore points the store at a fresh temp config dir and opens root.
func openStore(t *testing.T, root string) (*Store, string) {
	t.Helper()
	cfg := t.TempDir()
	useConfigDir(t, cfg)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return s, cfg
}

// seqClock makes each call to nowFunc advance by step from start. It is safe
// for concurrent use.
func seqClock(t *testing.T, start time.Time, step time.Duration) {
	t.Helper()
	var (
		mu sync.Mutex
		i  int
	)
	old := nowFunc
	nowFunc = func() time.Time {
		mu.Lock()
		ts := start.Add(time.Duration(i) * step)
		i++
		mu.Unlock()
		return ts
	}
	t.Cleanup(func() { nowFunc = old })
}

// fixClock freezes nowFunc at ts.
func fixClock(t *testing.T, ts string) {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatal(err)
	}
	seqClock(t, parsed, 0)
}

func setGoos(t *testing.T, goos string) {
	t.Helper()
	old := goosFunc
	goosFunc = func() string { return goos }
	t.Cleanup(func() { goosFunc = old })
}

func ids(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

func hasID(es []Entry, id string) bool {
	for _, e := range es {
		if e.ID == id {
			return true
		}
	}
	return false
}

func TestFileNameFor(t *testing.T) {
	winSum := sha256.Sum256([]byte("c:/users/dev/myproj"))
	wantWin := "myproj-" + hex.EncodeToString(winSum[:4]) + ".json"
	if got := fileNameFor("C:/Users/dev/MyProj", true); got != wantWin {
		t.Errorf("windows name = %q, want %q", got, wantWin)
	}
	// Different letter case spells the same file on Windows.
	if got := fileNameFor("c:/USERS/dev/MYPROJ", true); got != wantWin {
		t.Errorf("case-folded name = %q, want %q", got, wantWin)
	}
	// Off Windows the case is kept and the hash differs.
	posixSum := sha256.Sum256([]byte("C:/Users/dev/MyProj"))
	wantPosix := "MyProj-" + hex.EncodeToString(posixSum[:4]) + ".json"
	if got := fileNameFor("C:/Users/dev/MyProj", false); got != wantPosix {
		t.Errorf("posix name = %q, want %q", got, wantPosix)
	}
	if wantPosix == wantWin {
		t.Error("windows and posix names must differ")
	}
	// Invalid file-name characters become dashes.
	badSum := sha256.Sum256([]byte("/tmp/a:b*c?"))
	wantBad := "a-b-c-" + hex.EncodeToString(badSum[:4]) + ".json"
	if got := fileNameFor("/tmp/a:b*c?", false); got != wantBad {
		t.Errorf("sanitized name = %q, want %q", got, wantBad)
	}
}

func TestOpenPathAndWindowsCase(t *testing.T) {
	s, cfg := openStore(t, filepath.Join(t.TempDir(), "proj"))
	setGoos(t, "windows")
	wantDir := filepath.Join(cfg, "lt", "memory")
	if !strings.HasPrefix(s.path, wantDir+string(filepath.Separator)) {
		t.Errorf("path %q not under %q", s.path, wantDir)
	}
	if !strings.HasSuffix(s.path, ".json") {
		t.Errorf("path %q does not end in .json", s.path)
	}
	// The same project spelled with different letter cases maps to one file.
	p1, err := storeFile(`C:\Users\dev\MyProj`)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := storeFile(`C:\Users\dev\myproj`)
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Errorf("case variants differ: %q vs %q", p1, p2)
	}
	if m := regexp.MustCompile(`-[0-9a-f]{8}\.json$`).FindString(p1); m == "" {
		t.Errorf("path %q lacks the 8-hex suffix", p1)
	}
}

func TestOpenConfigDirError(t *testing.T) {
	old := configDirFunc
	configDirFunc = func() (string, error) { return "", errors.New("no config dir") }
	t.Cleanup(func() { configDirFunc = old })
	if _, err := Open("x"); err == nil || !strings.Contains(err.Error(), "user config dir") {
		t.Errorf("err = %v", err)
	}
}

func TestAddListForget(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	fixClock(t, "2026-01-02T03:04:05Z")
	e1, isNew, err := s.Add(KindFact, "Use 4-space indent in this repo", "user")
	if err != nil || !isNew {
		t.Fatalf("add: %v, isNew=%v", err, isNew)
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if e1.Kind != KindFact || e1.Text != "Use 4-space indent in this repo" || e1.Source != "user" ||
		!e1.CreatedAt.Equal(want) || !e1.UpdatedAt.Equal(want) {
		t.Errorf("entry = %+v", e1)
	}
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(e1.ID) {
		t.Errorf("id %q is not 16 hex chars", e1.ID)
	}

	fixClock(t, "2026-01-02T03:05:00Z")
	e2, isNew, err := s.Add(KindDecision, "Adopt Go modules for deps", "")
	if err != nil || !isNew {
		t.Fatalf("add: %v, isNew=%v", err, isNew)
	}
	if e2.Source != "" {
		t.Errorf("empty source should stay empty, got %q", e2.Source)
	}

	es := s.List()
	if len(es) != 2 || es[0].ID != e2.ID || es[1].ID != e1.ID {
		t.Errorf("list order = %v", ids(es))
	}

	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"created_at"`, `"updated_at"`, `"kind": "decision"`} {
		if !strings.Contains(string(data), field) {
			t.Errorf("file missing %s: %s", field, data)
		}
	}

	if err := s.Forget(e1.ID); err != nil {
		t.Fatal(err)
	}
	es = s.List()
	if len(es) != 1 || es[0].ID != e2.ID {
		t.Errorf("after forget list = %v", ids(es))
	}
	if err := s.Forget(e1.ID); err == nil {
		t.Error("forgetting a missing id must fail")
	}

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(s.path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
		}
		di, err := os.Stat(filepath.Dir(s.path))
		if err != nil {
			t.Fatal(err)
		}
		if di.Mode().Perm() != 0o700 {
			t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
		}
	}
}

func TestAddValidationAndCleaning(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	fixClock(t, "2026-01-02T03:04:05Z")

	if _, _, err := s.Add(Kind("opinion"), "text", ""); err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Errorf("unknown kind: err = %v", err)
	}
	for _, blank := range []string{"", "   ", "\n\t "} {
		if _, _, err := s.Add(KindFact, blank, ""); err == nil || !strings.Contains(err.Error(), "blank") {
			t.Errorf("blank %q: err = %v", blank, err)
		}
	}

	e, isNew, err := s.Add(KindFact, "  Hello\t\tWORLD\n\n  ", "")
	if err != nil || !isNew || e.Text != "Hello WORLD" {
		t.Errorf("cleaning: %+v, %v", e, err)
	}

	long, _, err := s.Add(KindFact, strings.Repeat("a", 1005), "")
	if err != nil || len(long.Text) != 1000 {
		t.Errorf("cap: len=%d, %v", len(long.Text), err)
	}
	multi, _, err := s.Add(KindFact, strings.Repeat("é", 502), "")
	if err != nil || len(multi.Text) != 1000 || multi.Text != strings.Repeat("é", 500) {
		t.Errorf("rune-boundary cap: len=%d text=%q", len(multi.Text), multi.Text)
	}

	red, _, err := s.Add(KindFix, "key is sk-abcdefghijklmnopqrstuvwxyz", "")
	if err != nil || red.Text != "key is [redacted]" {
		t.Errorf("redaction: %+v, %v", red, err)
	}
}

func TestAddDuplicateRefreshesOnlyUpdatedAt(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	fixClock(t, "2026-01-02T03:04:05Z")
	e1, isNew, err := s.Add(KindFact, "Use tabs here", "agent")
	if err != nil || !isNew {
		t.Fatal(err)
	}
	fixClock(t, "2026-01-02T09:00:00Z")
	e2, isNew, err := s.Add(KindDecision, "use TABS  here", "user")
	if err != nil || isNew {
		t.Fatalf("duplicate: %+v, isNew=%v, %v", e2, isNew, err)
	}
	if e2.ID != e1.ID {
		t.Errorf("duplicate returned a different id: %q vs %q", e2.ID, e1.ID)
	}
	if e2.Kind != KindFact || e2.Text != "Use tabs here" || e2.Source != "agent" || !e2.CreatedAt.Equal(base) {
		t.Errorf("only UpdatedAt may change: %+v", e2)
	}
	if !e2.UpdatedAt.Equal(time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("UpdatedAt = %v", e2.UpdatedAt)
	}
	if es := s.List(); len(es) != 1 {
		t.Errorf("duplicate added a second entry: %v", ids(es))
	}
}

func TestRedact(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"key=sk-abcdefghijklmnopqrstuvwxyz", "key=[redacted]"},
		{"ghp_" + strings.Repeat("a", 36), "[redacted]"},
		{"gho_" + strings.Repeat("b", 16), "[redacted]"},
		{"github_pat_" + strings.Repeat("c", 20), "[redacted]"},
		{"AKIAIOSFODNN7EXAMPLE", "[redacted]"},
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig", "Authorization: [redacted]"},
		{"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----", "[redacted]"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaA\n-----END OPENSSH PRIVATE KEY-----", "[redacted]"},
		{"password=hunter2", "password=[redacted]"},
		{"token: abc123", "token: [redacted]"},
		{"DB_PASSWORD = s3cr3t-value", "DB_PASSWORD = [redacted]"},
		{"api_key:xyz", "api_key:[redacted]"},
		{`{"password": "correct horse", "n": 1}`, `{"password": [redacted], "n": 1}`},
		{"X-Api-Key: xyz", "X-Api-Key: [redacted]"},
		{"AWS_SECRET_ACCESS_KEY=wJalrXUtn", "AWS_SECRET_ACCESS_KEY=[redacted]"},
		{"the token count is 5", "the token count is 5"},
		{"sk-abc123", "sk-abc123"},
		{"Bearer short", "Bearer short"},
		{"ghp_short", "ghp_short"},
		{"AKIA123", "AKIA123"},
		{"-----BEGIN PUBLIC KEY-----\nabc\n-----END PUBLIC KEY-----", "-----BEGIN PUBLIC KEY-----\nabc\n-----END PUBLIC KEY-----"},
		{"tokenizer=fast", "tokenizer=fast"},
		{"secretly fine", "secretly fine"},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEvictionOrder(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seqClock(t, base, time.Second)

	var factIDs []string
	addFact := func(n int) {
		e, _, err := s.Add(KindFact, "fact number "+strconv.Itoa(n), "")
		if err != nil {
			t.Fatal(err)
		}
		factIDs = append(factIDs, e.ID)
	}
	for n := 1; n <= 499; n++ {
		addFact(n)
	}
	d1, _, err := s.Add(KindDecision, "always keep decisions", "")
	if err != nil {
		t.Fatal(err)
	}
	for n := 500; n <= 501; n++ {
		addFact(n)
	}

	es := s.List()
	if len(es) != maxEntries {
		t.Fatalf("len = %d, want %d", len(es), maxEntries)
	}
	if !hasID(es, d1.ID) {
		t.Error("the decision was evicted although facts were older")
	}
	if hasID(es, factIDs[0]) || hasID(es, factIDs[1]) {
		t.Error("the two oldest facts must be evicted first")
	}
	if !hasID(es, factIDs[2]) {
		t.Error("the third-oldest fact must survive")
	}
	if es[0].ID != factIDs[500] {
		t.Errorf("newest entry first: got %q", es[0].Text)
	}

	// With only decisions left, the oldest decision goes first.
	s2, _ := openStore(t, filepath.Join(t.TempDir(), "proj2"))
	seqClock(t, base, time.Second)
	var decIDs [500]string
	for i := range decIDs {
		e, _, err := s2.Add(KindDecision, "decision number "+strconv.Itoa(i), "")
		if err != nil {
			t.Fatal(err)
		}
		decIDs[i] = e.ID
	}
	last, _, err := s2.Add(KindDecision, "decision number last", "")
	if err != nil {
		t.Fatal(err)
	}
	es = s2.List()
	if len(es) != maxEntries {
		t.Fatalf("len = %d, want %d", len(es), maxEntries)
	}
	if hasID(es, decIDs[0]) {
		t.Error("oldest decision must go once only decisions remain")
	}
	if !hasID(es, last.ID) || !hasID(es, decIDs[499]) {
		t.Error("newest decisions must survive")
	}
}

func TestTwoStoresOnePath(t *testing.T) {
	cfg := t.TempDir()
	useConfigDir(t, cfg)
	root := filepath.Join(t.TempDir(), "proj")
	s1, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	fixClock(t, "2026-01-02T03:04:05Z")
	for i, st := range []*Store{s1, s2, s1, s2} {
		if _, _, err := st.Add(KindFact, "note "+string(rune('a'+i)), ""); err != nil {
			t.Fatal(err)
		}
	}
	es := s1.List()
	if len(es) != 4 {
		t.Fatalf("two stores lost entries: %v", ids(es))
	}

	// Concurrent adds through two stores of the same project.
	root2 := filepath.Join(t.TempDir(), "proj2")
	a, err := Open(root2)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(root2)
	if err != nil {
		t.Fatal(err)
	}
	seqClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Millisecond)
	var wg sync.WaitGroup
	addBatch := func(s *Store, prefix string) {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			if _, _, err := s.Add(KindFact, prefix+"-"+strconv.Itoa(i), ""); err != nil {
				t.Error(err)
				return
			}
		}
	}
	wg.Add(2)
	go addBatch(a, "ga")
	go addBatch(b, "gb")
	wg.Wait()
	if es := a.List(); len(es) != 50 {
		t.Errorf("concurrent adds lost entries: %d, want 50", len(es))
	}
}

func TestCorruptFileIsErrorNeverOverwritten(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	fixClock(t, "2026-01-02T03:04:05Z")
	if _, _, err := s.Add(KindFact, "keep me", ""); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("not json {")
	if err := os.WriteFile(s.path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(KindFact, "new", ""); err == nil {
		t.Error("Add on a corrupt file must fail")
	}
	if err := s.Forget("x"); err == nil {
		t.Error("Forget on a corrupt file must fail")
	}
	if es := s.List(); es != nil {
		t.Errorf("List on a corrupt file = %v, want nil", ids(es))
	}
	if hits := s.Search("keep", 5); hits != nil {
		t.Errorf("Search on a corrupt file = %v, want nil", ids(hits))
	}
	if p := s.Prompt("", 1000); p != "" {
		t.Errorf("Prompt on a corrupt file = %q, want empty", p)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(corrupt) {
		t.Errorf("corrupt file was overwritten: %s", data)
	}
}

func TestSearchBM25(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seqClock(t, base, time.Minute)
	e1, _, err := s.Add(KindFact, "the quick brown fox jumps over the lazy dog", "")
	if err != nil {
		t.Fatal(err)
	}
	e2, _, err := s.Add(KindFact, "quick quick brown fox", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(KindFact, "lazy dog sleeps", ""); err != nil {
		t.Fatal(err)
	}

	hits := s.Search("quick fox", 10)
	if len(hits) != 2 || hits[0].ID != e2.ID || hits[1].ID != e1.ID {
		t.Errorf("order = %v, want [%s %s]", texts(hits), e2.ID, e1.ID)
	}
	// e2 mentions "quick" twice in a shorter document, so it must beat e1.

	if hits := s.Search("quick zebra", 10); len(hits) != 2 {
		t.Errorf("unmatched query words must not add entries: %v", texts(hits))
	}
	if hits := s.Search("zebra", 10); hits != nil {
		t.Errorf("no-hit query = %v, want nil", texts(hits))
	}
	if hits := s.Search("a o u", 10); hits != nil {
		t.Errorf("short-word-only query = %v, want nil", texts(hits))
	}
	if hits := s.Search("quick fox", 0); hits != nil {
		t.Errorf("k=0 = %v, want nil", texts(hits))
	}
	if hits := s.Search("quick fox", 1); len(hits) != 1 || hits[0].ID != e2.ID {
		t.Errorf("k=1 = %v", texts(hits))
	}
	if hits := s.Search("QUICK Fox", 10); len(hits) != 2 || hits[0].ID != e2.ID {
		t.Errorf("case-insensitive search = %v", texts(hits))
	}

	// Ties break by newer UpdatedAt first. Equal-length documents with the
	// same matching term score identically.
	s2, _ := openStore(t, filepath.Join(t.TempDir(), "proj2"))
	seqClock(t, base, time.Minute)
	old, _, err := s2.Add(KindFact, "alpha beta gamma", "")
	if err != nil {
		t.Fatal(err)
	}
	newer, _, err := s2.Add(KindFact, "alpha beta delta", "")
	if err != nil {
		t.Fatal(err)
	}
	if hits := s2.Search("alpha", 10); len(hits) != 2 || hits[0].ID != newer.ID || hits[1].ID != old.ID {
		t.Errorf("tie order = %v, want [%s %s]", texts(hits), newer.ID, old.ID)
	}
}

func texts(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Text
	}
	return out
}

func TestPrompt(t *testing.T) {
	const header = "Notes from earlier work on this project (they may be out of date; check before relying on them):"
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seqClock(t, base, time.Minute)
	if p := s.Prompt("anything", 4096); p != "" {
		t.Errorf("empty store prompt = %q, want empty", p)
	}

	dOld, _, err := s.Add(KindDecision, "Use pnpm not npm", "")
	if err != nil {
		t.Fatal(err)
	}
	f1, _, err := s.Add(KindFact, "The API uses JWT auth", "")
	if err != nil {
		t.Fatal(err)
	}
	f2, _, err := s.Add(KindFact, "CI runs on GitHub Actions", "")
	if err != nil {
		t.Fatal(err)
	}
	dNew, _, err := s.Add(KindDecision, "Adopt Go 1.25", "")
	if err != nil {
		t.Fatal(err)
	}

	got := s.Prompt("jwt auth", 4096)
	want := header + "\n" +
		"- [fact] " + f1.Text + "\n" +
		"- [decision] " + dNew.Text + "\n" +
		"- [decision] " + dOld.Text + "\n"
	if got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
	if strings.Contains(got, f2.Text) {
		t.Errorf("non-matching fact leaked into the prompt: %q", got)
	}

	// A matching decision is shown once, in the matches section.
	got = s.Prompt("pnpm", 4096)
	want = header + "\n" +
		"- [decision] " + dOld.Text + "\n" +
		"- [decision] " + dNew.Text + "\n"
	if got != want {
		t.Errorf("prompt(pnpm) = %q, want %q", got, want)
	}

	// maxBytes stops the block before it would grow past the limit.
	line1 := "- [fact] " + f1.Text + "\n"
	line2 := "- [decision] " + dNew.Text + "\n"
	line3 := "- [decision] " + dOld.Text + "\n"
	full := header + "\n" + line1 + line2 + line3
	if p := s.Prompt("jwt auth", len(full)); p != full {
		t.Errorf("full-size prompt = %q, want %q", p, full)
	}
	if p := s.Prompt("jwt auth", len(full)-1); p != header+"\n"+line1+line2 {
		t.Errorf("one-byte-short prompt = %q, want %q", p, header+"\n"+line1+line2)
	}
	if p := s.Prompt("jwt auth", len(header)+1+len(line1)+len(line2)); p != header+"\n"+line1+line2 {
		t.Errorf("truncated prompt = %q", p)
	}
	if p := s.Prompt("jwt auth", len(header)+1+len(line1)); p != header+"\n"+line1 {
		t.Errorf("one-line prompt = %q", p)
	}
	if p := s.Prompt("jwt auth", len(header)); p != "" {
		t.Errorf("header-too-small prompt = %q, want empty", p)
	}
	if p := s.Prompt("jwt auth", 0); p != "" {
		t.Errorf("zero budget prompt = %q, want empty", p)
	}
}

func TestSearchFindsWordsInOtherAlphabets(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	want, _, err := s.Add(KindFact, "Die Prüfung läuft nachts", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Search("prüfung", 3); len(got) != 1 || got[0].ID != want.ID {
		t.Errorf("Search = %+v", got)
	}
}
