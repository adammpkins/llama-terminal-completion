package conjure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// Builder turns recipes into code with the help of a model.
type Builder struct {
	// Ask sends a conversation to the model and returns its answer.
	Ask func(ctx context.Context, messages []client.ChatMessage) (string, error)
	// Unsure, if set, is called by Draft when the model seems to struggle
	// with the command.
	Unsure func()
}

// Plan is what the model makes of a wish, before any code.
type Plan struct {
	Usage string `json:"usage"`
	// About is the wish in the user's own words, with the details that they
	// left open. A model that puts a wish in its own words loses some of it.
	About   string `json:"-"`
	Details string `json:"details"`
	// Cannot says why the wish is out of reach, for example because it needs
	// the network.
	Cannot string `json:"cannot"`
	// Existing are programs that may already do this. A model makes names up:
	// check them before showing any.
	Existing []string `json:"existing"`
	// Writes says that the wish needs a command that changes files.
	Writes bool `json:"writes"`
	// Uses are inputs to try the command with. They have no results yet.
	Uses []Example `json:"uses"`
}

const (
	maxUses     = 8 // what a new command is tried on
	maxShown    = 4 // what the user is asked to check of it
	buildTries  = 3
	exampleTime = 5 * time.Second
)

const tools = `You can use these ready functions; do not write your own version of them:
- parseCSV(text, separator = ",") returns an array of rows, each an array of strings (quotes handled, empty lines skipped). The header is row 0.
- formatCSV(rows, separator = ",") returns CSV text with the right quoting.
- sumExact(values) adds numbers or number strings without rounding errors and returns a string without trailing zeros. Empty values count as 0.
- mulExact(a, b) multiplies the same way. toFixedExact(value, digits) rounds, halves away from zero, and returns a string.
- lines(text) returns the lines without an empty one at the end.
`

// Plan asks what the command name should be, given what the user wants.
func (b Builder) Plan(ctx context.Context, name, wish string) (Plan, error) {
	prompt := fmt.Sprintf(`A user wants a small terminal command named %q. In their words:
%s

It gets arguments, text from standard input, and may read files that are named in its arguments. It answers with text. Only if they ask for it, it may also change files that are named in its arguments, or make new files next to them or in a folder named in its arguments.

Answer with one JSON code block, an object with:
- "writes": true when their words ask to change a file ("in place", "add to the files", "set in the file") or to make files ("save as", "one file per ...", "split into files"). Such a command changes the files itself and prints nothing. Else false: the command prints its result and leaves files alone.
- "usage": the command line, such as "%s <column>". Take it from their words if it is there. Else use as few arguments as possible, and standard input for text.
- "details": your decisions on what their words leave open, in at most four short plain sentences: the output format, the order, equal values, empty input. Do not repeat or change what they said, and add no options. Leave it empty when nothing is open.
- "existing": at most three well-known programs made for exactly this job, by the name one types, such as "jq". Usually empty. No programming languages or general text tools.
- "uses": %d short, realistic uses that succeed: the ordinary one first, then ones a careless version would get wrong. Each is an object with "args" (array of strings), "stdin" (string) and "files" (object: name to text, for every file in args that must exist; not for a folder or for a file that the command makes). No results, and no wrong uses.
- "cannot": "". Only when the main job itself is impossible without the network, starting programs, or deleting or renaming files, say so in one sentence. Limits and special cases are no reason.`, name, wish, name, maxUses)
	needs, err := b.needs(ctx, wish)
	if err != nil {
		return Plan{}, err
	}
	if needs == needsOutside {
		return Plan{Cannot: "it needs more than text, such as other programs, the network, the list of files in a folder, or deleting and renaming files. A conjured command works with its arguments, the text you pipe in and the files you name"}, nil
	}
	messages := []client.ChatMessage{{Role: "user", Content: prompt}}
	var last error
	for try := range 2 {
		answer, err := b.Ask(ctx, messages)
		if err != nil {
			return Plan{}, err
		}
		p, err := readPlan(name, answer)
		if err == nil && try == 0 && p.Cannot == "" && !p.Writes && needs == needsFiles {
			err = errors.New(`they want files changed or made; if that is so, "writes" is true and nothing is printed`)
		}
		if err == nil {
			p.About = strings.TrimSpace(strings.TrimSpace(wish) + "\n" + p.Details)
			return p, nil
		}
		last = err
		messages = append(messages, client.ChatMessage{Role: "assistant", Content: answer},
			client.ChatMessage{Role: "user", Content: "That did not work: " + err.Error() + ". Answer with the one JSON code block only."})
	}
	return Plan{}, fmt.Errorf("the model gave no usable plan: %w", last)
}

