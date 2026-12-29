package swarm

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

func target(gpu, baseURL, model string, vram float64, maxPar int) models.Target {
	return models.Target{GPU: gpu, BaseURL: baseURL, Model: model, VRAMGB: vram, MaxParallel: maxPar}
}

type result struct {
	release func()
	err     error
}

func acquireAsync(s *Scheduler, ctx context.Context, t models.Target) chan result {
	ch := make(chan result, 1)
	go func() {
		r, err := s.Acquire(ctx, t)
		ch <- result{release: r, err: err}
	}()
	return ch
}

// mustHold acquires synchronously and fails the test on error.
func mustHold(t *testing.T, s *Scheduler, ctx context.Context, tgt models.Target) func() {
	t.Helper()
	r, err := s.Acquire(ctx, tgt)
	if err != nil {
		t.Fatalf("Acquire(%s/%s): %v", tgt.BaseURL, tgt.Model, err)
	}
	return r
}

// waitFor blocks until the async acquire finishes and fails the test if it
// errored.
func waitFor(t *testing.T, ch chan result) func() {
	t.Helper()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("Acquire: %v", r.err)
		}
		return r.release
	case <-time.After(2 * time.Second):
		t.Fatal("Acquire did not return")
		return nil
	}
}

// waitErr blocks until the async acquire finishes and returns its error.
func waitErr(t *testing.T, ch chan result) error {
	t.Helper()
	select {
	case r := <-ch:
		return r.err
	case <-time.After(2 * time.Second):
		t.Fatal("Acquire did not return")
		return nil
	}
}

// peek waits up to 20 ms for a result on ch. It returns the release if one
// arrived; the caller must then release it.
func peek(t *testing.T, ch chan result) (func(), bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Millisecond)
	for {
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("Acquire: %v", r.err)
			}
			return r.release, true
		default:
		}
		if time.Now().After(deadline) {
			return nil, false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestSameModelSharesVRAMAndParallelSlots(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 2)

	r1 := mustHold(t, s, bg, a)
	r2 := waitFor(t, acquireAsync(s, bg, a)) // same model shares up to MaxParallel

	ch3 := acquireAsync(s, bg, a)
	if rel, ok := peek(t, ch3); ok {
		rel()
		t.Fatal("third request ran while both parallel slots were taken")
	}

	// b fits by memory (the loaded model's VRAM counts once) but must wait
	// behind the earlier request for a different model.
	b := target("0", "http://b", "n", 4, 1)
	chB := acquireAsync(s, bg, b)
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("later model overtook an earlier waiting request")
	}

	r1()
	r3 := waitFor(t, ch3) // the freed slot goes to the earliest waiter
	r2()
	rb := waitFor(t, chB)
	r3()
	rb()
}

func TestMaxParallelMinimumOne(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 0)

	r1 := mustHold(t, s, bg, a)
	ch2 := acquireAsync(s, bg, a)
	if rel, ok := peek(t, ch2); ok {
		rel()
		t.Fatal("second request ran although MaxParallel is below 1")
	}
	r1()
	waitFor(t, ch2)
}

func TestDistinctModelsShareCapacity(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b := target("0", "http://b", "n", 4, 1)
	c := target("0", "http://c", "o", 4, 1)

	ra := mustHold(t, s, bg, a)
	rb := mustHold(t, s, bg, b)

	chC := acquireAsync(s, bg, c)
	if rel, ok := peek(t, chC); ok {
		rel()
		t.Fatal("third model ran although the card is full")
	}

	ra()
	rc := waitFor(t, chC)
	rb()
	rc()
}

func TestBaseURLSeparatesModels(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b := target("0", "http://b", "m", 4, 1) // same model ID, other server
	c := target("0", "http://a", "m", 4, 1) // same loaded model as a

	ra := mustHold(t, s, bg, a)
	rb := mustHold(t, s, bg, b)

	chC := acquireAsync(s, bg, c)
	if rel, ok := peek(t, chC); ok {
		rel()
		t.Fatal("request for the loaded model ran although its slot is taken")
	}

	ra()
	rc := waitFor(t, chC)
	rb()
	rc()
}

func TestUnknownCapacityIsExclusive(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("1", "http://a", "m", 4, 2) // GPU 1 has unknown capacity
	b := target("1", "http://b", "n", 2, 1)

	r1 := mustHold(t, s, bg, a)
	r2 := waitFor(t, acquireAsync(s, bg, a)) // same model may share

	chB := acquireAsync(s, bg, b)
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("different model ran next to one on a card of unknown capacity")
	}
	r1()
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("different model ran next to one still loaded on an unknown card")
	}
	r2()
	waitFor(t, chB)
}

