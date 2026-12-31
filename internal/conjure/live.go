package conjure

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
	"github.com/dop251/goja"
)

// Found is one file that a command may look at: in an example a made-up one.
type Found struct {
	In       int    `yaml:"in,omitempty" json:"in"` // which folder of Needs; 0 is 1
	Name     string `yaml:"name" json:"name"`       // the path in that folder, with /
	Text     string `yaml:"text,omitempty" json:"text"`
	Size     int64  `yaml:"size,omitempty" json:"size"` // 0: that of the text
	Modified string `yaml:"modified,omitempty" json:"modified"`

	path string
}

func (f Found) in() int { return max(f.In, 1) }

// Grant is what the user approved on this computer. It never leaves it.
type Grant struct {
	Needs Needs `yaml:"needs"`
	// Folders are the real places, for each folder of Needs. "." stays ".".
	Folders [][]string `yaml:"folders,omitempty"`
	// Programs are the files that were found for each program.
	Programs []string `yaml:"programs,omitempty"`
}

// Fits reports whether the grant is for these needs.
func (g Grant) Fits(n Needs) bool {
	return g.Needs.Same(n) && len(g.Folders) == len(n.Folders) && len(g.Programs) == len(n.Programs) &&
		!slices.ContainsFunc(g.Folders, func(f []string) bool { return len(f) == 0 })
}

// Place finds the real place of a folder. dir is as in Folder, or what the user
// typed. keep are the folders of lt itself, which no command may see.
func Place(dir string, keep ...string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "." {
		return dir, nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		home, err := homeFunc()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	dir = filepath.FromSlash(dir)
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s is no full path on this computer", dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("there is no folder %s on this computer", dir)
	}
	real, err := realFolder(dir)
	if err != nil {
		return "", err
	}
	if isPrivate(real) || within(kept(keep), real) {
		return "", fmt.Errorf("%s holds passwords, keys or the settings of lt", dir)
	}
	return real, nil
}

// kept looks up the folders of lt that there are.
func kept(folders []string) []fs.FileInfo {
	var keep []fs.FileInfo
	for _, f := range folders {
		if info, err := os.Stat(f); f != "" && err == nil {
			keep = append(keep, info)
		}
	}
	return keep
}

// isKept compares the folders themselves: one can be written in many ways.
func isKept(keep []fs.FileInfo, dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && slices.ContainsFunc(keep, func(k fs.FileInfo) bool { return os.SameFile(k, info) })
}