func readPlan(name, answer string) (Plan, error) {
	var p Plan
	text := codeBlock(answer)
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); 0 <= i && i < j {
		text = text[i : j+1] // the fence is not always on lines of its own
	}
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		return p, err
	}
	p.Details, p.Cannot = strings.TrimSpace(strings.ReplaceAll(p.Details, `""`, "")), strings.TrimSpace(p.Cannot)
	if p.Cannot != "" {
		return p, nil
	}
	if len(p.Uses) == 0 {
		return p, errors.New(`"uses" is empty`)
	}
	p.Uses = p.Uses[:min(len(p.Uses), maxUses)]
	p.Existing = p.Existing[:min(len(p.Existing), 3)]
	if !slices.ContainsFunc(p.Uses, func(e Example) bool { return len(e.Args) == 0 || e.Args[0] != name }) {
		for i := range p.Uses { // the command itself is not one of its arguments
			p.Uses[i].Args = p.Uses[i].Args[1:]
		}
	}
	for i := range p.Uses {
		p.Uses[i].Gives = "" // nobody has approved a result yet
		if p.Writes {
			p.Uses[i].likeReal(i)
		}
	}
	return p, nil
}

// Result is what a command gave for one use.
type Result struct {
	Example       // Gives is what it gave
	Err     error // set when it failed instead
	// Other is what a second version of the command gave, if it gave something
	// else. It marks the results that are worth a close look.
	Other *string
	// OtherChanges are the files of that other result.
	OtherChanges map[string]string
}

// ErrNoFit means that no version of the code passed the examples.
var ErrNoFit = errors.New("the model did not get it right")

// Draft writes the first version of r, twice and on its own each time. Where
// the two give different results at least one of them is wrong, so the user is
// shown those uses rather than the ones that any version gets right.
func (b Builder) Draft(ctx context.Context, r Recipe, uses []Example) (code string, results []Result, err error) {
	type version struct {
		code    string
		results []Result
		err     error
	}
	second := make(chan version, 1)
	go func() {
		var v version
		v.code, v.results, v.err = b.Build(ctx, r, uses, "", "")
		second <- v
	}()
	var v version
	v.code, v.results, v.err = b.Build(ctx, r, uses, "", "")
	w := <-second
	if v.err != nil || (w.err == nil && failures(w.results) < failures(v.results)) {
		v, w = w, v
	}
	if v.err != nil {
		return "", nil, v.err
	}
	// A sign of a model that is too weak for this, not of a wrong result: a
	// strong one rarely has a use that fails, or two versions far apart.
	if b.Unsure != nil && w.err == nil && (failures(v.results)+failures(w.results) > 0 || differences(v.results, w.results) >= maxShown) {
		b.Unsure()
	}
	var close, rest []Result
	for i, res := range v.results {
		if w.err == nil && w.results[i].Err == nil && (res.Err != nil || !res.agrees(w.results[i].Example)) {
			res.Other, res.OtherChanges = &w.results[i].Gives, w.results[i].Changes
		}
		if i == 0 || res.Other != nil || res.Err != nil {
			close = append(close, res)
		} else {
			rest = append(rest, res)
		}
	}
	results = append(close, rest...)
	return v.code, results[:min(len(results), maxShown)], nil
}

// differences counts the uses that both ran and gave different results for.
func differences(a, b []Result) (n int) {
	for i := range a {
		if a[i].Err == nil && b[i].Err == nil && !a[i].agrees(b[i].Example) {
			n++
		}
	}
	return n
}

func failures(results []Result) (n int) {
	for _, r := range results {
		if r.Err != nil {
			n++
		}
	}
	return n
}

