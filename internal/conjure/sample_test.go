package conjure

import (
	"context"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

const films = "\"Status\",\"GB\",\"Path\"\n\"gaps\",\"2.8\",\"Movies\\Ninjas.mkv\"\n\"gaps\",\"3.9\",\"Movies\\Home.mkv\"\n\"gaps\",\"1\",\"a\"\n\"gaps\",\"1\",\"b\"\n\"gaps\",\"1\",\"c\"\n\"gaps\",\"1\",\"secret row\"\n"

func TestSampleStart(t *testing.T) {
	if got := (Sample{Text: films}).Start(); !strings.HasPrefix(got, `"Status","GB","Path"`) || strings.Contains(got, "secret row") {
		t.Errorf("start = %q", got)
	}
	if got := (Sample{Text: strings.Repeat("ä", 9000)}).Start(); len(got) > sampleLine+4 || !strings.HasSuffix(got, "ä…") {
		t.Errorf("a long line is not cut between letters: %d bytes", len(got))
	}
}

func TestSampleGroundsTheCommand(t *testing.T) {
	var asked []string
	b := Builder{Sample: &Sample{Name: "films.csv", Text: films}, Ask: func(_ context.Context, m []client.ChatMessage) (string, error) {
		q := m[len(m)-1].Content
		asked = append(asked, q)
		switch {
		case strings.Contains(q, "PRINT or OUTSIDE"):
			return "PRINT", nil
		case strings.Contains(q, `"uses"`):
			return `{"usage":"big <file>","expects":"A column Name.","uses":[{"args":["x.csv"],"files":{"x.csv":"GB,Path\n1,a\n"}}]}`, nil
		}
		return "throw 1", nil
	}}
	p, err := b.Plan(t.Context(), "big", "the biggest file")
	if err != nil {
		t.Fatal(err)
	}
	if p.Expects != "" || len(p.Uses) != 2 || !p.Uses[0].Real || p.Uses[0].Args[0] != "films.csv" || p.Uses[0].Files["films.csv"] != films || p.Uses[1].Real {
		t.Errorf("plan = %+v", p)
	}
	_, _, _ = b.Build(t.Context(), Recipe{Name: "big", Usage: "big", About: "x"}, p.Uses, "", "")
	for _, q := range asked {
		if strings.Contains(q, "secret row") {
			t.Errorf("more than the start went to the model:\n%s", q)
		}
	}
	if !strings.Contains(asked[1], `"Status","GB","Path"`) || !strings.Contains(asked[2], `"Status","GB","Path"`) {
		t.Error("the model did not see the headers for the plan or for the code")
	}
	if !strings.Contains(asked[3], "gives an empty text") && !strings.Contains(asked[3], "Fix it") {
		t.Errorf("a version that fails was not improved: %s", asked[3])
	}
	two := Sample{Name: "f.csv", Text: films}.use([]Example{{Args: []string{"a", "GB", "b"}, Files: map[string]string{"a": "1", "b": "2"}}})
	if strings.Join(two.Args, " ") != "f.csv GB b" || two.Files["f.csv"] != films || two.Files["b"] != "2" || len(two.Files) != 2 {
		t.Errorf("two files = %+v", two)
	}
	piped := Sample{Text: films}.use([]Example{{Args: []string{"GB"}, Stdin: "made up"}})
	if piped.Stdin != films || len(piped.Args) != 1 || !piped.Real {
		t.Errorf("piped = %+v", piped)
	}
}

func TestSampleShapes(t *testing.T) {
	got := (Sample{Text: "Name;Size;Left\nx;1.234,5;\ny;2,8 GB;3\nz;17;\n"}).Shapes()
	for _, want := range []string{"3 rows", `';'`, "- Name: a\n", "- Size: 9  9,9 a  9.9,9\n", "- Left: 9 (2 empty)\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	for _, text := range []string{"", "one line", "a, b\nplain text, with, commas\nmore\n"} {
		if got := (Sample{Text: text}).Shapes(); got != "" {
			t.Errorf("%q is no table: %s", text, got)
		}
	}
}

func TestEmptyForRealTextIsTriedAgain(t *testing.T) {
	answers := []string{`function main() { return "" }`, `function main() { return "Home" }`}
	b := Builder{Sample: &Sample{Text: films}, Ask: func(context.Context, []client.ChatMessage) (string, error) {
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}}
	_, res, err := b.Build(t.Context(), Recipe{Name: "big", Usage: "big", About: "x"}, []Example{{Stdin: films, Real: true}}, "", "")
	if err != nil || res[0].Gives != "Home" {
		t.Errorf("%+v %v", res, err)
	}
}

func TestSampleCopied(t *testing.T) {
	table := Sample{Text: "Status,Number,Path\nunreadable,12345678,Movies\\3 Ninjas (1992).mkv\nunreadable,2,b\nunreadable,3,c\n"}
	json := Sample{Text: `{"customer_name": "Grace Hopper", "kind": "x"}`}
	conf := Sample{Text: "server_address = db.example.internal\n"}
	for _, tt := range []struct {
		s    Sample
		text string
		want bool
	}{
		{table, "Status,Number,Path\nunreadable,5,Films/Up.mkv\n", false},
		{table, "Path\nMovies/3 Ninjas (1992).mkv\n", true},
		{table, "Number\n12345678\n", true},
		{json, `{"customer_name": "Ann Example"}`, false},
		{json, `{"customer_name": "grace hopper"}`, true},
		{conf, "server_address = host.test\n", false},
		{conf, "x = db.example.internal\n", true},
	} {
		if got := tt.s.copied(tt.text); got != tt.want {
			t.Errorf("copied(%q) = %v", tt.text, got)
		}
	}
}

func TestPlanKeepsRealValuesOut(t *testing.T) {
	leak := `{"stdin":"GB,Path\n1,Movies/Ninjas.mkv\n"}`
	fine := `{"stdin":"GB,Path\n1,Films/Up.mkv\n"}`
	for _, tt := range []struct {
		plans []string
		left  int // uses besides the real one, 0 for an error
	}{
		{[]string{leak, fine}, 1},
		{[]string{leak + "," + fine, leak + "," + fine}, 1},
		{[]string{leak, leak, leak}, 0},
	} {
		i := 0
		b := Builder{Sample: &Sample{Text: films}, Ask: func(_ context.Context, m []client.ChatMessage) (string, error) {
			if strings.Contains(m[0].Content, "PRINT or OUTSIDE") {
				return "PRINT", nil
			}
			i++
			return `{"usage":"big","uses":[` + tt.plans[i-1] + `]}`, nil
		}}
		p, err := b.Plan(t.Context(), "big", "x")
		if (err != nil) != (tt.left == 0) || err == nil && (len(p.Uses) != tt.left+1 || !p.Uses[0].Real || i != len(tt.plans)) {
			t.Errorf("%v: %+v %v after %d", tt.plans, p.Uses, err, i)
		}
	}
}