// within reports whether dir is one of the folders or inside one.
func within(keep []fs.FileInfo, dir string) bool {
	for {
		if isKept(keep, dir) {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// lookPath finds a program. Tests replace it.
var lookPath = exec.LookPath

// Locate finds the program on this computer.
func (p Program) Locate() (string, error) {
	at, err := lookPath(p.Run[0])
	if err != nil {
		if errors.Is(err, exec.ErrDot) {
			return "", fmt.Errorf("%s is only in the current folder, where anyone may have put it", p.Run[0])
		}
		return "", fmt.Errorf("%s is not installed on this computer", p.Run[0])
	}
	if at, err = filepath.Abs(at); err != nil {
		return "", err
	}
	switch strings.ToLower(filepath.Ext(at)) {
	case ".bat", ".cmd", ".ps1", ".vbs", ".js":
		return "", fmt.Errorf("%s is a script here (%s), which can start programs from the current folder", p.Run[0], at)
	}
	// The name may lead to another program, as "view" does to an editor.
	for _, real := range []string{at, realProgram(at)} {
		name := programBase(filepath.Base(real))
		if name == "busybox" || name == "toybox" || name == "coreutils" {
			continue // one program that is what it is called
		}
		if why := forbidden(name); why != "" {
			return "", fmt.Errorf("%s is %s here: %s", p.Run[0], real, why)
		}
	}
	return at, nil
}

func realProgram(at string) string {
	if real, err := filepath.EvalSymlinks(at); err == nil {
		return real
	}
	return at
}

// Limits of one run.
const (
	maxVisited  = 200_000
	maxFound    = 20_000
	maxReadAll  = 256 << 20
	maxOutput   = 16 << 20
	programTime = 60 * time.Second
)

// Live gives a command what the user approved, from the real computer. What it
// has seen once stays the same while it lives.
type Live struct {
	ctx   context.Context
	grant Grant
	keep  []fs.FileInfo

	mu      sync.Mutex
	lists   map[int][]Found
	outputs map[int]string
	texts   map[string]string
	size    int
	missing []string
}

// NewLive opens a grant. keep are the folders of lt itself.
func NewLive(ctx context.Context, g Grant, keep ...string) *Live {
	return &Live{ctx: ctx, grant: g, keep: kept(keep), lists: map[int][]Found{}, outputs: map[int]string{}, texts: map[string]string{}}
}

// Missing names the folders that were left out because they are not there now,
// such as one on a disk that is not connected.
func (l *Live) Missing() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.missing)
}

func (l *Live) list(n int) ([]Found, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.listLocked(n)
}

func (l *Live) listLocked(n int) ([]Found, error) {
	if n < 1 || n > len(l.grant.Needs.Folders) {
		return nil, fmt.Errorf("there is no listFiles(%d)", n)
	}
	if got, ok := l.lists[n]; ok {
		return got, nil
	}
	folder, dirs := l.grant.Needs.Folders[n-1], l.grant.Folders[n-1]
	found := []Found{}
	seen, there := 0, 0
	var missing []string
	for _, dir := range dirs {
		root, err := l.open(dir)
		if err != nil && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, errMoved) {
			// Not there, or a drive with nothing in it.
			missing = append(missing, dir)
			continue
		}
		if err != nil {
			return nil, err
		}
		there++
		base, err := realFolder(dir)
		if err != nil {
			_ = root.Close()
			return nil, err
		}
		if isPrivate(base) || within(l.keep, base) {
			_ = root.Close()
			return nil, fmt.Errorf("%s holds passwords, keys or the settings of lt", dir)
		}
		err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
			if cerr := l.ctx.Err(); cerr != nil {
				return cerr
			}
			if err != nil {
				if rel == "." {
					return err
				}
				if d != nil && d.IsDir() {
					return fs.SkipDir // not the user's to read
				}
				return nil
			}
			if seen++; seen > maxVisited {
				return fmt.Errorf("%s holds more than %d files and folders", dir, maxVisited)
			}
			if d.IsDir() {
				full := filepath.Join(base, filepath.FromSlash(rel))
				if rel != "." && (isPrivate(rel) || !folder.matches(rel, true)) || isPrivate(full) || isKept(l.keep, full) {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || isPrivate(rel) || !folder.matches(rel, false) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil // gone in the meantime
			}
			if len(found) == maxFound {
				return fmt.Errorf("more than %d files match in %s", maxFound, dir)
			}
			at := filepath.FromSlash(rel)
			if dir != "." {
				at = filepath.Join(dir, at)
			}
			found = append(found, Found{In: n, Name: rel, Size: info.Size(), Modified: info.ModTime().UTC().Format(time.RFC3339), path: at})
			return nil
		})
		_ = root.Close()
		if err != nil {
			return nil, err
		}
	}
	if there == 0 {
		return nil, fmt.Errorf("the folder %s is not there", strings.Join(dirs, ", "))
	}
	l.missing = append(l.missing, missing...)
	l.lists[n] = found
	return found, nil
}

var errMoved = errors.New("a folder that you allowed leads to another place now")

// open opens an approved folder. Nothing read through it can lead out of it,
// whatever links are in it.
func (l *Live) open(dir string) (*os.Root, error) {
	if dir != "." {
		if real, err := realFolder(dir); err != nil {
			return nil, err
		} else if real != dir {
			return nil, fmt.Errorf("%w: %s is %s", errMoved, dir, real)
		}
	}
	return os.OpenRoot(dir)
}

func (l *Live) read(name string) (string, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if text, ok := l.texts[name]; ok {
		return text, true, nil
	}
	for i, f := range l.grant.Needs.Folders {
		list, err := l.listLocked(i + 1)
		if err != nil {
			continue
		}
		at := slices.IndexFunc(list, func(f Found) bool { return f.path == name })
		if at < 0 {
			continue
		}
		if !f.Read {
			return "", true, fmt.Errorf("only the name, size and date of %s may be seen, not its text", list[at].Name)
		}
		text, err := l.text(name, list[at].Name, l.grant.Folders[i])
		return text, true, err
	}
	return "", false, nil
}

