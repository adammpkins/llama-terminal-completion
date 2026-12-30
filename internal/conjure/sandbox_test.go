package conjure

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, code string, call Call) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return Run(ctx, code, call)
}

func TestRun(t *testing.T) {
	files := func(name string) (string, error) {
		if name == "a.csv" {
			return "x,y\n1,0.1\n2,0.2\n", nil
		}
		return "", errors.New("no file " + name)
	}
	for _, tc := range []struct {
		name, code, want, fails string
		call                    Call
	}{
		{name: "args and stdin", code: `function main(args, stdin){ return args.join("+") + stdin.length }`, want: "a+b3", call: Call{Args: []string{"a", "b"}, Stdin: "xyz"}},
		{name: "sums as arguments", code: `function main(){ return [sumExact("100", 19), sumExact("100"), sumExact([]), mulExact("100", sumExact(100, "5"), "0.01"), mulExact([2, 3])].join(" ") }`, want: "119 100 0 105 6"},
		{name: "ready functions", code: `function main(a){ return sumExact(parseCSV(read("a.csv")).slice(1).map(r=>r[1])) }`, want: "0.3", call: Call{Read: files}},
		{name: "own version of a ready function", code: `const lines = s => 7; function main(){ return lines("") }`, want: "7"},
		{name: "nothing returned", code: `function main(){}`, want: ""},
		{name: "a missing file", code: `function main(){ return read("b") }`, fails: "no file b", call: Call{Read: files}},
		{name: "a missing file can be handled", code: `function main(){ try { read("b") } catch(e) { return "none" } }`, want: "none", call: Call{Read: files}},
		{name: "no files allowed", code: `function main(){ return read("a.csv") }`, fails: "cannot read files"},
		{name: "thrown", code: `function main(){ throw new Error("bad column") }`, fails: "bad column"},
		{name: "no main", code: `const x = 1`, fails: "main"},
		{name: "syntax", code: `function main( {`, fails: "SyntaxError"},
		{name: "deep recursion", code: `function f(){ return f() } function main(){ return f() }`, fails: "stack"},
		{name: "huge text at once", code: `function main(){ return "x".repeat(1e12) }`, fails: "too long"},
		{name: "no way out", code: `function main(){ return [typeof require, typeof process, typeof fetch, typeof __max].join() }`, want: "undefined,undefined,undefined,undefined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := run(t, tc.code, tc.call)
			if tc.fails != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fails) {
					t.Errorf("error %v, want %q", err, tc.fails)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("%q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRunStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Run(ctx, `function main(){ for(;;); }`, Call{})
	if err == nil || !strings.Contains(err.Error(), "too long") || time.Since(start) > 2*time.Second {
		t.Errorf("endless loop: %v after %s", err, time.Since(start))
	}
	if _, err = run(t, `function main(){ const a=[]; for(;;) a.push("y".repeat(1<<20)+a.length) }`, Call{}); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("eating memory: %v", err)
	}
}
