// Package memory keeps short notes about a project (decisions, durable
// facts, fixes) in the user's config directory, never in the project folder,
// so they survive between sessions without dirtying the repository.
package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kind classifies a memory entry.
type Kind string

// The kinds an entry may have.
const (
	KindDecision Kind = "decision" // a choice made and why
	KindFact     Kind = "fact"     // a durable fact about the project
	KindTask     Kind = "task"     // open or recurring work
	KindSession  Kind = "session"  // what a session did or found
	KindFix      Kind = "fix"      // a fix and what caused the bug
)

// valid reports whether k is one of the declared kinds.
func (k Kind) valid() bool {
	switch k {
	case KindDecision, KindFact, KindTask, KindSession, KindFix:
		return true
	}
	return false
}

// Entry is one stored note. Text is cleaned, redacted and at most 1000 bytes.
type Entry struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Text      string    `json:"text"`
	Source    string    `json:"source,omitempty"` // "agent", "user", "session:<name>"
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Store is the per-project memory file. All methods are safe for concurrent
// use, and two Stores opened on the same project in one process never lose
// each other's entries: every change re-reads the file before writing it. Two
// processes writing at the same instant may lose one of the two notes, but
// never damage the file.
type Store struct {
	path string
}

// maxEntries bounds the number of entries kept; beyond it the oldest
// UpdatedAt entries are evicted first, except that "decision" entries are
// only evicted once no non-decision remains.
const maxEntries = 500

// maxTextBytes is the longest stored text, measured in bytes.
const maxTextBytes = 1000

// configDirFunc, nowFunc and goosFunc are seams so tests can point the store
// at a temporary directory, freeze time and simulate Windows path handling.
var (
	configDirFunc = os.UserConfigDir
	nowFunc       = time.Now
	goosFunc      = func() string { return runtime.GOOS }
)

// mu serialises read-modify-write cycles across all Stores of all projects,
// so two Stores of one project cannot lose each other's entries.
var mu sync.Mutex

// Open returns the Store for the project rooted at projectRoot. The store
// file is <config dir>/lt/memory/<folder name>-<hash>.json, where <hash> is
// the first 8 hex chars of the SHA-256 of the cleaned absolute project path
// (lower-cased on Windows, where paths are case-insensitive). The file is
// created on the first Add; a missing file simply means an empty store.
func Open(projectRoot string) (*Store, error) {
	path, err := storeFile(projectRoot)
	if err != nil {
		return nil, err
	}
	return &Store{path: path}, nil
}

// Path returns the full path of the store file. The file may not exist yet:
// it is created on the first Add.
func (s *Store) Path() string {
	return s.path
}

// storeFile computes the full path of the store file for projectRoot.
func storeFile(projectRoot string) (string, error) {
	root, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", fmt.Errorf("resolve project root: %w", err)
	}
	root = filepath.Clean(root)
	dir, err := configDirFunc()
	if err != nil {
		return "", fmt.Errorf("user config dir: %w", err)
	}
	return filepath.Join(dir, "lt", "memory", fileNameFor(root, goosFunc() == "windows")), nil
}

// fileNameFor derives the store file name from a cleaned absolute project
// path. On Windows the whole name is lower-cased so that the same project
// spelled with different letter cases maps to one file. Folder names that
// contain characters invalid in file names are replaced with dashes.
func fileNameFor(root string, windows bool) string {
	if windows {
		root = strings.ToLower(root)
	}
	sum := sha256.Sum256([]byte(root))
	base := strings.TrimSuffix(sanitizeName(filepath.Base(root)), "-")
	name := base + "-" + hex.EncodeToString(sum[:4])
	if windows {
		name = strings.ToLower(name)
	}
	return name + ".json"
}

