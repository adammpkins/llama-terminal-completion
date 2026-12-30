package conjure

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// answers is a model that gives fixed answers and remembers what it was asked.
func answers(asked *[]string, list ...string) Builder {
	return Builder{Ask: func(_ context.Context, m []client.ChatMessage) (string, error) {
		if strings.Contains(m[0].Content, "PRINT or OUTSIDE") && (len(list) == 0 || list[0] != "FILES" && list[0] != "OUTSIDE") {
			return "PRINT", nil // the usual case, which most tests are not about
		}
		*asked = append(*asked, m[len(m)-1].Content)
		if len(list) == 0 {
			return "", errors.New("the model was asked too often")
		}
		a := list[0]
		list = list[1:]
		return a, nil
	}}
}

func js(body string) string {
	return "Here:\n```js\nfunction main(args, stdin) { " + body + " }\n```\n"
}

func TestPlan(t *testing.T) {
	var asked []string
	p, err := answers(&asked, "no idea", "```json\n{\"usage\":\"up\",\"details\":\"Empty input gives nothing. \\\"\\\"\",\"existing\":[\"a\",\"b\",\"c\",\"d\"],\"uses\":[{\"args\":[],\"stdin\":\"a\"},{},{},{},{}]}\n```").Plan(context.Background(), "up", "upper case")
	if err != nil || p.About != "upper case\nEmpty input gives nothing." || len(p.Uses) != 5 || len(p.Existing) != 3 || p.Uses[0].Stdin != "a" {
		t.Errorf("%+v %v", p, err)
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "upper case") {
		t.Errorf("asked %q", asked)
	}
	if _, err := answers(&asked, "x", "y").Plan(context.Background(), "up", "x"); err == nil || !strings.Contains(err.Error(), "no usable plan") {
		t.Errorf("two bad answers: %v", err)
	}
	if p, err := answers(&asked, "OUTSIDE").Plan(context.Background(), "up", "x"); err != nil || p.Cannot == "" {
		t.Errorf("outside: %+v %v", p, err) // and no plan was asked for
	}
	if p, err := answers(&asked, `{"cannot":"It needs the network."}`).Plan(context.Background(), "up", "x"); err != nil || p.Cannot == "" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestBuild(t *testing.T) {
	ctx := context.Background()
	r := Recipe{Name: "up", Usage: "up", About: "Upper case.", Examples: []Example{{Stdin: "a", Gives: "A"}}}
	uses := []Example{{Stdin: "é"}, {Args: []string{"f"}, Files: map[string]string{"f": "x"}}}
	good := js(`return (args[0] ? read(args[0]) : stdin).toUpperCase() + "\n"`)

	var asked []string
	code, res, err := answers(&asked, js("return stdin"), good).Build(ctx, r, uses, "", "")
	if err != nil || !strings.Contains(code, "toUpperCase") || len(res) != 2 || res[0].Gives != "É\n" || res[1].Gives != "X\n" {
		t.Errorf("%q %+v %v", code, res, err)
	}
	if len(asked) != 2 || !strings.Contains(asked[1], `gives "a", not "A"`) {
		t.Errorf("asked %q", asked)
	}

	// Code that fails on a use is improved; if it stays that way the user sees it.
	asked = nil
	fails := js(`if (args[0]) throw new Error("no files"); return stdin.toUpperCase()`)
	_, res, err = answers(&asked, fails, fails, fails).Build(ctx, r, uses, "", "")
	if err != nil || len(asked) != 3 || res[1].Err == nil {
		t.Errorf("%+v %v after %d", res, err, len(asked))
	}

	if _, _, err = answers(&asked, js("return 1"), js("return 2"), js("return 3")).Build(ctx, r, nil, "", ""); !errors.Is(err, ErrNoFit) {
		t.Errorf("never right: %v", err)
	}

	// Old code that still fits needs no model; one that does not is shown to it.
	asked = nil
	old := codeBlock(good)
	if code, _, err = answers(&asked).Build(ctx, r, nil, old, ""); err != nil || code != old || len(asked) != 0 {
		t.Errorf("%q %v %q", code, err, asked)
	}
	r.Examples = append(r.Examples, Example{Stdin: "", Gives: "(empty)"})
	if _, _, err = answers(&asked, js(`return stdin.toUpperCase() || "(empty)"`)).Build(ctx, r, nil, old, ""); err != nil || !strings.Contains(asked[0], "(empty)") {
		t.Errorf("%v %q", err, asked)
	}
}

func TestDraftShowsDoubts(t *testing.T) {
	// The versions differ for "c" and "f" only. Those come right after the
	// ordinary use, whichever version is kept.
	var asked []string
	var uses []Example
	for _, s := range "abcdef" {
		uses = append(uses, Example{Stdin: string(s)})
	}
	b := answers(&asked, js(`return stdin`), js(`return "cf".includes(stdin) ? "x" : stdin`))
	ask, mu := b.Ask, sync.Mutex{}
	b.Ask = func(ctx context.Context, m []client.ChatMessage) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return ask(ctx, m)
	}
	_, res, err := b.Draft(context.Background(), Recipe{Name: "up", Usage: "up", About: "x"}, uses)
	if err != nil || len(res) != maxShown {
		t.Fatalf("%+v %v", res, err)
	}
	got := ""
	for _, r := range res {
		got += r.Stdin
	}
	if got != "acfb" || res[0].Other != nil || res[1].Other == nil || res[2].Other == nil || *res[1].Other == res[1].Gives {
		t.Errorf("%s %+v", got, res)
	}
}

