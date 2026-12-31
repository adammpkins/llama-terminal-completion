package conjure

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
	"github.com/dop251/goja"
)

// Commands that write. A command never touches the disk: while it runs, what it
// writes is collected in Files. Afterwards the caller has a list of changes, to
// show, to refuse, or to give to Apply.

// A command may write this much in one run.
const (
	maxWrites    = 500
	maxWriteText = 64 << 20
)

const bom = "\ufeff"

// Change is what a command wants to do to one file.
type Change struct {
	Name   string // as the command names it
	Path   string // the real place on the disk; empty for a sample
	Old    string
	New    string
	Exists bool // false: a new file

	perm fs.FileMode // of a new file, before the umask
}

// place is what a name leads to.
type place struct {
	path   string // the same for every name of one file
	text   string
	exists bool
	info   fs.FileInfo // nil in a sample and for a new file
}

// source finds the files of one run: on the disk, or in a sample.
type source interface {
	// find returns the file of that name. For writing it also decides whether
	// the command may write there.
	find(name string, write bool) (place, error)
}

// Files holds what one run of a command reads and writes.
type Files struct {
	src     source
	open    []*openFile
	refused error // a write that was not allowed spoils the whole run
	size    int
}

type openFile struct {
	place
	name    string
	view    string // the text as the command sees it
	now     string // the text as it goes to the disk
	written bool
	seen    bool // read since it was last written
}

func (f *Files) at(path string) *openFile {
	i := slices.IndexFunc(f.open, func(o *openFile) bool { return o.path == path })
	if i < 0 {
		return nil
	}
	return f.open[i]
}

// Read gives the text of a file, as the command wrote it if it did. Line breaks
// are always \n and there is no byte order mark: both are put back on writing.
func (f *Files) Read(name string) (string, error) {
	for _, o := range f.open {
		if o.written && cleanName(o.name) == cleanName(name) {
			o.seen = true
			return o.view, nil
		}
	}
	p, err := f.src.find(name, false)
	if err != nil {
		return "", err
	}
	if !p.exists {
		return "", fmt.Errorf("there is no file %s", name)
	}
	if err := checkText(name, p.text); err != nil {
		return "", err
	}
	o := f.at(p.path)
	if o == nil {
		o = &openFile{place: p, name: name, view: plainText(p.text), now: p.text}
		f.open = append(f.open, o)
	}
	o.seen = true
	return o.view, nil
}

// plainText is a text as a command sees it.
func plainText(text string) string {
	return strings.ReplaceAll(strings.TrimPrefix(text, bom), "\r\n", "\n")
}

// Write takes the whole new text of a file.
func (f *Files) Write(name, text string) error {
	err := f.write(name, text)
	if err != nil && f.refused == nil {
		f.refused = err
	}
	return err
}

func (f *Files) write(name, text string) error {
	if err := checkText("the new text of "+name, text); err != nil {
		return err
	}
	p, err := f.src.find(name, true)
	if err != nil {
		return err
	}
	if p.exists {
		if err := checkText(name, p.text); err != nil {
			return err
		}
	}
	o := f.at(p.path)
	if o == nil {
		o = &openFile{place: p, name: name, now: p.text}
	}
	for _, other := range f.open {
		if other == o {
			continue
		}
		if p.info != nil && other.info != nil && sameFile(p.info, other.info) {
			return fmt.Errorf("%s and %s are the same file", other.name, name)
		}
		if other.written && strings.EqualFold(other.path, o.path) && (!other.exists || !o.exists) {
			return fmt.Errorf("the names %s and %s differ only in upper and lower case, which is one file on many computers", other.name, name)
		}
	}
	if o.written && !o.seen && text != o.view {
		return fmt.Errorf("it writes %s twice, and the first text would be lost", name)
	}
	now := f.finish(o, text)
	size := f.size + len(now)
	if o.written {
		size -= len(o.now)
	} else {
		size += len(o.text)
	}
	if size > maxWriteText {
		return fmt.Errorf("it writes more than %d MB", maxWriteText>>20)
	}
	if f.at(o.path) == nil {
		f.open = append(f.open, o)
	}
	o.name, o.view, o.now, o.written, o.seen, f.size = name, text, now, true, false, size
	if n := len(f.written()); n > maxWrites {
		return fmt.Errorf("it writes more than %d files", maxWrites)
	}
	return nil
}

func (f *Files) written() (list []*openFile) {
	for _, o := range f.open {
		if o.written {
			list = append(list, o)
		}
	}
	return list
}

