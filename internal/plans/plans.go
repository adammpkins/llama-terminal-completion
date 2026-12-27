// Package plans stores work plans as Markdown files in the user's config
// directory (<config>/lt/plans), never in the project folder, so saving a
// plan can never dirty the user's repository.
package plans

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Plan is a saved work plan: the task it was written for, the context it was
// written in, and the plan text itself.
type Plan struct {
	Name    string
	Task    string
	CWD     string
	Model   string
	Created time.Time
	Body    string
}

// configDirFunc and nowFunc are seams so tests can point the store at a
// temporary directory and freeze time.
var (
	configDirFunc = os.UserConfigDir
	nowFunc       = time.Now
)

// planNameRe is the only shape a plan name may take; it keeps Load from ever
// joining a path onto the plans directory.
var planNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// planHeader is the YAML front matter stored above each plan body.
type planHeader struct {
	Task    string `yaml:"task"`
	CWD     string `yaml:"cwd"`
	Model   string `yaml:"model"`
	Created string `yaml:"created"`
}

// Dir returns the directory where plan Markdown files are stored.
func Dir() (string, error) {
	dir, err := configDirFunc()
	if err != nil {
		return "", fmt.Errorf("user config dir: %w", err)
	}
	return filepath.Join(dir, "lt", "plans"), nil
}

// Save writes p as a new plan file and returns it with Name and Created
// filled in. It never overwrites an existing plan: on a name clash a "-2",
// "-3", ... suffix is appended until a free name is found.
func Save(p Plan) (Plan, error) {
	if strings.TrimSpace(p.Body) == "" {
		return Plan{}, errors.New("plan body must not be blank")
	}
	now := nowFunc().UTC().Truncate(time.Second)
	base := now.Format("20060102-150405") + "-" + slug(firstLine(p.Task))
	dir, err := Dir()
	if err != nil {
		return Plan{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Plan{}, fmt.Errorf("create plans dir: %w", err)
	}
	p.Name = base
	p.Created = now
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		p.Name = name
		path := filepath.Join(dir, name+".md")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if !errors.Is(err, os.ErrExist) {
				return Plan{}, fmt.Errorf("create plan %s: %w", name, err)
			}
			continue
		}
		data, err := render(p)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return Plan{}, err
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return Plan{}, fmt.Errorf("write plan %s: %w", name, err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(path)
			return Plan{}, fmt.Errorf("close plan %s: %w", name, err)
		}
		return p, nil
	}
}

// Load returns the plan with the given name. "last" resolves to the most
// recently created plan; any other name must be a bare file stem (a trailing
// ".md" is accepted and dropped).
func Load(name string) (Plan, error) {
	if name == "last" {
		all, err := List()
		if err != nil {
			return Plan{}, err
		}
		if len(all) == 0 {
			return Plan{}, errors.New("no saved plans")
		}
		return all[0], nil
	}
	return loadByName(strings.TrimSuffix(name, ".md"))
}

// List returns all saved plans, newest first by Created time and, for equal
// times, by name descending. Files that are not plans or do not parse are
// ignored; a missing plans directory yields an empty list.
func List() ([]Plan, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Plan{}, nil
		}
		return nil, fmt.Errorf("read plans dir: %w", err)
	}
	out := make([]Plan, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		p, err := loadByName(strings.TrimSuffix(e.Name(), ".md"))
		if err != nil {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// loadByName reads and parses one plan by its bare name, rejecting anything
// that is not a safe file stem.
func loadByName(name string) (Plan, error) {
	if !planNameRe.MatchString(name) {
		return Plan{}, fmt.Errorf("invalid plan name %q", name)
	}
	dir, err := Dir()
	if err != nil {
		return Plan{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, name+".md"))
	if err != nil {
		return Plan{}, fmt.Errorf("read plan %s: %w", name, err)
	}
	return parse(name, data)
}

// render serialises p in the on-disk format: a YAML front matter block
// between two "---" lines, then the body.
func render(p Plan) ([]byte, error) {
	hb, err := yaml.Marshal(planHeader{
		Task:    p.Task,
		CWD:     p.CWD,
		Model:   p.Model,
		Created: p.Created.Format(time.RFC3339),
	})
	if err != nil {
		return nil, fmt.Errorf("encode plan header: %w", err)
	}
	return []byte("---\n" + string(hb) + "---\n" + p.Body), nil
}

// parse turns raw plan file bytes into a Plan.
func parse(name string, data []byte) (Plan, error) {
	hdr, body, err := splitDoc(data)
	if err != nil {
		return Plan{}, fmt.Errorf("plan %s: %w", name, err)
	}
	var h planHeader
	if err := yaml.Unmarshal(hdr, &h); err != nil {
		return Plan{}, fmt.Errorf("plan %s: %w", name, err)
	}
	created, err := time.Parse(time.RFC3339, h.Created)
	if err != nil {
		return Plan{}, fmt.Errorf("plan %s: invalid created %q: %w", name, h.Created, err)
	}
	return Plan{
		Name:    name,
		Task:    h.Task,
		CWD:     h.CWD,
		Model:   h.Model,
		Created: created,
		Body:    string(body),
	}, nil
}

// splitDoc splits a plan file into its YAML front matter and body. The front
// matter is delimited by the first pair of "---" lines; later "---" lines
// belong to the body. CRLF line endings in the header are accepted.
func splitDoc(data []byte) (hdr, body []byte, err error) {
	s := string(data)
	line, next, _ := readLine(s, 0)
	if strings.TrimSuffix(line, "\r") != "---" {
		return nil, nil, errors.New("missing opening --- line")
	}
	hdrStart := next
	i := next
	for {
		var ok bool
		line, next, ok = readLine(s, i)
		if strings.TrimSuffix(line, "\r") == "---" {
			return []byte(s[hdrStart:i]), []byte(s[next:]), nil
		}
		if !ok {
			return nil, nil, errors.New("missing closing --- line")
		}
		i = next
	}
}

// readLine returns the line starting at off (without its terminator) and the
// offset just past the terminator. ok is false when no newline follows.
func readLine(s string, off int) (line string, next int, ok bool) {
	nl := strings.IndexByte(s[off:], '\n')
	if nl < 0 {
		return s[off:], len(s), false
	}
	return s[off : off+nl], off + nl + 1, true
}

// firstLine returns the text before the first newline, or s when it has none.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// slug reduces s to lowercase a-z0-9 with runs of other characters collapsed
// to single dashes, capped at 50 bytes. It returns "plan" when nothing
// survives.
func slug(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			prevDash = false
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.TrimSuffix(b.String(), "-")
	if len(out) > 50 {
		out = strings.TrimSuffix(out[:50], "-")
	}
	if out == "" {
		return "plan"
	}
	return out
}