// pair is a model whose two versions are the two given; a repeat is the same
// version again.
func pair(a, b string) Builder {
	var mu sync.Mutex
	got := []string{a, b}
	n := 0
	return Builder{Ask: func(_ context.Context, m []client.ChatMessage) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(m) > 1 {
			return m[1].Content, nil
		}
		n++
		return got[(n-1)%2], nil
	}}
}

func TestDraftUnsure(t *testing.T) {
	uses := []Example{{Stdin: "a"}, {Stdin: "b"}, {Stdin: "c"}, {Stdin: "d"}, {Stdin: "e"}}
	same := js("return stdin")
	for _, c := range []struct {
		name, other string
		want        bool
	}{
		{"agree", same, false},
		{"three differ", js(`return "abc".includes(stdin) ? "x" : stdin`), false},
		{"four differ", js(`return "abcd".includes(stdin) ? "x" : stdin`), true},
		{"one use fails", js(`if (stdin == "e") throw new Error("no"); return stdin`), true},
	} {
		unsure := false
		b := pair(same, c.other)
		b.Unsure = func() { unsure = true }
		if _, _, err := b.Draft(context.Background(), Recipe{Name: "up", Usage: "up", About: "x"}, uses); err != nil || unsure != c.want {
			t.Errorf("%s: unsure %v, %v", c.name, unsure, err)
		}
	}
}

func TestBuildChanges(t *testing.T) {
	var asked []string
	r := Recipe{Name: "up", Usage: "up", About: "Upper case, with an exclamation mark."}
	_, res, err := answers(&asked, js(`return stdin.toUpperCase()+"!"`)).Build(context.Background(), r, []Example{{Stdin: "a"}}, js("return stdin.toUpperCase()"), "end with !")
	if err != nil || res[0].Gives != "A!" || !strings.Contains(asked[0], "end with !") {
		t.Errorf("%+v %v %q", res, err, asked)
	}
}

func TestCodeBlock(t *testing.T) {
	inner := "const f = l.startsWith(\"```\");\n"
	if got := codeBlock("text\n```js\n" + inner + "```\nmore"); got != inner {
		t.Errorf("%q", got)
	}
	if got := codeBlock("bare"); got != "bare" {
		t.Errorf("%q", got)
	}
}

func TestSame(t *testing.T) {
	if !Same("a\r\nb\r\n", "a\nb") || Same("a\n\nb", "a\nb") || Same("a ", "a") {
		t.Error("only the kind of line break may differ")
	}
}
