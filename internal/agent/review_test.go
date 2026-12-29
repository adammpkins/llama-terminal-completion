package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hunks"
)

const reviewOld = "one\n2\n3\n4\n5\n6\n7\n8\n9\nten\n"

// reviewRun lets the model replace reviewOld and answers the review.
func reviewRun(t *testing.T, review func(path string, hs []hunks.Hunk) ([]bool, error)) (file string, entry AuditEntry, result Event, history string) {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"path": "f.txt", "content": strings.NewReplacer("one", "ONE", "ten", "TEN").Replace(reviewOld)})
	srv := scriptedServer(t, []string{toolCallResp("c1", "write_file", string(args)), finalResp("done")})
	defer srv.Close()
	a, ws := newAgent(t, srv.URL)
	path := filepath.Join(ws.Root, "f.txt")
	if err := os.WriteFile(path, []byte(reviewOld), 0o644); err != nil {
		t.Fatal(err)
	}
	a.Confirm = func(string, string) (bool, error) { t.Error("asked the plain question"); return false, nil }
	a.Review = func(action, _ string, hs []hunks.Hunk) ([]bool, error) {
		if action != "write_file" || len(hs) != 2 {
			t.Fatalf("review of %s with %d hunks", action, len(hs))
		}
		return review(path, hs)
	}
	a.Audit = func(e AuditEntry) {
		if e.Tool == "write_file" {
			entry = e
		}
	}
	a.Emit = func(e Event) {
		if e.Kind == EventToolResult {
			result = e
		}
	}
	messages, _, err := a.RunTurn(context.Background(), []client.ChatMessage{{Role: "user", Content: "change it"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range messages {
		if m.Role == "tool" {
			history += m.Content
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), entry, result, history
}

func TestReviewKeepsOnlyAcceptedHunks(t *testing.T) {
	file, entry, result, history := reviewRun(t, func(string, []hunks.Hunk) ([]bool, error) { return []bool{true, false}, nil })
	if want := strings.Replace(reviewOld, "one", "ONE", 1); file != want {
		t.Errorf("file = %q, want %q", file, want)
	}
	if entry.Decision != "partial" || result.Declined || result.Err != nil {
		t.Errorf("entry = %+v, result = %+v", entry, result)
	}
	for _, want := range []string{"1 of 2 hunks were written to f.txt", "-ten\n+TEN\n"} {
		if !strings.Contains(history, want) {
			t.Errorf("the model is not told %q: %s", want, history)
		}
	}
	if strings.Contains(history, "+ONE") {
		t.Error("the accepted hunk is listed as refused")
	}
}

func TestReviewAllOrNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		accept   []bool
		decision string
		changed  bool
	}{
		"all":    {[]bool{true, true}, "executed", true},
		"none":   {[]bool{false, false}, "declined", false},
		"nil":    {nil, "declined", false},
		"broken": {[]bool{false}, "declined", false},
	} {
		t.Run(name, func(t *testing.T) {
			file, entry, _, _ := reviewRun(t, func(string, []hunks.Hunk) ([]bool, error) { return tt.accept, nil })
			if entry.Decision != tt.decision || (file != reviewOld) != tt.changed {
				t.Errorf("decision %q, file %q", entry.Decision, file)
			}
		})
	}
}

func TestReviewRefusesWhenTheFileChangedMeanwhile(t *testing.T) {
	for _, accept := range [][]bool{{true, false}, {true, true}} {
		file, entry, _, history := reviewRun(t, func(path string, _ []hunks.Hunk) ([]bool, error) {
			return accept, os.WriteFile(path, []byte("mine\n"), 0o644)
		})
		if file != "mine\n" || entry.Decision != "error" || !strings.Contains(history, "nothing was written") {
			t.Errorf("%v: file %q, decision %q, history %q", accept, file, entry.Decision, history)
		}
	}
}

func TestReviewErrorWritesNothing(t *testing.T) {
	file, entry, _, _ := reviewRun(t, func(string, []hunks.Hunk) ([]bool, error) { return []bool{true, true}, errors.New("no terminal") })
	if file != reviewOld || entry.Decision != "error" {
		t.Errorf("file %q, decision %q", file, entry.Decision)
	}
}