// sanitizeName replaces characters that are invalid in file names on any
// supported operating system with dashes.
func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20, r == '<', r == '>', r == ':', r == '"', r == '/', r == '\\', r == '|', r == '?', r == '*':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Add stores text under kind and returns the stored entry. The second result
// is false when an entry with the same text (case-insensitive) already
// existed; in that case only its UpdatedAt is refreshed. Secrets are
// redacted from the text before it is trimmed, has its whitespace runs
// collapsed to single spaces, and is cut to 1000 bytes on a rune boundary.
// Empty text or an unknown kind is an error. A store file that exists but
// does not parse is an error and is never overwritten.
func (s *Store) Add(kind Kind, text, source string) (Entry, bool, error) {
	if !kind.valid() {
		return Entry{}, false, fmt.Errorf("unknown kind %q", kind)
	}
	clean := cleanText(Redact(text))
	if clean == "" {
		return Entry{}, false, errors.New("text must not be blank")
	}
	mu.Lock()
	defer mu.Unlock()
	es, err := loadEntries(s.path)
	if err != nil {
		return Entry{}, false, err
	}
	now := nowFunc()
	for i := range es {
		if strings.EqualFold(es[i].Text, clean) {
			es[i].UpdatedAt = now
			if err := saveEntries(s.path, es); err != nil {
				return Entry{}, false, err
			}
			return es[i], false, nil
		}
	}
	e := Entry{ID: newID(), Kind: kind, Text: clean, Source: source, CreatedAt: now, UpdatedAt: now}
	es = append(es, e)
	es = evict(es)
	if err := saveEntries(s.path, es); err != nil {
		return Entry{}, false, err
	}
	return e, true, nil
}