// finish gives text what the file had: its byte order mark, its line breaks and
// a line break at the end. A command that writes \r\n itself is taken at its word.
func (f *Files) finish(o *openFile, text string) string {
	text = strings.TrimPrefix(text, bom)
	if o.exists && text == plainText(o.text) {
		return o.text
	}
	model := o.text // whose line breaks to use
	if !o.exists {
		for _, r := range f.open { // a part of a file looks like that file
			if r.exists && strings.Contains(r.text, "\n") {
				model = r.text
				break
			}
		}
	}
	crlf := strings.Count(model, "\r\n")
	nl := "\n"
	if crlf*2 > strings.Count(model, "\n") {
		nl = "\r\n"
	}
	literal := strings.Contains(text, "\r\n")
	if literal {
		nl = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") && (o.text == "" || strings.HasSuffix(o.text, "\n")) {
		if literal {
			text += nl
		} else {
			text += "\n"
		}
	}
	switch {
	case literal || crlf == 0:
	case crlf == strings.Count(model, "\n") || !o.exists:
		text = strings.ReplaceAll(text, "\n", nl)
	default:
		text = mixedEndings(strings.TrimPrefix(o.text, bom), text, nl)
	}
	if strings.HasPrefix(o.text, bom) {
		text = bom + text
	}
	return text
}

// mixedEndings gives every line of text that was in old before the line break it
// had there, and nl to the others.
func mixedEndings(old, text, nl string) string {
	was := strings.SplitAfter(old, "\n")
	var b strings.Builder
	keep := func(from, to int) {
		for _, l := range was[from:to] {
			b.WriteString(l)
		}
	}
	at := 0
	for _, h := range hunks.Diff(strings.ReplaceAll(old, "\r\n", "\n"), text, 0) {
		from := h.OldStart
		if h.OldLines > 0 {
			from--
		}
		keep(at, from)
		at = from + h.OldLines
		for _, l := range h.Lines {
			if l.Op == '+' {
				b.WriteString(l.Text + nl)
			}
		}
	}
	keep(at, len(was))
	out := b.String()
	if !strings.HasSuffix(text, "\n") {
		out = strings.TrimSuffix(out, nl)
	}
	return out
}

// Changes returns what the run would do to the files, in the order in which it
// wrote them. A file that stays as it is does not count.
func (f *Files) Changes() ([]Change, error) {
	if f.refused != nil {
		return nil, f.refused
	}
	perm := fs.FileMode(0o666)
	for _, o := range f.open {
		if o.info != nil {
			// What came from a private file stays private.
			perm &= o.info.Mode().Perm() | 0o600
		}
	}
	var list []Change
	for _, o := range f.written() {
		if o.exists && o.now == o.text {
			continue
		}
		c := Change{Name: o.name, Old: o.text, New: o.now, Exists: o.exists, perm: perm}
		if o.info != nil || !o.exists {
			c.Path = o.path
		}
		list = append(list, c)
	}
	return list, nil
}

// checkText refuses what is not plain UTF-8 text: a program that takes it for
// text would damage it.
func checkText(what, text string) error {
	if !utf8.ValidString(text) {
		return fmt.Errorf("%s is not UTF-8 text", what)
	}
	if strings.Contains(text, "\x00") {
		return fmt.Errorf("%s is not plain text", what)
	}
	return nil
}

func cleanName(name string) string { return filepath.Clean(name) }

// isNamed reports whether the user named this file: as an argument, or as the
// value in one like --out=name.
func isNamed(args []string, name string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		_, value, _ := strings.Cut(a, "=")
		return name != "" && (a == name || value == name || value != "" && cleanName(value) == cleanName(name) || a != "" && cleanName(a) == cleanName(name))
	})
}

// isGranted reports whether the user gave the command this folder: by naming the
// folder, or a file in it.
func isGranted(args []string, dir string, isFile, isDir func(string) bool) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		_, value, _ := strings.Cut(a, "=")
		return slices.ContainsFunc([]string{a, value}, func(n string) bool {
			if n == "" || n == value && cleanName(n) == ".." {
				return false // a file may be called "x=..", and * names it
			}
			return filepath.Dir(cleanName(n)) == dir && isFile(n) || cleanName(n) == dir && isDir(n)
		})
	})
}

func errNotGranted(name string) error {
	return fmt.Errorf("it may only write files that you name and new files next to them or in a folder that you name, and %q is neither", name)
}

// startsPrograms are the ends of files that Windows or a desktop runs or obeys
// when somebody opens them or their folder. A command may only make one when the
// user typed its name.
var startsPrograms = strings.Fields(`.appref-ms .application .bat .chm .cmd .com .cpl .desktop .dll .exe .gadget .hta .inf .jar .js .jse .library-ms .lnk .msc
.msi .msix .msixbundle .msp .pif .ps1 .psd1 .psm1 .py .pyw .pyz .reg .scf .scr .settingcontent-ms .sct .search-ms .sys .theme .url .vb .vbe .vbs .ws .wsc .wsf .wsh`)