// Build writes the code of r. Every example of r must pass. The uses have no
// approved result; a version that fails on one of them is improved too, but a
// failure that stays is returned for the user to judge. old is code to improve,
// or ""; change says in words what about it is wrong, or is "".
func (b Builder) Build(ctx context.Context, r Recipe, uses []Example, old, change string) (code string, results []Result, err error) {
	var examples strings.Builder
	for _, e := range r.Examples {
		examples.WriteString(e.describe() + " gives " + e.outcome(r.Writes, whole) + "\n")
	}
	if len(r.Examples) > 0 {
		examples.WriteString("\n")
	}
	task, ready := "that returns the output text", tools
	if r.Writes {
		task, ready = "that changes files with write() and returns the output text, usually \"\"", tools+writeTools
	}
	prompt := fmt.Sprintf("Write the command `%s` in plain JavaScript (no imports, no Node APIs): one function `main(args, stdin)` %s. "+
		"args is an array of strings, stdin a string. `read(name)` returns the text of a file named in args. For a wrong use, throw an Error with a short message.\n%s\n%s\n", r.Usage, task, ready, r.About)
	if examples.Len() > 0 {
		prompt += "Examples:\n" + examples.String()
	}
	messages := []client.ChatMessage{{Role: "user", Content: prompt + "Answer with one code block only."}}

	check := func(code string) (wrong []string, unsure []string, results []Result) {
		for _, e := range r.Examples {
			if got, err := r.Try(ctx, code, e); err != nil {
				wrong = append(wrong, e.describe()+" fails with "+quote(err.Error())+", but should give "+e.outcome(r.Writes, whole))
			} else if !got.SameResult(e) {
				wrong = append(wrong, e.describe()+" gives "+got.outcome(r.Writes, short)+", not "+e.outcome(r.Writes, whole))
			}
		}
		for _, e := range uses {
			got, err := r.Try(ctx, code, e)
			if err != nil {
				unsure = append(unsure, e.describe()+" fails with "+quote(err.Error()))
			}
			results = append(results, Result{Example: got, Err: err})
		}
		return wrong, unsure, results
	}

	if old != "" {
		wrong, _, res := check(old)
		if change != "" {
			wrong = append([]string{change}, wrong...)
		}
		if len(wrong) == 0 {
			return old, res, nil
		}
		messages = append(messages, client.ChatMessage{Role: "assistant", Content: "```js\n" + strings.TrimSpace(old) + "\n```"}, complaint(wrong))
	}
	found := false
	var why []string
	for range buildTries {
		answer, err := b.Ask(ctx, messages)
		if err != nil {
			if found {
				break // an earlier version passes the examples
			}
			return "", nil, err
		}
		next := codeBlock(answer)
		wrong, unsure, res := check(next)
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if len(wrong) == 0 {
			code, results, found = next, res, true
			if len(unsure) == 0 {
				break
			}
		}
		why = append(wrong, unsure...)
		messages = append(messages, client.ChatMessage{Role: "assistant", Content: answer}, complaint(why))
	}
	if !found {
		return "", nil, fmt.Errorf("%w: %s", ErrNoFit, why[0])
	}
	return code, results, nil
}

func complaint(problems []string) client.ChatMessage {
	return client.ChatMessage{Role: "user", Content: "Wrong:\n" + strings.Join(problems[:min(len(problems), 3)], "\n") + "\nFix it. One code block only."}
}

// Try runs code on one example.
func Try(ctx context.Context, code string, e Example) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, exampleTime)
	defer cancel()
	return Run(ctx, code, Call{Args: e.Args, Stdin: e.Stdin, Read: func(name string) (string, error) {
		if text, ok := e.Files[name]; ok {
			return text, nil
		}
		return "", fmt.Errorf("there is no file %q", name)
	}})
}

// Same compares results the way a terminal shows them: the kind of line break,
// and one at the end, make no difference.
func Same(a, b string) bool {
	plain := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	return plain(a) == plain(b)
}

// describe names the input of e for the model.
func (e Example) describe() string {
	args := e.Args
	if args == nil {
		args = []string{}
	}
	s := "args " + quote(args)
	if e.Stdin != "" {
		s += ", stdin " + quote(e.Stdin)
	}
	if len(e.Files) > 0 {
		s += ", files " + quote(e.Files)
	}
	return s
}

// quote is JSON without the escapes for web pages.
func quote(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(b.String())
}

func whole(s string) string { return s }

func short(s string) string {
	if r := []rune(s); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return s
}

var fence = regexp.MustCompile("(?ms)^```[\\w-]*[ \\t]*\\r?\\n(.*?)^```[ \\t]*\\r?$")

// codeBlock returns the longest fenced block of an answer, or all of it. A
// fence must start its line, so that code may talk about fences.
func codeBlock(answer string) string {
	best := ""
	for _, m := range fence.FindAllStringSubmatch(answer, -1) {
		if len(m[1]) > len(best) {
			best = m[1]
		}
	}
	if best == "" {
		return answer
	}
	return best
}