func (l *Live) text(full, rel string, dirs []string) (string, error) {
	for _, dir := range dirs {
		want := filepath.FromSlash(rel)
		if dir != "." {
			want = filepath.Join(dir, want)
		}
		if want != full {
			continue
		}
		root, err := l.open(dir)
		if err != nil {
			return "", err
		}
		defer func() { _ = root.Close() }()
		// It may have become a link or a pipe since it was listed.
		info, err := root.Lstat(filepath.FromSlash(rel))
		if err != nil {
			return "", err
		}
		if err := checkRegular(rel, info); err != nil {
			return "", err
		}
		f, err := root.Open(filepath.FromSlash(rel))
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		if now, err := f.Stat(); err != nil || !os.SameFile(now, info) {
			return "", fmt.Errorf("%s was replaced just now", rel)
		}
		b, err := io.ReadAll(io.LimitReader(f, maxText+1))
		if err != nil {
			return "", err
		}
		if len(b) > maxText {
			return "", fmt.Errorf("%s has more than %d MB", rel, maxText>>20)
		}
		if l.size += len(b); l.size > maxReadAll {
			return "", fmt.Errorf("the files have more than %d MB together", maxReadAll>>20)
		}
		text := plainText(string(b))
		if err := checkText(rel, text); err != nil {
			return "", err
		}
		l.texts[full] = text
		return text, nil
	}
	return "", fs.ErrNotExist
}

func (l *Live) output(n int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n < 1 || n > len(l.grant.Needs.Programs) {
		return "", fmt.Errorf("there is no programOutput(%d)", n)
	}
	if out, ok := l.outputs[n]; ok {
		return out, nil
	}
	p := l.grant.Needs.Programs[n-1]
	if err := p.check(); err != nil {
		return "", err // the file with the approval was changed by hand
	}
	at, err := p.Locate()
	if err != nil {
		return "", err
	}
	if at != l.grant.Programs[n-1] {
		return "", fmt.Errorf("%s is another program now: %s instead of %s", p.Run[0], at, l.grant.Programs[n-1])
	}
	out, err := runProgram(l.ctx, at, p)
	if err == nil {
		l.outputs[n] = out
	}
	return out, err
}

// cappedBuffer takes a limited number of bytes.
type cappedBuffer struct {
	bytes.Buffer
	left int
	full bool
}

func (c *cappedBuffer) Write(b []byte) (int, error) {
	if len(b) > c.left {
		c.full = true
		return 0, errors.New("too much text")
	}
	c.left -= len(b)
	return c.Buffer.Write(b)
}

// runProgram runs an approved line. Tests replace it.
var runProgram = func(ctx context.Context, at string, p Program) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, programTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, at, p.Run[1:]...)
	if programBase(p.Run[0]) == "git" {
		args, err := gitLine(ctx, p.Run[1:])
		if err != nil {
			return "", fmt.Errorf("git: %w", err)
		}
		cmd = gitsafe.Command(ctx, "", args...)
		cmd.Env = append(cmd.Env, "GIT_PAGER=cat", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	} else {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(withoutSecrets(cmd.Env), "GOTOOLCHAIN=local") // go would fetch what a folder asks for
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "NoDefaultCurrentDirectoryInExePath=1")
	}
	out, bad := &cappedBuffer{left: maxOutput}, &cappedBuffer{left: 64 << 10}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, bad, 2*time.Second
	err := cmd.Run()
	switch {
	case out.full:
		return "", fmt.Errorf("%s printed more than %d MB", p.Run[0], maxOutput>>20)
	case ctx.Err() != nil:
		return "", fmt.Errorf("%s was stopped: it took too long", p.Run[0])
	case err != nil && !bad.full:
		first, _, _ := strings.Cut(strings.TrimSpace(plainText(bad.String())), "\n")
		return "", errors.New(strings.TrimSuffix(fmt.Sprintf("%s failed (%v): %s", p.Run[0], err, first), ": "))
	}
	return strings.ToValidUTF8(plainText(out.String()), "\ufffd"), nil
}

// gitLine makes sure that a repository from somebody else cannot name programs
// that git then starts.
func gitLine(ctx context.Context, args []string) ([]string, error) {
	filters, err := gitsafe.FilterArgs(ctx, "")
	if err != nil {
		return nil, err
	}
	// Else a repository could show the files of another folder as its own.
	if !gitsafe.OwnWorkTree(ctx, "") || !gitsafe.OwnHistory(ctx, "") {
		return nil, errors.New("this folder is in no repository, or in one that leads to another folder")
	}
	line := append(filters, "-c", "log.showSignature=false", "-c", "log.diffMerges=separate", "-c", "diff.ignoreSubmodules=all")
	for _, k := range []string{"gpg.program", "gpg.openpgp.program", "gpg.x509.program", "gpg.ssh.program"} {
		line = append(line, "-c", k+"=lt-starts-no-programs")
	}
	line = append(line, args[0])
	switch args[0] {
	case "log", "show", "diff":
		// A submodule brings its own settings, and git obeys them there.
		line = append(line, "--no-ext-diff", "--no-textconv", "--submodule=short", "--ignore-submodules=all")
	case "status":
		line = append(line, "--ignore-submodules=all")
	}
	return append(line, args[1:]...), nil
}