// checkNewName decides whether a new file may have this name, in any folder and
// on any computer. named: the user typed it.
func checkNewName(base string, named bool) error {
	bad := func(why string) error { return fmt.Errorf("it cannot make a file %q: %s", base, why) }
	if err := checkWindowsName(base); err != nil {
		return bad(err.Error())
	}
	for _, r := range base {
		if !unicode.IsPrint(r) || strings.ContainsRune(`<>"/\|?*`, r) || r == utf8.RuneError {
			return bad(fmt.Sprintf("names may not contain %q", r))
		}
	}
	switch {
	case len(base) > 200:
		return bad("the name is too long")
	case strings.HasPrefix(base, " "):
		return bad("names may not start with a space")
	case strings.HasPrefix(base, "-"):
		return bad("programs would take a name that starts with - for an option")
	case named:
		return nil
	case strings.HasPrefix(base, "."):
		return bad("hidden files are made only when you name them")
	case slices.Contains(startsPrograms, strings.ToLower(filepath.Ext(base))), strings.EqualFold(base, "desktop.ini"):
		return bad("a file that can start programs is made only when you name it")
	}
	return nil
}

// checkWindowsName refuses the names that Windows takes for something else than
// a file of that name: devices, streams, and names that it shortens.
func checkWindowsName(base string) error {
	if base == "" || strings.Trim(base, ". ") == "" {
		return errors.New("that is no file name")
	}
	if strings.Contains(base, ":") {
		return errors.New("names may not contain ':'")
	}
	if strings.HasSuffix(base, ".") || strings.HasSuffix(base, " ") {
		return errors.New("names may not end with a dot or a space")
	}
	stem, _, _ := strings.Cut(strings.ToLower(base), ".")
	stem = strings.NewReplacer("¹", "1", "²", "2", "³", "3").Replace(strings.TrimRight(stem, " "))
	if isDeviceName(stem) || stem == "conin$" || stem == "conout$" || stem == "clock$" {
		return errors.New("that name is a device on Windows")
	}
	return nil
}

// isRepositoryPart reports whether a part of a path belongs to a version control
// system, whose files decide which programs it runs.
func isRepositoryPart(part string) bool {
	part = strings.ToLower(strings.TrimRight(part, ". "))
	return part == ".git" || part == ".hg" || part == ".svn"
}

// trial is the source for trying a command: files in memory, with the rules
// that hold on the disk.
type trial struct{ e Example }