// Forget removes the entry with the given id. It is an error when no entry
// has that id.
func (s *Store) Forget(id string) error {
	mu.Lock()
	defer mu.Unlock()
	es, err := loadEntries(s.path)
	if err != nil {
		return err
	}
	kept := make([]Entry, 0, len(es))
	found := false
	for _, e := range es {
		if e.ID == id {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return fmt.Errorf("no memory entry with id %q", id)
	}
	return saveEntries(s.path, kept)
}

// List returns all entries, newest UpdatedAt first. It returns nil when the
// store file cannot be read or parsed; the error surfaces on the next Add or
// Forget instead.
func (s *Store) List() []Entry {
	mu.Lock()
	defer mu.Unlock()
	es, err := loadEntries(s.path)
	if err != nil {
		return nil
	}
	sortByNewest(es)
	return es
}

// Search returns up to k entries ranked by a BM25-style score over
// lower-cased letter/digit words (k1 1.2, b 0.75; words shorter than 3
// letters are ignored), ties by newer UpdatedAt first. Entries whose score
// is 0 are left out. An empty query, k <= 0 or an unreadable store file
// yields nil.
func (s *Store) Search(query string, k int) []Entry {
	if k <= 0 {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	es, err := loadEntries(s.path)
	if err != nil {
		return nil
	}
	return search(es, query, k)
}

// Prompt renders the notes for the model: "" when the store is empty,
// otherwise a block starting with the fixed header line "Notes from earlier
// work on this project (they may be out of date; check before relying on
// them):" followed by "- [kind] text" lines: the best matches for query
// first (up to 8), then the newest decisions not already shown (up to 4).
// Lines stop before the rendered block would exceed maxBytes; an empty or
// unreadable store and a maxBytes too small for the header line yield "".
func (s *Store) Prompt(query string, maxBytes int) string {
	const header = "Notes from earlier work on this project (they may be out of date; check before relying on them):"
	if maxBytes < len(header)+1 {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	es, err := loadEntries(s.path)
	if err != nil || len(es) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteByte('\n')
	add := func(e Entry) bool {
		line := fmt.Sprintf("- [%s] %s\n", e.Kind, e.Text)
		if b.Len()+len(line) > maxBytes {
			return false
		}
		b.WriteString(line)
		return true
	}
	shown := make(map[string]bool)
	for _, e := range search(es, query, 8) {
		if !add(e) {
			break
		}
		shown[e.ID] = true
	}
	decs := make([]Entry, 0, 4)
	for _, e := range es {
		if e.Kind == KindDecision && !shown[e.ID] {
			decs = append(decs, e)
		}
	}
	sortByNewest(decs)
	for n := 0; n < len(decs) && n < 4; n++ {
		if !add(decs[n]) {
			break
		}
	}
	return b.String()
}

// Redact replaces secrets in text with "[redacted]". Recognised secrets:
// PEM private key blocks (BEGIN ... PRIVATE KEY ... END), "sk-" keys
// ("sk-" plus 16 or more characters of [A-Za-z0-9_-]), GitHub tokens
// ("ghp_", "gho_" or "github_pat_" plus 16 or more characters of
// [A-Za-z0-9_]), AWS access key ids ("AKIA" plus 16 uppercase alphanumerics),
// "Bearer " followed by a token of 20 or more non-space characters, and the
// value after password|passwd|secret|token or an api, access, secret or private
// key ("api_key", "api-key", "apikey"), quoted or not,
// followed by "=" or ":" (whitespace between the separator and the value is allowed). Ordinary
// prose such as "the token count is 5" is left untouched.
func Redact(text string) string {
	text = pemKeyRe.ReplaceAllString(text, "[redacted]")
	text = skKeyRe.ReplaceAllString(text, "[redacted]")
	text = ghTokenRe.ReplaceAllString(text, "[redacted]")
	text = awsKeyRe.ReplaceAllString(text, "[redacted]")
	text = bearerRe.ReplaceAllString(text, "[redacted]")
	return kvSecretRe.ReplaceAllString(text, "${1}[redacted]")
}

var (
	pemKeyRe   = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	skKeyRe    = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)
	ghTokenRe  = regexp.MustCompile(`(?:ghp_|gho_)[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}`)
	awsKeyRe   = regexp.MustCompile(`AKIA[A-Z0-9]{16}`)
	bearerRe   = regexp.MustCompile(`Bearer \S{20,}`)
	kvSecretRe = regexp.MustCompile(`(?i)((?:password|passwd|secret|token|(?:api|access|secret|private)[_-]?key)["']?\s*[=:]\s*)(?:"[^"]*"|'[^']*'|\S+)`)
	wordRe     = regexp.MustCompile(`[\p{L}\p{N}]+`)
	wsRe       = regexp.MustCompile(`\s+`)
)

// cleanText trims s, collapses whitespace runs to single spaces and cuts the
// result to maxTextBytes on a rune boundary.
func cleanText(s string) string {
	s = wsRe.ReplaceAllString(strings.TrimSpace(s), " ")
	if len(s) > maxTextBytes {
		for len(s) > maxTextBytes {
			_, size := utf8.DecodeLastRuneInString(s)
			s = s[:len(s)-size]
		}
	}
	return s
}

// newID returns a fresh random entry id (16 hex chars).
func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("memory: read random id: %v", err))
	}
	return hex.EncodeToString(b[:])
}

// evict trims es to maxEntries. It drops the oldest UpdatedAt entries first
// and only evicts "decision" entries once every non-decision is gone; ties
// break by id ascending.
func evict(es []Entry) []Entry {
	if len(es) <= maxEntries {
		return es
	}
	order := make([]int, len(es))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ia, ib := es[order[a]], es[order[b]]
		da, db := ia.Kind == KindDecision, ib.Kind == KindDecision
		if da != db {
			return !da // non-decisions first
		}
		if !ia.UpdatedAt.Equal(ib.UpdatedAt) {
			return ia.UpdatedAt.Before(ib.UpdatedAt)
		}
		return ia.ID < ib.ID
	})
	drop := make(map[string]bool, len(es)-maxEntries)
	for _, i := range order[:len(es)-maxEntries] {
		drop[es[i].ID] = true
	}
	kept := make([]Entry, 0, maxEntries)
	for _, e := range es {
		if !drop[e.ID] {
			kept = append(kept, e)
		}
	}
	return kept
}