func TestZeroVRAMIsExclusive(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 0, 2)
	b := target("0", "http://b", "n", 4, 1)

	r1 := mustHold(t, s, bg, a)
	r2 := waitFor(t, acquireAsync(s, bg, a))

	chB := acquireAsync(s, bg, b)
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("different model ran next to one with unknown size")
	}
	r1()
	r2()
	waitFor(t, chB)
}

func TestTooBig(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()

	_, err := s.Acquire(bg, target("0", "http://a", "big", 10, 1))
	if !errors.Is(err, ErrTooBig) {
		t.Fatalf("error %v does not wrap ErrTooBig", err)
	}
	for _, part := range []string{"big", "10", "8", "GPU 0"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not name %q", err, part)
		}
	}

	// Exactly the capacity still fits, and an unknown card never reports
	// ErrTooBig.
	exact := mustHold(t, s, bg, target("0", "http://a", "ok", 8, 1))
	unknown := mustHold(t, s, bg, target("1", "http://a", "big", 10, 1))
	exact()
	unknown()
}

func TestArrivalOrder(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b := target("0", "http://b", "n", 5, 1)
	c := target("0", "http://c", "o", 5, 1)

	ra := mustHold(t, s, bg, a)
	chA := acquireAsync(s, bg, a) // cannot fit: no parallel slot
	if rel, ok := peek(t, chA); ok {
		rel()
		t.Fatal("request ran although its model has no free parallel slot")
	}
	chB := acquireAsync(s, bg, b) // cannot fit: 4+5 > 8
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("request ran although the card cannot host both models")
	}
	chC := acquireAsync(s, bg, c)
	if rel, ok := peek(t, chC); ok {
		rel()
		t.Fatal("request ran although the card cannot host both models")
	}

	ra()
	ra2 := waitFor(t, chA) // first in line, even though b and c fit alone
	ra2()
	rb := waitFor(t, chB)
	rb()
	rc := waitFor(t, chC)
	rc()
}

func TestNoOvertakeBehindDifferentModel(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 2)
	b := target("0", "http://b", "n", 5, 1)

	ra := mustHold(t, s, bg, a)
	chB := acquireAsync(s, bg, b) // cannot fit: 4+5 > 8
	if rel, ok := peek(t, chB); ok {
		rel()
		t.Fatal("request ran although the card cannot host both models")
	}

	// a has a free parallel slot, but b is waiting ahead for a different
	// model, so a2 must queue instead of overtaking.
	chA2 := acquireAsync(s, bg, a)
	if rel, ok := peek(t, chA2); ok {
		rel()
		t.Fatal("request overtook an earlier request for a different model")
	}

	ra()
	rb := waitFor(t, chB)
	if rel, ok := peek(t, chA2); ok {
		rel()
		t.Fatal("request ran although the card cannot host both models")
	}
	rb()
	waitFor(t, chA2)
}

func TestSameModelBatching(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 8}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 2)
	b := target("0", "http://b", "n", 4, 1)

	ra := mustHold(t, s, bg, a)
	rb := mustHold(t, s, bg, b) // the card is now full

	// A second request for the already loaded model needs no extra VRAM and
	// a free parallel slot, so it runs although the card is full.
	ra2 := waitFor(t, acquireAsync(s, bg, a))

	ra()
	rb()
	ra2()
}

func TestGPUsIndependent(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 4, "1": 4}, "")
	bg := context.Background()

	ra := mustHold(t, s, bg, target("0", "http://a", "m", 4, 1))
	rb := mustHold(t, s, bg, target("1", "http://b", "n", 4, 1))
	ra()
	rb()

	// The same loaded model on two cards is two independent loads.
	ca := mustHold(t, s, bg, target("0", "http://a", "m", 4, 1))
	cb := mustHold(t, s, bg, target("1", "http://a", "m", 4, 1))
	ca()
	cb()
}

func TestFirstGPU(t *testing.T) {
	s := NewScheduler(map[string]float64{"main": 4}, "main")
	bg := context.Background()

	r := mustHold(t, s, bg, target("", "http://a", "m", 4, 1))
	r()

	_, err := s.Acquire(bg, target("", "http://a", "m", 5, 1))
	if !errors.Is(err, ErrTooBig) {
		t.Fatalf("error %v does not wrap ErrTooBig", err)
	}
	if !strings.Contains(err.Error(), "GPU main") {
		t.Errorf("error %q does not name the first GPU", err)
	}

	r2 := mustHold(t, s, bg, target("side", "http://a", "m", 4, 1)) // unknown card
	r2()

	// first may itself be "".
	s2 := NewScheduler(map[string]float64{"": 4}, "")
	r3 := mustHold(t, s2, bg, target("", "http://a", "m", 4, 1))
	r3()
	if _, err := s2.Acquire(bg, target("", "http://a", "m", 5, 1)); !errors.Is(err, ErrTooBig) {
		t.Fatalf("error %v does not wrap ErrTooBig", err)
	}
}