func slashed(name string) string { return path.Clean(strings.ReplaceAll(name, `\`, "/")) }

func (s trial) file(name string) (text string, ok bool) {
	for n, text := range s.e.Files {
		if slashed(n) == slashed(name) {
			return text, true
		}
	}
	return "", false
}

func (s trial) find(name string, write bool) (place, error) {
	p := place{path: slashed(name)}
	p.text, p.exists = s.file(name)
	if !write || name == "" {
		if !p.exists {
			return p, fmt.Errorf("there is no file %q", name)
		}
		return p, nil
	}
	args := make([]string, len(s.e.Args))
	for i, a := range s.e.Args {
		args[i] = strings.ReplaceAll(a, `\`, "/")
	}
	clean := strings.ReplaceAll(name, `\`, "/")
	if slices.ContainsFunc(strings.Split(p.path, "/"), isRepositoryPart) {
		return p, fmt.Errorf("it may not write %q: that belongs to the version control system", name)
	}
	named := isNamed(args, clean)
	if !named {
		isFile := func(n string) bool { _, ok := s.file(n); return ok }
		if !isGranted(args, filepath.Dir(cleanName(clean)), isFile, func(n string) bool { return !isFile(n) }) {
			return p, errNotGranted(name)
		}
		if p.exists {
			return p, fmt.Errorf("%s is already there, and you did not name it", name)
		}
	}
	if !p.exists {
		return p, checkNewName(path.Base(p.path), named)
	}
	return p, nil
}

//go:embed prelude_write.js
var writePreludeSource string

var writePrelude = sync.OnceValue(func() *goja.Program { return goja.MustCompile("lt", writePreludeSource, false) })

// offerWrite gives the script write(name, text) and what helps with file names.
func offerWrite(vm *goja.Runtime, write func(name, text string) error) error {
	err := vm.Set("write", func(call goja.FunctionCall) goja.Value {
		text, ok := call.Argument(1).(goja.String)
		name, named := call.Argument(0).(goja.String)
		if !ok || !named || len(call.Arguments) != 2 {
			// Anything else would turn into "undefined" or "a,b" in a file.
			panic(vm.NewTypeError("write(name, text) takes two strings"))
		}
		if brokenHalf(name) || brokenHalf(text) {
			panic(vm.NewTypeError("the text has half of a character: cut texts with Array.from(text), not with slice"))
		}
		if err := write(name.String(), text.String()); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	})
	if err != nil {
		return err
	}
	_, err = vm.RunProgram(writePrelude())
	return err
}

// brokenHalf reports whether s has half of a surrogate pair, which cannot be
// stored in a file.
func brokenHalf(s goja.String) bool {
	if !strings.ContainsRune(s.String(), utf8.RuneError) {
		return false
	}
	for i := 0; i < s.Length(); i++ {
		switch c := s.CharAt(i); {
		case c >= 0xDC00 && c <= 0xDFFF:
			return true
		case c >= 0xD800 && c <= 0xDBFF:
			if i++; i == s.Length() || s.CharAt(i) < 0xDC00 || s.CharAt(i) > 0xDFFF {
				return true
			}
		}
	}
	return false
}

// RunWrite runs the code of a command that writes. The disk stays as it is.
func RunWrite(ctx context.Context, code string, args []string, stdin string, d Disk) (string, []Change, error) {
	return runWrite(ctx, code, args, stdin, d.withArgs(args))
}

func runWrite(ctx context.Context, code string, args []string, stdin string, src source) (string, []Change, error) {
	f := &Files{src: src}
	out, err := Run(ctx, code, Call{Args: args, Stdin: stdin, Read: f.Read, Write: f.Write})
	if f.refused != nil {
		err = f.refused // also when the code caught it and went on
	}
	if err != nil {
		return "", nil, err
	}
	changes, err := f.Changes()
	return out, changes, err
}

// Try runs the code of r on an example, in memory only, and returns the example
// with what came out.
func (r Recipe) Try(ctx context.Context, code string, e Example) (Example, error) {
	if !r.Writes {
		out, err := try(ctx, code, e, r.reach(e))
		e.Gives, e.Changes = out, nil
		return e, err
	}
	ctx, cancel := context.WithTimeout(ctx, exampleTime)
	defer cancel()
	out, changes, err := runWrite(ctx, code, e.Args, e.Stdin, trial{e})
	e.Gives, e.Changes = out, nil
	for _, c := range changes {
		if e.Changes == nil {
			e.Changes = map[string]string{}
		}
		e.Changes[c.Name] = c.New
	}
	return e, err
}

// Expect sets the text that a file must have after e, as somebody typed it: the
// line breaks and the byte order mark are those of the file.
func (e *Example) Expect(name, text string) {
	s := trial{*e}
	old, exists := s.file(name)
	f := &Files{src: s}
	for _, n := range slices.Sorted(maps.Keys(e.Files)) {
		f.open = append(f.open, &openFile{place: place{text: e.Files[n], exists: true}})
	}
	o := &openFile{place: place{text: old, exists: exists}}
	changes := maps.Clone(e.Changes)
	if changes == nil {
		changes = map[string]string{}
	}
	if was, ok := changes[name]; ok && exists && !strings.HasSuffix(old, "\n") && strings.HasSuffix(was, "\n") && !strings.HasSuffix(text, "\n") {
		text += "\n" // nobody types the last line break
	}
	if changes[name] = f.finish(o, text); exists && changes[name] == old {
		delete(changes, name)
	}
	e.Changes = changes
}

// SameResult reports whether two uses came out the same: the text as Same sees
// it, and the files exactly.
func (e Example) SameResult(o Example) bool {
	return Same(e.Gives, o.Gives) && maps.Equal(slashedKeys(e.Changes), slashedKeys(o.Changes))
}

// agrees is SameResult for two versions of a command. A line break at the end
// of a file is no reason to ask the user.
func (e Example) agrees(o Example) bool {
	return Same(e.Gives, o.Gives) && maps.EqualFunc(slashedKeys(e.Changes), slashedKeys(o.Changes), func(a, b string) bool {
		return strings.TrimRight(a, "\r\n") == strings.TrimRight(b, "\r\n")
	})
}

func slashedKeys(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[slashed(k)] = v
	}
	return out
}

// outcome names the result of e for the model.
func (e Example) outcome(writes bool, cut func(string) string) string {
	if !writes {
		return quote(cut(e.Gives))
	}
	files := make(map[string]string, len(e.Changes))
	for n, text := range e.Changes {
		files[n] = cut(text)
	}
	s := "changed files " + quote(files)
	if e.Gives != "" {
		s += " and the text " + quote(cut(e.Gives))
	}
	return s
}

// The kinds of wishes.
const (
	needsFiles   = "FILES"
	needsPrint   = "PRINT"
	needsLook    = "LOOK"
	needsOutside = "OUTSIDE"
)

// needs asks what a wish takes, before anything else. Among the other questions
// of a plan, models overlook "delete the comment lines from the file", and plan
// commands that only pretend: one that prints a made-up number for "end the
// process that uses the most memory".
func (b Builder) needs(ctx context.Context, wish string) (string, error) {
	answer, err := b.Ask(ctx, []client.ChatMessage{{Role: "user", Content: `A user wants a small terminal command. In their words:
` + wish + `

The command can only work with its arguments, the text of standard input, the text of files that the user names, today's date and time, and random numbers. It can calculate, print text, and change or make text files.
What does their wish need?
- FILES: when it runs, it should change or make text files on disk.
- PRINT: it prints a result and leaves every file as it is. Text from standard input can only be printed. If their words fit both, it prints.
- LOOK: it only prints a result, but has to find out by itself what is on this computer: which files are in a folder, how big or old they are, what is in files that the user does not name, what a program keeps on this computer (such as installed games, settings or bookmarks), or the state of the computer, such as running programs or free space. If the user pipes in or names the text it works on, that is not LOOK.
- OUTSIDE: its main job needs the network or an account on a website, or it has to start, stop or control programs, change settings of the computer, or delete, move or rename files.
Answer with one word: FILES, LOOK, PRINT or OUTSIDE.`}})
	return strings.Trim(strings.TrimSpace(answer), ".*`\""), err
}

// likeReal makes sample number i more like what users have. Models leave out the
// line break at the end of a file and name files without a folder, and then the
// command was never tried with them.
func (e *Example) likeReal(i int) {
	if i%2 == 0 {
		for name, text := range e.Files {
			if text != "" && !strings.HasSuffix(text, "\n") {
				e.Files[name] = text + "\n"
			}
		}
	}
	if i == 1 { // some files lack it, and then texts run together
		for name, text := range e.Files {
			e.Files[name] = strings.TrimSuffix(text, "\n")
		}
	}
	if i != 1 || slices.ContainsFunc(slices.Collect(maps.Keys(e.Files)), func(n string) bool { return strings.ContainsAny(n, `/\`) }) {
		return
	}
	files := map[string]string{}
	for name, text := range e.Files {
		if !slices.Contains(e.Args, name) {
			return // named in some other way, such as --in=name
		}
		files["data/"+name] = text
	}
	e.Args = slices.Clone(e.Args)
	for j, a := range e.Args {
		if _, ok := e.Files[a]; ok {
			e.Args[j] = "data/" + a
		}
	}
	e.Files = files
}

const writeTools = "- write(name, text) sets the whole new text of a file; it returns nothing. It can change the files named in args. It can make new files only next to a file named in args or in a folder named in args. It cannot delete or rename.\n" +
	"- beside(file, newName) returns the path of newName in the folder of file. inFolder(folder, newName) does it for a folder. Always make the path of a new file with one of them.\n" +
	"- baseName(path) returns the name without its folder.\n" +
	"- safeName(text) makes any text fit for a file name and leaves good names alone. Use it for names that come from data.\n" +
	"read() gives \\n for every line break, and a changed file keeps its own line breaks and encoding: do not care about them. " +
	"Most files end with a line break, some do not, and some are empty: lines(read(name)) treats them alike. " +
	"In text.replace(a, b) a $ in the string b is special: where b has text of the user, give a function instead. " +
	"Files are written only through write(). Return \"\" unless the user wants to see text too: no message like \"done\".\n"

// checkWrites checks the parts of a recipe that are about writing.
func (r Recipe) checkWrites() error {
	changes := false
	for i, e := range r.Examples {
		if len(e.Changes) == 0 {
			continue
		}
		changes = true
		if !r.Writes {
			return fmt.Errorf("example %d of recipe %q changes files, but the recipe does not say writes: true", i+1, r.Name)
		}
		for name, text := range e.Changes {
			if _, err := (trial{e}).find(name, true); err != nil {
				return fmt.Errorf("example %d of recipe %q: %w", i+1, r.Name, err)
			}
			if err := checkText(name, text); err != nil {
				return fmt.Errorf("example %d of recipe %q: %w", i+1, r.Name, err)
			}
		}
	}
	if r.Writes && !changes {
		return fmt.Errorf("recipe %q says that it writes, but no example changes a file", r.Name)
	}
	return nil
}
