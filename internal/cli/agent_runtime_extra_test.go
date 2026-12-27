package cli

import (
	"bufio"
	"os/exec"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/plans"
)

func TestAgentPlanInAResumedSession(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("hello"), answer("the plan"))
	sessionName = "s"
	t.Cleanup(func() { sessionName = "" })
	for _, plan := range []bool{false, true} {
		agentPlan = plan
		if err := runAgent(agentCmd, []string{"add a flag"}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains((*bodies)[len(*bodies)-1], "PLAN MODE"); got != plan {
			t.Errorf("plan %v: the model was told to plan = %v", plan, got)
		}
	}
	if saved, _ := plans.List(); len(saved) != 1 || saved[0].Task != "add a flag" {
		t.Errorf("plans = %+v", saved)
	}
}

func TestReplPlanRunNeedsAPlan(t *testing.T) {
	bodies, _ := agentSandbox(t)
	var out strings.Builder
	if err := runAgenticChat(bufio.NewReader(strings.NewReader("/plan run\nexit\n")), &out); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 0 || !strings.Contains(out.String(), "No plan yet") {
		t.Errorf("%d requests\n%s", len(*bodies), out.String())
	}
}

func TestFromPlanUnknownNameFailsBeforeAnyRequest(t *testing.T) {
	bodies, _ := agentSandbox(t)
	agentFromPlan = "no-such-plan"
	if err := runAgent(agentCmd, nil); err == nil || len(*bodies) != 0 {
		t.Errorf("err %v, %d requests", err, len(*bodies))
	}
}

// One map per conversation: at the head of the first question, not in the
// system prompt, rebuilt in place when the conversation is resumed.
func TestRepoMapIsRefreshedOnResume(t *testing.T) {
	agentSandbox(t, answer("a"), answer("b"), answer("c"))
	cfg.RepoMap = true
	sessionName = "map"
	t.Cleanup(func() { sessionName = "" })
	put(t, "store/store.go", "package store\n\nfunc OpenStore() {}\n")
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	run := func(task string) []client.ChatMessage {
		if err := runAgent(agentCmd, []string{task}); err != nil {
			t.Fatal(err)
		}
		msgs, err := loadSession("map")
		if err != nil {
			t.Fatal(err)
		}
		return msgs
	}
	first := run("fix the store")
	if block, rest := splitRepoMap(first[1].Content); !strings.Contains(block, "OpenStore") || rest != "fix the store" || visibleText(first[1].Content) != rest {
		t.Errorf("first question = %q", first[1].Content)
	}
	if strings.Contains(first[0].Content, "OpenStore") {
		t.Error("the map must not be in the system prompt")
	}
	if same := run("again"); same[1].Content != first[1].Content {
		t.Error("an unchanged repository must keep the same map, or the prompt cache is lost")
	}
	put(t, "store/store.go", "package store\n\nfunc ReopenedStore() {}\n")
	last := run("once more")
	if block, _ := splitRepoMap(last[1].Content); !strings.Contains(block, "ReopenedStore") || strings.Contains(block, "OpenStore") {
		t.Errorf("stale map: %q", block)
	}
	for _, m := range last[2:] {
		if block, _ := splitRepoMap(m.Content); block != "" {
			t.Error("a conversation carries one map")
		}
	}
}

func TestFailedPlanRunCanBeRepeated(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("the plan"), toolCall("no_such_tool", `{}`), answer("built"))
	var out strings.Builder
	in := "/plan\nadd a flag\n/plan run\n/plan run\nexit\n"
	if err := runAgenticChat(bufio.NewReader(strings.NewReader(in)), &out); err != nil {
		t.Fatal(err)
	}
	if len(*bodies) != 3 || !strings.Contains((*bodies)[2], "the plan") {
		t.Errorf("%d requests; output:\n%s", len(*bodies), out.String())
	}
}
