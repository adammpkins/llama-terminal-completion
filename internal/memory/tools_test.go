package memory

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

func findTool(t *testing.T, s *Store, name string) tools.Tool {
	t.Helper()
	for _, tool := range Tools(s) {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("tool %q not registered", name)
	return nil
}

func TestToolsRegistered(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	all := Tools(s)
	if len(all) != 2 {
		t.Fatalf("len(Tools) = %d, want 2", len(all))
	}
	names := make(map[string]bool, len(all))
	for _, tool := range all {
		names[tool.Name()] = true
		if tool.Risk() != tools.RiskRead {
			t.Errorf("%s risk = %v, want RiskRead", tool.Name(), tool.Risk())
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.Parameters(), &schema); err != nil {
			t.Errorf("%s parameters do not parse: %v", tool.Name(), err)
			continue
		}
		if schema["type"] != "object" {
			t.Errorf("%s parameters type = %v, want object", tool.Name(), schema["type"])
		}
	}
	if !names["remember"] || !names["recall"] {
		t.Errorf("tool names = %v", names)
	}
	desc := strings.ToLower(findTool(t, s, "remember").Description())
	for _, word := range []string{"decision", "secret"} {
		if !strings.Contains(desc, word) {
			t.Errorf("remember description misses %q: %q", word, desc)
		}
	}
}

func TestRememberTool(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	fixClock(t, "2026-01-02T03:04:05Z")
	rem := findTool(t, s, "remember")
	ctx := context.Background()

	out, err := rem.Execute(ctx, []byte(`{"kind":"decision","text":"  Pick   Redis  "}`))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(out, "remembered ")
	if !strings.HasPrefix(out, "remembered ") || id == "" || id == out {
		t.Fatalf("out = %q", out)
	}
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(id) {
		t.Errorf("id %q is not 16 hex chars", id)
	}
	es := s.List()
	if len(es) != 1 || es[0].ID != id || es[0].Kind != KindDecision ||
		es[0].Text != "Pick Redis" || es[0].Source != "agent" {
		t.Errorf("stored entry = %+v", es)
	}

	out, err = rem.Execute(ctx, []byte(`{"kind":"fact","text":"pick redis"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "already known " + id; out != want {
		t.Errorf("duplicate out = %q, want %q", out, want)
	}
	if es := s.List(); len(es) != 1 || es[0].Kind != KindDecision {
		t.Errorf("duplicate changed the entry: %+v", es)
	}

	if _, err := rem.Execute(ctx, []byte(`{"kind":"opinion","text":"x"}`)); err == nil {
		t.Error("unknown kind must fail")
	}
	if _, err := rem.Execute(ctx, []byte(`{"kind":"fact","text":"   "}`)); err == nil {
		t.Error("blank text must fail")
	}
	if _, err := rem.Execute(ctx, []byte(`{`)); err == nil {
		t.Error("malformed arguments must fail")
	}

	token := "ghp_" + strings.Repeat("a", 36)
	if _, err := rem.Execute(ctx, []byte(`{"kind":"fix","text":"token is `+token+`"}`)); err != nil {
		t.Fatal(err)
	}
	es = s.List()
	var fix Entry
	for _, e := range es {
		if e.Kind == KindFix {
			fix = e
		}
	}
	if fix.Text != "token is [redacted]" || strings.Contains(fix.Text, token) {
		t.Errorf("secret was stored unredacted: %q", fix.Text)
	}
}

func TestRecallTool(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "proj"))
	seqClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Minute)
	rec := findTool(t, s, "recall")
	ctx := context.Background()

	out, err := rec.Execute(ctx, []byte(`{"query":"zebra"}`))
	if err != nil {
		t.Fatal(err)
	}
	if out != "no notes match zebra" {
		t.Errorf("empty recall = %q", out)
	}

	if _, _, err := s.Add(KindFact, "quick brown fox", "agent"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(KindDecision, "slow and steady", "agent"); err != nil {
		t.Fatal(err)
	}
	out, err = rec.Execute(ctx, []byte(`{"query":"quick fox"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "- [fact] quick brown fox"; out != want {
		t.Errorf("recall = %q, want %q", out, want)
	}

	if _, _, err := s.Add(KindFact, "quick quick fox", "agent"); err != nil {
		t.Fatal(err)
	}
	out, err = rec.Execute(ctx, []byte(`{"query":"quick fox"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "- [fact] quick quick fox\n- [fact] quick brown fox"
	if out != want {
		t.Errorf("recall order = %q, want %q", out, want)
	}

	if _, err := rec.Execute(ctx, []byte(`nope`)); err == nil {
		t.Error("malformed arguments must fail")
	}
}
