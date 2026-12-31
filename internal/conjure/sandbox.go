// Package conjure builds small commands from a description. A command is a
// recipe: what it does and examples of it. The code is written by a model,
// tested on the examples, and runs in an interpreter inside this program, with
// no way to reach files, programs or the network except the ones handed to it.
// What it may look at beyond text is in access.go and live.go.
// What it writes is only collected; see write.go.
package conjure

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed prelude.js
var preludeSource string

var prelude = sync.OnceValue(func() *goja.Program { return goja.MustCompile("lt", preludeSource, false) })

// maxText caps one string that a script can make with a single call. Those
// allocations happen at once, so the memory watch would come too late.
const maxText = 64 << 20

// maxMemory is how much a script may add to the memory of this process.
const maxMemory = 512 << 20

// Call is one use of a command.
type Call struct {
	Args  []string
	Stdin string
	// Read returns the text of a file. nil allows no files.
	Read func(name string) (string, error)
	// Write takes the new text of a file. nil: the script has no write at all.
	Write func(name, text string) error
	// Live is what the user approved for the command to look at, or nil.
	Live *Live

	reach reach
}

// Run runs code and returns what its main function returns. It ends when ctx
// does, and when the script takes too much memory.
func Run(ctx context.Context, code string, call Call) (out string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the command broke: %v", p)
		}
	}()
	vm := goja.New()
	vm.SetMaxCallStackSize(2000)

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		watch(ctx, vm, stop)
	}()
	defer func() { close(stop); <-done }()

	if call.reach == nil && call.Live != nil {
		call.reach = call.Live
	}
	read := func(name string) string {
		if call.reach != nil {
			if text, listed, rerr := call.reach.read(name); listed {
				if rerr != nil {
					panic(vm.NewGoError(rerr))
				}
				return text
			}
		}
		if call.Read == nil {
			panic(vm.NewGoError(errors.New("this command cannot read files")))
		}
		text, rerr := call.Read(name)
		if rerr != nil {
			panic(vm.NewGoError(rerr))
		}
		return text
	}
	if err := vm.Set("read", read); err != nil {
		return "", err
	}
	if err := vm.Set("__max", maxText); err != nil {
		return "", err
	}
	if _, err := vm.RunProgram(prelude()); err != nil {
		return "", fmt.Errorf("prelude: %w", err)
	}
	if call.reach != nil {
		if err := offerReach(vm, call.reach); err != nil {
			return "", err
		}
	}
	if call.Write != nil {
		if err := offerWrite(vm, call.Write); err != nil {
			return "", err
		}
	}
	// Its own scope: a script may use the name of a ready function.
	v, err := vm.RunString("(function(){\n" + code + "\n;return main})()")
	if err != nil {
		return "", scriptError(err)
	}
	main, ok := goja.AssertFunction(v)
	if !ok {
		return "", errors.New("the code has no main function")
	}
	args := make([]any, len(call.Args))
	for i, a := range call.Args {
		args[i] = a
	}
	res, err := main(goja.Undefined(), vm.NewArray(args...), vm.ToValue(call.Stdin))
	if err != nil {
		return "", scriptError(err)
	}
	if goja.IsUndefined(res) || goja.IsNull(res) {
		return "", nil
	}
	if _, later := res.Export().(*goja.Promise); later && call.Write != nil {
		return "", errors.New("main must not be async")
	}
	return res.String(), nil
}

// watch interrupts vm when ctx ends or the process grows too much.
func watch(ctx context.Context, vm *goja.Runtime, stop <-chan struct{}) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	limit := m.HeapAlloc + maxMemory
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			vm.Interrupt("it took too long")
			return
		case <-tick.C:
			if runtime.ReadMemStats(&m); m.HeapAlloc > limit {
				vm.Interrupt("it used too much memory")
				return
			}
		}
	}
}

// scriptError makes the message of a failed script fit for people and models.
func scriptError(err error) error {
	var stopped *goja.InterruptedError
	if errors.As(err, &stopped) {
		return fmt.Errorf("stopped: %v", stopped.Value())
	}
	var deep *goja.StackOverflowError
	if errors.As(err, &deep) {
		return errors.New("the code calls itself too deeply: stack overflow")
	}
	var thrown *goja.Exception
	if errors.As(err, &thrown) {
		text := strings.TrimPrefix(thrown.Value().String(), "GoError: ")
		if strings.Contains(text, "before initialization") {
			// Models write "const read = read(name)" and do not see it.
			text += " (does a variable have the name of a function that it calls?)"
		}
		return errors.New(text)
	}
	return err
}
