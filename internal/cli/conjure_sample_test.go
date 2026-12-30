package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/conjure"
)

const filmList = "\"Status\",\"GB\",\"Path\"\n\"gaps\",\"2.8\",\"Movies\\Ninjas.mkv\"\n\"gaps\",\"3.9\",\"Movies\\Home.mkv\"\n"

// bigPlan and bigCode are what a model makes of "the biggest file".
const (
	bigPlan = `{"usage":"big [file]","details":"","uses":[{"stdin":"GB,Path\n1,a\n2,b\n"},{"stdin":"GB,Path\n5,c\n"}]}`
	bigCode = "```js\nfunction main(args, stdin) { const rows = parseCSV(args.length ? read(args[0]) : stdin); const g = rows[0].indexOf('GB'), p = rows[0].indexOf('Path'); return rows.slice(1).sort((a, b) => b[g] - a[g])[0][p] }\n```"
	noCode  = "```js\nfunction main(args, stdin) { return '' }\n```"
)

func makeBig(t *testing.T, wish string) (string, error) {
	t.Helper()
	_, text, err := conjureOutput(t, func() error {
		_, err := conjureNew(t.Context(), "big", wish)
		return err
	})
	return text, err
}

// checkBig makes sure that the real text was used, shown and not kept.
func checkBig(t *testing.T, w *conjureWorld, text string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if !strings.Contains(w.asked[0], `"Status","GB","Path"`) {
		t.Errorf("the model did not see the headers:\n%s", w.asked[0])
	}
	if first, _, _ := strings.Cut(text, "\n2  "); !strings.Contains(first, `gives  | Movies\Home.mkv`) {
		t.Errorf("the first result is not the one for the real text:\n%s", text)
	}
	r, _, err := conjureStore().Load("big")
	if err != nil || len(r.Examples) != 2 {
		t.Fatalf("saved %+v %v", r, err)
	}
	if b, _ := r.YAML(); strings.Contains(string(b), "Movies") {
		t.Errorf("the user's text is in the recipe:\n%s", b)
	}
}

func TestConjureOffersTheFileOfTheFolder(t *testing.T) {
	for _, wish := range []string{"the biggest file in the csv", "the biggest file in broken-files.csv."} {
		t.Chdir(t.TempDir())
		if err := os.WriteFile("broken-files.csv", []byte(filmList), 0o600); err != nil {
			t.Fatal(err)
		}
		w := conjureSetup(t, "\ny\n", bigPlan, bigCode, bigCode)
		text, err := makeBig(t, wish)
		if !strings.Contains(text, "Use broken-files.csv as a sample?") {
			t.Errorf("no offer:\n%s", text)
		}
		checkBig(t, w, text, err)

		w = conjureSetup(t, "n\ny\n", bigPlan, bigCode, bigCode)
		if text, err := makeBig(t, wish); err != nil || strings.Contains(w.asked[0], "Status") {
			t.Errorf("sent after a no: %v\n%s", err, text)
		}
	}
	if err := os.WriteFile("other.CSV", []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conjureSetup(t, "2\n")
	s, err := conjureFindSample("sort the CSV")
	if err != nil || s == nil {
		t.Errorf("two files: %v %v", s, err)
	}
	if s, err := conjureFindSample("turn text into slugs"); err != nil || s != nil {
		t.Errorf("offered %v %v for a wish about no file", s, err)
	}
}

func TestConjureTakesTheSampleFromAPipe(t *testing.T) {
	w := conjureSetup(t, "", bigPlan, bigCode, bigCode)
	conjureTerminal = func() bool { return false }
	conjureConsole = func() (io.Reader, error) { return strings.NewReader("y\n"), nil }
	r, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old; _ = r.Close() }()
	_, _ = wr.WriteString(filmList)
	_ = wr.Close()
	text, err := makeBig(t, "the biggest file")
	checkBig(t, w, text, err)
}

func TestConjureSaysWhatItTakesForGranted(t *testing.T) {
	plan := strings.Replace(bigPlan, `"details"`, `"expects":"The input has a column Name.","details"`, 1)
	w := conjureSetup(t, "the column is called Path\ny\n", plan, bigPlan, bigCode, bigCode)
	text, err := makeBig(t, "the biggest file")
	if err != nil || !strings.Contains(text, "The input has a column Name.") || !strings.Contains(w.asked[1], "the column is called Path") {
		t.Errorf("%v\n%s", err, text)
	}
	w = conjureSetup(t, "\ny\n", plan, bigCode, bigCode)
	if text, err := makeBig(t, "the biggest file"); err != nil || !strings.Contains(w.asked[1], "has a column Name") {
		t.Errorf("what the user confirmed is lost: %v\n%s", err, text)
	}
}

func TestConjureCorrectsTheRealResult(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("films.csv", []byte(filmList), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := strings.Replace(bigCode, "b[g] - a[g]", "a[g] - b[g]", 1)
	w := conjureSetup(t, "1\nMovies\\Home.mkv\ny\n", bigPlan, wrong, wrong, bigCode)
	conjureSamplePath = "films.csv"
	text, err := makeBig(t, "the biggest file")
	if err != nil || !strings.Contains(w.asked[3], "Home.mkv") {
		t.Fatalf("%v\n%s", err, text)
	}
	r, _, err := conjureStore().Load("big")
	if b, _ := r.YAML(); err != nil || strings.Contains(string(b), "Movies") {
		t.Errorf("%v\n%s", err, b)
	}
	w = conjureSetup(t, "y\n", bigPlan, noCode, noCode, noCode, noCode, noCode, noCode)
	conjureSamplePath = "films.csv"
	if text, _ := makeBig(t, "the biggest file"); !strings.Contains(text, "it gives nothing for your own text") || len(w.asked) != 7 {
		t.Errorf("asked %d times\n%s", len(w.asked), text)
	}
}

func TestConjureNamesTheRealFile(t *testing.T) {
	e := conjure.Example{Real: true, Args: []string{"GB", "mine.csv", "b.csv"}, Files: map[string]string{"b.csv": "1\n2\n", "mine.csv": "one\n"}}
	for range 20 { // maps have no order
		if got := conjureUse("big", e); !strings.Contains(got, "your file mine.csv (1 line)") {
			t.Fatal(got)
		}
	}
}

func TestConjureHidesAProgramWithTheSameName(t *testing.T) {
	plan := strings.Replace(bigPlan, `"details"`, `"existing":["slugify"],"details"`, 1)
	conjureSetup(t, "y\n", plan, bigCode, bigCode)
	ask := conjureAsk
	conjureAsk = func(ctx context.Context, m []client.ChatMessage) (string, error) {
		if strings.Contains(m[0].Content, "YES or NO") {
			return "NO.", nil
		}
		return ask(ctx, m)
	}
	if text, err := makeBig(t, "the biggest file"); err != nil || strings.Contains(text, "slugify") {
		t.Errorf("%v\n%s", err, text)
	}
}
