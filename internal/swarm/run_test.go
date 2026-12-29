package swarm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

func TestRunAll(t *testing.T) {
	target := func(name string) models.Target {
		return models.Target{Name: name, Model: name, MaxParallel: 1}
	}
	jobs := []Job{
		{Target: target("good"), Run: func(context.Context) (string, error) { return "answer", nil }},
		{Target: target("bad"), Run: func(context.Context) (string, error) { return "half", errors.New("broken") }},
		{Target: target("panics"), Run: func(context.Context) (string, error) { panic("oops") }},
		{Target: target("last"), Run: func(context.Context) (string, error) { return "fine", nil }},
	}
	states := map[string][]string{} // an unguarded map: on must not be called concurrently
	got := RunAll(t.Context(), NewScheduler(nil, ""), jobs, func(name, state string) { states[name] = append(states[name], state) })
	for i, want := range []struct{ name, text, err string }{
		{"good", "answer", ""}, {"bad", "", "broken"}, {"panics", "", "panic: oops"}, {"last", "fine", ""},
	} {
		o := got[i]
		errText := ""
		if o.Err != nil {
			errText = o.Err.Error()
		}
		if o.Name != want.name || o.Text != want.text || errText != want.err {
			t.Errorf("outcome %d = %+v, want %+v", i, o, want)
		}
	}
	want := map[string][]string{
		"good": {"waiting", "running", "done"}, "bad": {"waiting", "running", "failed"},
		"panics": {"waiting", "running", "failed"}, "last": {"waiting", "running", "done"},
	}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("states = %v", states)
	}
}

func TestRunAllStopsStartingWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ran := 0
	job := Job{Target: models.Target{Name: "m", Model: "m", MaxParallel: 1}, Run: func(ctx context.Context) (string, error) {
		ran++ // one at a time, as MaxParallel is 1
		cancel()
		return "", ctx.Err()
	}}
	for _, o := range RunAll(ctx, NewScheduler(nil, ""), []Job{job, job, job}, nil) {
		if o.Err == nil || !strings.Contains(o.Err.Error(), "canceled") {
			t.Errorf("err = %v", o.Err)
		}
	}
	if ran != 1 {
		t.Errorf("%d jobs ran after the cancel", ran-1)
	}
}
