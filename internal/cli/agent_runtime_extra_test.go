package cli

import (
	"bufio"
	"strings"
	"testing"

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
