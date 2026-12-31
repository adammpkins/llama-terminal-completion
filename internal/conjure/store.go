package conjure

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// nameRe is all a command name may be: short, lowercase, and safe to use as a
// folder name on every operating system.
var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ValidName reports whether name may be used for a command.
func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%q is not a valid command name: names are 1 to 40 characters of a-z, 0-9, '-' or '_', starting with a letter or digit", name)
	}
	if isDeviceName(name) {
		return fmt.Errorf("%q is not a valid command name: it is a reserved Windows device name (con, prn, aux, nul, com0-com9, lpt0-lpt9)", name)
	}
	return nil
}

// isDeviceName covers the names Windows treats as devices, so a command
// called "con" would misbehave on that platform.
func isDeviceName(name string) bool {
	switch name {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(name) == 4 && name[3] >= '0' && name[3] <= '9' {
		switch name[:3] {
		case "com", "lpt":
			return true
		}
	}
	return false
}

// YAML renders the recipe as the text people share.
func (r Recipe) YAML() ([]byte, error) {
	// The YAML library writes some texts, such as those that begin with an
	// empty line and spaces, so that it cannot read them. They go in as numbers
	// and are put back in quotes.
	var hard []string
	safe := reflect.New(reflect.TypeOf(r)).Elem()
	swapTexts(safe, reflect.ValueOf(r), func(s string) string {
		plain := strings.TrimSpace(s) != "" && strings.TrimSpace(s) == strings.TrimSuffix(s, "\n")
		if s == "" || s[0] != 0 && (plain || !strings.Contains(s, "\n")) {
			return s
		}
		hard = append(hard, s)
		return fmt.Sprintf("\x00%d", len(hard)-1)
	})
	var n yaml.Node
	if err := n.Encode(safe.Interface()); err != nil {
		return nil, err
	}
	var restore func(*yaml.Node)
	restore = func(n *yaml.Node) {
		if i, err := strconv.Atoi(strings.TrimPrefix(n.Value, "\x00")); err == nil && n.Value[0] == 0 && i < len(hard) {
			n.Value, n.Style = hard[i], yaml.DoubleQuotedStyle
		}
		for _, c := range n.Content {
			restore(c)
		}
	}
	restore(&n)
	return yaml.Marshal(&n)
}

// swapTexts copies from to to, with every string changed by f.
func swapTexts(to, from reflect.Value, f func(string) string) {
	switch from.Kind() {
	case reflect.String:
		to.SetString(f(from.String()))
	case reflect.Struct:
		for i := range from.NumField() {
			if !from.Type().Field(i).IsExported() {
				continue
			}
			swapTexts(to.Field(i), from.Field(i), f)
		}
	case reflect.Slice:
		if !from.IsNil() {
			to.Set(reflect.MakeSlice(from.Type(), from.Len(), from.Len()))
			for i := range from.Len() {
				swapTexts(to.Index(i), from.Index(i), f)
			}
		}
	case reflect.Map:
		if !from.IsNil() {
			to.Set(reflect.MakeMap(from.Type()))
			for _, k := range slices.SortedFunc(slices.Values(from.MapKeys()), func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) }) {
				v := reflect.New(from.Type().Elem()).Elem()
				swapTexts(v, from.MapIndex(k), f)
				to.SetMapIndex(k, v)
			}
		}
	default:
		to.Set(from)
	}
}

// ParseRecipe reads one recipe from its YAML text.
func ParseRecipe(b []byte) (Recipe, error) {
	if len(b) > 256<<10 {
		return Recipe{}, fmt.Errorf("recipe is %d bytes; the limit is 256 KiB", len(b))
	}
	var r Recipe
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true) // a typo'd field should fail, not vanish silently
	if err := d.Decode(&r); err != nil {
		return Recipe{}, fmt.Errorf("read recipe: %w", err)
	}
	// A file holds exactly one recipe: a second document means two commands
	// got mixed into one file.
	var extra struct{}
	if err := d.Decode(&extra); err != io.EOF {
		if err == nil {
			return Recipe{}, fmt.Errorf("recipe has more than one document")
		}
		return Recipe{}, fmt.Errorf("read recipe: %w", err)
	}
	if err := ValidName(r.Name); err != nil {
		return Recipe{}, err
	}
	if strings.TrimSpace(r.About) == "" {
		return Recipe{}, fmt.Errorf("recipe %q needs an about field", r.Name)
	}
	if len(r.Examples) < 1 {
		return Recipe{}, fmt.Errorf("recipe %q needs at least one example", r.Name)
	}
	if err := r.checkWrites(); err != nil {
		return Recipe{}, err
	}
	if err := r.checkNeeds(); err != nil {
		return Recipe{}, err
	}
	return r, nil
}