func TestCancelLetsNextRun(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 4}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b1 := target("0", "http://b", "n", 4, 1)
	b2 := target("0", "http://c", "o", 4, 1)

	ra := mustHold(t, s, bg, a)

	ctx1, cancel1 := context.WithCancel(bg)
	ctx2, cancel2 := context.WithCancel(bg)
	defer cancel2()
	ch1 := acquireAsync(s, ctx1, b1)
	if rel, ok := peek(t, ch1); ok {
		rel()
		t.Fatal("request ran although the card is full")
	}
	ch2 := acquireAsync(s, ctx2, b2)

	cancel1()
	if err := waitErr(t, ch1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled acquire returned %v, want context.Canceled", err)
	}

	if rel, ok := peek(t, ch2); ok {
		rel()
		t.Fatal("next waiter ran although the card is still full")
	}

	ra() // the cancelled waiter left no trace; b2 is now first in line
	rb2 := waitFor(t, ch2)
	rb2()
}

func TestCancelledCtxNeverAcquires(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 4}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b := target("0", "http://b", "n", 4, 1)

	ra := mustHold(t, s, bg, a)

	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := s.Acquire(ctx, b); !errors.Is(err, context.Canceled) {
		t.Fatalf("already-cancelled ctx acquired or returned %v", err)
	}

	ra()
	rb := waitFor(t, acquireAsync(s, bg, b)) // the failed attempt took no place
	rb()
}

func TestDoubleRelease(t *testing.T) {
	s := NewScheduler(map[string]float64{"0": 4}, "")
	bg := context.Background()
	a := target("0", "http://a", "m", 4, 1)
	b := target("0", "http://b", "n", 4, 1)

	ra := mustHold(t, s, bg, a)
	ra()
	ra()

	rb := mustHold(t, s, bg, b) // a was unloaded exactly once, so the card is free
	rb()

	ra2 := mustHold(t, s, bg, a) // the model can be loaded again
	ra2()
}

func TestStress(t *testing.T) {
	const (
		workers    = 50
		iterations = 20
	)
	vram := []float64{4, 3, 2, 5}
	maxPar := []int{2, 1, 3, 1}
	capacity := map[string]float64{"a": 10, "b": 10}

	s := NewScheduler(capacity, "")
	bg := context.Background()

	var mu sync.Mutex
	active := map[[2]string]int{}
	used := map[string]float64{}
	counts := map[[2]string]int{}
	violations := []string{}

	check := func(gpu, model string, entering bool) {
		key := [2]string{gpu, model}
		if entering {
			if active[key] == 0 {
				used[gpu] += vram[modelIndex(model)]
			}
			active[key]++
		} else {
			active[key]--
			if active[key] == 0 {
				used[gpu] -= vram[modelIndex(model)]
				delete(active, key)
			}
		}
		if used[gpu] > capacity[gpu]+eps {
			violations = append(violations, fmt.Sprintf("GPU %s over capacity: %g > %g", gpu, used[gpu], capacity[gpu]))
		}
		if active[key] > maxPar[modelIndex(model)] {
			violations = append(violations, fmt.Sprintf("model %s on GPU %s above MaxParallel: %d", model, gpu, active[key]))
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for k := 0; k < iterations; k++ {
				n := (i + k) % len(vram)
				gpu := "a"
				if n%2 == 1 {
					gpu = "b"
				}
				model := fmt.Sprintf("m%d", n)
				tgt := target(gpu, "http://srv", model, vram[n], maxPar[n])
				release, err := s.Acquire(bg, tgt)
				if err != nil {
					mu.Lock()
					violations = append(violations, fmt.Sprintf("worker %d: %v", i, err))
					mu.Unlock()
					return
				}
				mu.Lock()
				check(gpu, model, true)
				mu.Unlock()
				for j := 0; j < 2000; j++ {
					runtime.Gosched()
				}
				mu.Lock()
				check(gpu, model, false)
				mu.Unlock()
				release()
				mu.Lock()
				counts[[2]string{gpu, model}]++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if len(violations) > 0 {
		t.Fatalf("limits violated: %v", violations)
	}
	for _, gpu := range []string{"a", "b"} {
		for n := 0; n < len(vram); n++ {
			if n%2 != 0 && gpu == "a" || n%2 == 0 && gpu == "b" {
				continue
			}
			want := workers * iterations / len(vram)
			if got := counts[[2]string{gpu, fmt.Sprintf("m%d", n)}]; got != want {
				t.Errorf("model m%d on GPU %s ran %d times, want %d", n, gpu, got, want)
			}
		}
	}
}

func modelIndex(model string) int {
	switch model {
	case "m0":
		return 0
	case "m1":
		return 1
	case "m2":
		return 2
	default:
		return 3
	}
}