// withoutSecrets leaves out the variables that hold keys: what a program prints
// can go to the model.
func withoutSecrets(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return slices.ContainsFunc([]string{"KEY", "TOKEN", "SECRET", "PASSW", "CREDENTIAL"}, func(s string) bool { return strings.Contains(name, s) })
	})
}

// reach is what a script gets of its needs: from the computer, or made up.
type reach interface {
	list(n int) ([]Found, error)
	output(n int) (string, error)
	// read returns the text of a listed file, and whether it is one.
	read(path string) (string, bool, error)
}

// made is the reach of an example.
type made struct {
	needs Needs
	e     Example
}

func (m made) list(n int) ([]Found, error) {
	if n < 1 || n > len(m.needs.Folders) {
		return nil, fmt.Errorf("there is no listFiles(%d)", n)
	}
	list := []Found{}
	for _, f := range m.e.Found {
		if f.in() == n {
			f.path = path.Join(m.needs.Folders[n-1].Folder, f.Name)
			f.Size = max(f.Size, int64(len(f.Text)))
			if f.Modified == "" {
				f.Modified = "2026-01-31T10:00:00Z"
			}
			list = append(list, f)
		}
	}
	slices.SortStableFunc(list, func(a, b Found) int { return strings.Compare(a.path, b.path) })
	return list, nil
}

func (m made) output(n int) (string, error) {
	if n < 1 || n > len(m.needs.Programs) {
		return "", fmt.Errorf("there is no programOutput(%d)", n)
	}
	if n > len(m.e.Outputs) {
		return "", nil
	}
	return m.e.Outputs[n-1], nil
}

func (m made) read(name string) (string, bool, error) {
	for i, folder := range m.needs.Folders {
		list, _ := m.list(i + 1)
		for _, f := range list {
			if f.path != name {
				continue
			}
			if !folder.Read {
				return "", true, fmt.Errorf("only the name, size and date of %s may be seen, not its text", f.Name)
			}
			return f.Text, true, nil
		}
	}
	return "", false, nil
}

// offerReach gives the script listFiles(n) and programOutput(n).
func offerReach(vm *goja.Runtime, r reach) error {
	number := func(call goja.FunctionCall) int {
		if goja.IsUndefined(call.Argument(0)) {
			return 1
		}
		return int(call.Argument(0).ToInteger())
	}
	err := vm.Set("listFiles", func(call goja.FunctionCall) goja.Value {
		list, err := r.list(number(call))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		out := make([]any, len(list))
		for i, f := range list {
			o := vm.NewObject()
			dir, name := path.Split(f.Name)
			for _, kv := range []struct {
				k string
				v any
			}{{"path", f.path}, {"name", name}, {"folder", strings.TrimSuffix(dir, "/")}, {"size", f.Size}, {"modified", f.Modified}} {
				if err := o.Set(kv.k, kv.v); err != nil {
					panic(vm.NewGoError(err))
				}
			}
			out[i] = o
		}
		return vm.NewArray(out...)
	})
	if err != nil {
		return err
	}
	return vm.Set("programOutput", func(call goja.FunctionCall) goja.Value {
		text, err := r.output(number(call))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(text)
	})
}

// checkReach checks the made-up files and outputs of an example.
func (n Needs) checkReach(e Example) error {
	for _, f := range e.Found {
		if f.in() > len(n.Folders) {
			return fmt.Errorf("the file %q is in folder %d, which there is not", f.Name, f.in())
		}
		folder := n.Folders[f.in()-1]
		if f.Name == "" || path.Clean(f.Name) != f.Name || isPrivate(f.Name) || !folder.matches(f.Name, false) {
			return fmt.Errorf("the file %q is not one of %s", f.Name, quote(folder.Files))
		}
		if _, err := time.Parse(time.RFC3339, f.Modified); f.Modified != "" && err != nil {
			return fmt.Errorf("%q is no date like 2026-01-31T10:00:00Z", f.Modified)
		}
	}
	if len(e.Outputs) != len(n.Programs) {
		return fmt.Errorf(`"outputs" needs one text for each of the %d programs`, len(n.Programs))
	}
	return nil
}

