// Package swarm runs one task on several models, one GPU budget at a time, and
// picks among the results.
//
// A Scheduler admits requests so that, on each GPU, the VRAM of the distinct
// loaded models never exceeds the card's capacity and no model serves more
// than its MaxParallel requests at once. Requests wait fairly, in arrival
// order, until a card can host them.
package swarm

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/adammpkins/llama-terminal-completion/internal/models"
)

// ErrTooBig is returned by Acquire when a model's VRAMGB is greater than the
// known capacity of its GPU.
var ErrTooBig = errors.New("model does not fit the graphics card")

// eps tolerates float rounding when comparing against a card's capacity.
const eps = 1e-9

// Scheduler admits model requests onto GPUs under per-card memory limits.
// It is safe for concurrent use.
type Scheduler struct {
	mu       sync.Mutex
	capacity map[string]float64
	first    string
	gpus     map[string]*gpuState
}

// NewScheduler builds a Scheduler. capacity maps a GPU ID to its memory in
// GB; a missing entry or a value of 0 means the capacity is unknown. A
// target whose GPU field is empty runs on first, which may itself be "".
func NewScheduler(capacity map[string]float64, first string) *Scheduler {
	c := make(map[string]float64, len(capacity))
	for id, gb := range capacity {
		c[id] = gb
	}
	return &Scheduler{capacity: c, first: first, gpus: make(map[string]*gpuState)}
}

// Acquire waits until the target may run one request on its GPU and returns
// the function that ends it; calling the function twice has no effect. It
// returns ctx.Err() if ctx is cancelled first, and an error wrapping
// ErrTooBig if the model's VRAMGB exceeds the GPU's known capacity.
func (s *Scheduler) Acquire(ctx context.Context, t models.Target) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	maxPar := t.MaxParallel
	if maxPar < 1 {
		maxPar = 1
	}
	s.mu.Lock()
	g := s.gpu(t.GPU)
	key := modelKey{baseURL: t.BaseURL, model: t.Model}
	if g.known && t.VRAMGB > g.capacity {
		s.mu.Unlock()
		return nil, fmt.Errorf("%s on %s needs %g GB but GPU %s has %g GB: %w",
			t.Model, t.BaseURL, t.VRAMGB, g.id, g.capacity, ErrTooBig)
	}
	// A request may skip the queue only if nothing is waiting for a
	// different model; otherwise it joins the queue and waits its turn.
	if canGrant(g, key, t.VRAMGB, maxPar) && !otherModelWaiting(g, key) {
		grant(g, key, t.VRAMGB, maxPar)
		s.mu.Unlock()
		return s.releaser(g, key), nil
	}
	w := &waiter{key: key, vram: t.VRAMGB, maxPar: maxPar, ch: make(chan struct{})}
	g.waiters = append(g.waiters, w)
	s.mu.Unlock()

	select {
	case <-w.ch:
		return s.releaser(g, key), nil
	case <-ctx.Done():
		s.mu.Lock()
		granted := w.granted
		if !granted {
			removeWaiter(g, w)
			s.pump(g)
		}
		s.mu.Unlock()
		if granted {
			return s.releaser(g, key), nil
		}
		return nil, ctx.Err()
	}
}

// gpu returns the state of the GPU a target runs on, creating it on first
// use. Call with s.mu held.
func (s *Scheduler) gpu(id string) *gpuState {
	if id == "" {
		id = s.first
	}
	g, ok := s.gpus[id]
	if !ok {
		g = &gpuState{id: id, models: make(map[modelKey]*modelState)}
		if gb, known := s.capacity[id]; known && gb > 0 {
			g.capacity = gb
			g.known = true
		}
		s.gpus[id] = g
	}
	return g
}

// releaser returns the function that ends one granted request. Call with
// s.mu held, after the request was granted.
func (s *Scheduler) releaser(g *gpuState, key modelKey) func() {
	released := false
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if released {
			return
		}
		released = true
		m := g.models[key]
		if m == nil || m.active == 0 {
			return
		}
		m.active--
		if m.active == 0 {
			delete(g.models, key)
		}
		s.pump(g)
	}
}

// pump grants waiting requests at the head of g's queue as long as they fit.
// The head is always the next waiter in arrival order, so a later waiter is
// only reached once every earlier one has been served or cancelled. Call
// with s.mu held.
func (s *Scheduler) pump(g *gpuState) {
	for len(g.waiters) > 0 {
		w := g.waiters[0]
		if !canGrant(g, w.key, w.vram, w.maxPar) {
			return
		}
		grant(g, w.key, w.vram, w.maxPar)
		w.granted = true
		close(w.ch)
		g.waiters = g.waiters[1:]
	}
}

// removeWaiter drops w from g's queue, keeping arrival order. Call with
// s.mu held.
func removeWaiter(g *gpuState, w *waiter) {
	for i, x := range g.waiters {
		if x == w {
			g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
			return
		}
	}
}

// canGrant reports whether g can start one more request for key with the
// given size and parallel limit.
func canGrant(g *gpuState, key modelKey, vram float64, maxPar int) bool {
	if m := g.models[key]; m != nil {
		return m.active < m.maxPar
	}
	// Not loaded yet: an unknown capacity, or an unknown size (this model's
	// or a neighbour's), means the model may not run next to a different
	// model on this GPU.
	if !g.known || vram == 0 || zeroLoaded(g) {
		return len(g.models) == 0
	}
	return g.used()+vram <= g.capacity+eps
}

// zeroLoaded reports whether a loaded model on g has an unknown size.
func zeroLoaded(g *gpuState) bool {
	for _, m := range g.models {
		if m.vram == 0 {
			return true
		}
	}
	return false
}

// otherModelWaiting reports whether a request for a different model than
// key is waiting on g.
func otherModelWaiting(g *gpuState, key modelKey) bool {
	for _, w := range g.waiters {
		if w.key != key {
			return true
		}
	}
	return false
}

// grant starts one request for key on g, loading the model if needed. Call
// with s.mu held, after canGrant returned true.
func grant(g *gpuState, key modelKey, vram float64, maxPar int) {
	m := g.models[key]
	if m == nil {
		m = &modelState{vram: vram, maxPar: maxPar}
		g.models[key] = m
	}
	m.active++
}

// used is the VRAM of the distinct models loaded on g.
func (g *gpuState) used() float64 {
	var sum float64
	for _, m := range g.models {
		sum += m.vram
	}
	return sum
}

type gpuState struct {
	id       string
	capacity float64
	known    bool
	models   map[modelKey]*modelState
	waiters  []*waiter
}

type modelKey struct {
	baseURL string
	model   string
}

type modelState struct {
	vram   float64
	maxPar int
	active int
}

type waiter struct {
	key     modelKey
	vram    float64
	maxPar  int
	granted bool
	ch      chan struct{}
}
