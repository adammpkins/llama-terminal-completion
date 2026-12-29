package swarm

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

// Job is one model's attempt at the shared task: the target it runs on and
// the function that runs it.
type Job struct {
	Target models.Target
	Run    func(ctx context.Context) (text string, err error)
}

// Outcome is what one job produced. Name is the job's display name (its
// target's name). Text holds the answer and is empty when Err is set. Waited
// is the time from RunAll's start until the scheduler admitted the job; Took
// is the time Run itself took.
type Outcome struct {
	Name   string
	Text   string
	Err    error
	Waited time.Duration
	Took   time.Duration
}

// RunAll starts every job as soon as the scheduler lets it, and returns the
// outcomes in the order of jobs. One failing job never stops the others. A
// panic in a job becomes its Err. After ctx is cancelled no further job
// starts; jobs already running receive the cancelled context. on, when
// non-nil, is called with the job name and its state ("waiting", "running",
// "done", "failed") and is never called concurrently. s must not be nil.
func RunAll(ctx context.Context, s *Scheduler, jobs []Job, on func(name, state string)) []Outcome {
	outcomes := make([]Outcome, len(jobs))
	var mu sync.Mutex
	notify := func(name, state string) {
		if on == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		on(name, state)
	}
	start := time.Now()
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcomes[i] = runJob(ctx, s, &jobs[i], start, notify)
		}()
	}
	wg.Wait()
	return outcomes
}

// runJob runs one job under the scheduler and reports its states.
func runJob(ctx context.Context, s *Scheduler, j *Job, start time.Time, notify func(name, state string)) (o Outcome) {
	o.Name = j.Target.Name
	notify(o.Name, "waiting")
	defer func() {
		if r := recover(); r != nil {
			o.Text = ""
			o.Err = fmt.Errorf("panic: %v", r)
			notify(o.Name, "failed")
		}
	}()
	release, err := s.Acquire(ctx, j.Target)
	if err != nil {
		o.Err = err
		o.Waited = time.Since(start)
		notify(o.Name, "failed")
		return o
	}
	defer release()
	o.Waited = time.Since(start)
	if err := ctx.Err(); err != nil {
		o.Err = err
		notify(o.Name, "failed")
		return o
	}
	notify(o.Name, "running")
	runStart := time.Now()
	text, runErr := j.Run(ctx)
	o.Took = time.Since(runStart)
	if runErr != nil {
		o.Err = runErr
		notify(o.Name, "failed")
		return o
	}
	o.Text = text
	notify(o.Name, "done")
	return o
}