// What the model gets to see of files and outputs.
const (
	shownNames = 8
	shownTexts = 2
	shownLines = 24
	shownBytes = 1000
)

func startOf(text string) string {
	lines := strings.SplitN(plainText(text), "\n", shownLines+1)
	lines = lines[:min(len(lines), shownLines)]
	for i, l := range lines {
		lines[i] = cutText(l, sampleLine)
	}
	return strings.TrimRight(cutText(strings.Join(lines, "\n"), shownBytes), "\n")
}

// Sample looks at everything that was approved and makes the sample of it.
func (l *Live) Sample() (*Sample, error) {
	s := &Sample{Live: l}
	var show, all strings.Builder
	for i, folder := range l.grant.Needs.Folders {
		list, err := l.list(i + 1)
		if err != nil {
			return nil, err
		}
		_, _ = fmt.Fprintf(&show, "listFiles(%d) finds %d files now:\n", i+1, len(list))
		texts := 0
		for j, f := range list {
			if j < shownNames {
				_, _ = fmt.Fprintf(&show, "- %q, %d bytes\n", f.Name, f.Size)
			}
			all.WriteString(f.Name + "\n")
		}
		for _, f := range list {
			if !folder.Read || texts == shownTexts {
				break
			}
			text, _, err := l.read(f.path)
			if err != nil {
				continue // the command meets that too, and has to say so
			}
			texts++
			all.WriteString(text + "\n")
			_, _ = fmt.Fprintf(&show, "The start of %q:\n%s\n", path.Base(f.Name), startOf(text))
		}
	}
	for i := range l.grant.Needs.Programs {
		out, err := l.output(i + 1)
		if err != nil {
			return nil, err
		}
		all.WriteString(out)
		_, _ = fmt.Fprintf(&show, "programOutput(%d) starts with:\n%s\n", i+1, startOf(out))
	}
	s.show, s.Text = show.String(), all.String()
	s.table = len(l.grant.Needs.Folders) == 0 && len(l.grant.Needs.Programs) == 1
	return s, nil
}

// Names shows which files are in dir and up to two folders further in: one name
// for each kind of file in each folder, never any text. Only for a folder whose
// names the user agreed to show to the model.
func Names(ctx context.Context, dir string, keep ...string) (string, error) {
	var list []Found
	var err error
	for _, files := range [][]string{{"*", "*/*", "*/*/*"}, {"*", "*/*"}, {"*"}} {
		g := Grant{Needs: Needs{Folders: []Folder{{Folder: dir, Files: files}}}, Folders: [][]string{{dir}}}
		if list, err = NewLive(ctx, g, keep...).list(1); err == nil {
			break // else there are too many
		}
	}
	if err != nil {
		return "", err
	}
	count, first := map[string]int{}, map[string]string{}
	var kinds []string
	for _, f := range list {
		kind := path.Dir(f.Name) + "|" + strings.ToLower(path.Ext(f.Name))
		if count[kind]++; count[kind] == 1 {
			kinds, first[kind] = append(kinds, kind), f.Name
		}
	}
	slices.SortStableFunc(kinds, func(a, b string) int { return strings.Count(first[a], "/") - strings.Count(first[b], "/") })
	var b strings.Builder
	for i, kind := range kinds {
		if i == maxKinds {
			b.WriteString("- and more\n")
			break
		}
		_, _ = fmt.Fprintf(&b, "- %q", first[kind])
		if more := count[kind] - 1; more > 0 {
			_, _ = fmt.Fprintf(&b, " and %d more like it", more)
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

const maxKinds = 150

// Count says how much there is to look at now, for the user.
func (l *Live) Count(n int) (int, error) {
	list, err := l.list(n)
	return len(list), err
}

// Summary names what the command looked at, for the user.
func (l *Live) Summary() string {
	var parts []string
	for i := range l.grant.Needs.Folders {
		if n, err := l.Count(i + 1); err == nil {
			parts = append(parts, fmt.Sprintf("%d of your files", n))
		}
	}
	for _, p := range l.grant.Needs.Programs {
		parts = append(parts, "what "+p.Run[0]+" prints now")
	}
	return strings.Join(parts, " and ")
}