// sortByNewest sorts es by UpdatedAt descending, ties by id ascending.
func sortByNewest(es []Entry) {
	sort.Slice(es, func(i, j int) bool {
		if !es[i].UpdatedAt.Equal(es[j].UpdatedAt) {
			return es[i].UpdatedAt.After(es[j].UpdatedAt)
		}
		return es[i].ID < es[j].ID
	})
}

// loadEntries reads the store file; a missing file yields an empty slice, a
// file that does not parse is an error.
func loadEntries(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Entry{}, nil
		}
		return nil, fmt.Errorf("read memory file: %w", err)
	}
	var es []Entry
	if err := json.Unmarshal(data, &es); err != nil {
		return nil, fmt.Errorf("parse memory file: %w", err)
	}
	if es == nil {
		es = []Entry{}
	}
	return es, nil
}

// saveEntries writes es to path atomically: a temporary file in the same
// folder is filled and renamed over the store file. Folders are 0o700, files
// 0o600.
func saveEntries(path string, es []Entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create memory dir: %w", err)
	}
	data, err := json.MarshalIndent(es, "", "  ")
	if err != nil {
		return fmt.Errorf("encode memory file: %w", err)
	}
	// A name of its own: another lt may be writing at the same moment.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".memory-*.tmp") // created 0o600
	if err != nil {
		return fmt.Errorf("write memory file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op once renamed
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write memory file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace memory file: %w", err)
	}
	return nil
}

// words returns the lower-cased letter/digit words of s that are at least 3
// characters long, in order of appearance.
func words(s string) []string {
	all := wordRe.FindAllString(strings.ToLower(s), -1)
	out := make([]string, 0, len(all))
	for _, w := range all {
		if utf8.RuneCountInString(w) >= 3 {
			out = append(out, w)
		}
	}
	return out
}

// uniqueWords drops repeated words, keeping first-appearance order.
func uniqueWords(ws []string) []string {
	seen := make(map[string]bool, len(ws))
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// search ranks es for query with BM25 (k1 1.2, b 0.75, Lucene-style
// always-positive idf) and returns the top k entries with score > 0, ties by
// newer UpdatedAt first, then id ascending.
func search(es []Entry, query string, k int) []Entry {
	qws := uniqueWords(words(query))
	if len(qws) == 0 || len(es) == 0 {
		return nil
	}
	n := float64(len(es))
	type doc struct {
		tf map[string]int
		l  int
	}
	docs := make([]doc, len(es))
	df := make(map[string]int)
	totalLen := 0.0
	for i, e := range es {
		ws := words(e.Text)
		d := doc{tf: make(map[string]int, len(ws)), l: len(ws)}
		for _, w := range ws {
			d.tf[w]++
		}
		for w := range d.tf {
			df[w]++
		}
		docs[i] = d
		totalLen += float64(d.l)
	}
	const k1, b = 1.2, 0.75
	avgdl := totalLen / n
	type hit struct {
		i     int
		score float64
	}
	hits := make([]hit, 0, len(es))
	for i := range es {
		score := 0.0
		for _, q := range qws {
			f := docs[i].tf[q]
			if f == 0 {
				continue
			}
			idf := math.Log(1 + (n-float64(df[q])+0.5)/(float64(df[q])+0.5))
			dl := float64(docs[i].l)
			score += idf * (float64(f) * (k1 + 1)) / (float64(f) + k1*(1-b+b*dl/avgdl))
		}
		if score > 0 {
			hits = append(hits, hit{i: i, score: score})
		}
	}
	sort.Slice(hits, func(a, bIdx int) bool {
		ha, hb := hits[a], hits[bIdx]
		if ha.score != hb.score {
			return ha.score > hb.score
		}
		ea, eb := es[ha.i], es[hb.i]
		if !ea.UpdatedAt.Equal(eb.UpdatedAt) {
			return ea.UpdatedAt.After(eb.UpdatedAt)
		}
		return ea.ID < eb.ID
	})
	if len(hits) > k {
		hits = hits[:k]
	}
	if len(hits) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(hits))
	for _, h := range hits {
		out = append(out, es[h.i])
	}
	return out
}