// Store keeps commands in a directory, one folder per command.
type Store struct {
	Dir string
}

// writeFile puts data at path without ever leaving a half-written file
// behind: write to a temporary file in the same folder, then rename it into
// place, which is atomic on a local filesystem.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("set mode on %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("put %s in place: %w", path, err)
	}
	return nil
}

// Save writes the command under Dir/<name>. The recipe is written last, so
// the recipe, which describes the code, is the step that commits the update:
// if saving stops halfway, the old recipe is still the truth.
func (s Store) Save(r Recipe, code string) error {
	if err := ValidName(r.Name); err != nil {
		return err
	}
	dir := filepath.Join(s.Dir, r.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make folder for %q: %w", r.Name, err)
	}
	b, err := r.YAML()
	if err != nil {
		return fmt.Errorf("encode %q: %w", r.Name, err)
	}
	if _, err := ParseRecipe(b); err != nil {
		return fmt.Errorf("save %q: it could not be read back: %w", r.Name, err)
	}
	if err := writeFile(filepath.Join(dir, "code.js"), []byte(code)); err != nil {
		return fmt.Errorf("save %q: %w", r.Name, err)
	}
	if err := writeFile(filepath.Join(dir, "recipe.yaml"), b); err != nil {
		return fmt.Errorf("save %q: %w", r.Name, err)
	}
	return nil
}

// allowedFile holds what the user approved for a command on this computer.
const allowedFile = "allowed.yaml"

// SaveGrant keeps what the user approved. It is not part of the recipe.
func (s Store) SaveGrant(name string, g Grant) error {
	if err := ValidName(name); err != nil {
		return err
	}
	b, err := yaml.Marshal(g)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.Dir, name, allowedFile), b)
}

// Grant returns what the user approved for r, and whether that still fits it.
func (s Store) Grant(r Recipe) (Grant, bool) {
	var g Grant
	b, err := os.ReadFile(filepath.Join(s.Dir, r.Name, allowedFile))
	if err != nil {
		return g, false
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if d.Decode(&g) != nil || !g.Fits(r.Needs) {
		return Grant{}, false
	}
	return g, true
}

// Load reads the recipe and code for one command.
func (s Store) Load(name string) (Recipe, string, error) {
	if err := ValidName(name); err != nil {
		return Recipe{}, "", err
	}
	rb, err := os.ReadFile(filepath.Join(s.Dir, name, "recipe.yaml"))
	if err != nil {
		return Recipe{}, "", fmt.Errorf("command %q not found: %w", name, err)
	}
	cb, err := os.ReadFile(filepath.Join(s.Dir, name, "code.js"))
	if err != nil {
		return Recipe{}, "", fmt.Errorf("command %q has no code.js: %w", name, err)
	}
	r, err := ParseRecipe(rb)
	if err != nil {
		return Recipe{}, "", fmt.Errorf("command %q: %w", name, err)
	}
	if r.Name != name {
		return Recipe{}, "", fmt.Errorf("command %q: its recipe is named %q", name, r.Name)
	}
	return r, string(cb), nil
}

// Has reports whether the command is present and complete.
func (s Store) Has(name string) bool {
	if ValidName(name) != nil {
		return false
	}
	_, err1 := os.Stat(filepath.Join(s.Dir, name, "recipe.yaml"))
	_, err2 := os.Stat(filepath.Join(s.Dir, name, "code.js"))
	return err1 == nil && err2 == nil
}

// List returns every loadable command, sorted by name. A missing store
// directory is just an empty store; a folder whose recipe is broken or
// missing is left out rather than failing the whole listing.
func (s Store) List() ([]Recipe, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s: %w", s.Dir, err)
	}
	var out []Recipe
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.Dir, e.Name(), "recipe.yaml"))
		if err != nil {
			continue
		}
		r, err := ParseRecipe(b)
		if err != nil {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Remove deletes the command's files and then its folder. It refuses to
// touch anything else: os.Remove on the folder only succeeds once it is
// empty.
func (s Store) Remove(name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	dir := filepath.Join(s.Dir, name)
	for _, f := range []string{allowedFile, "recipe.yaml", "code.js"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && (f != allowedFile || !errors.Is(err, os.ErrNotExist)) {
			return fmt.Errorf("remove command %q: %w", name, err)
		}
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("remove command %q: %w", name, err)
	}
	return nil
}
