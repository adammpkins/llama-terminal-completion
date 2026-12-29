package hardware

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"testing"
)

// fakeRun answers runFunc calls per command name and records the calls.
type fakeRun struct {
	outputs map[string]string
	errs    map[string]error
	calls   []string
}

func (f *fakeRun) run(_ context.Context, name string, _ ...string) (string, error) {
	f.calls = append(f.calls, name)
	if err, ok := f.errs[name]; ok {
		return "", err
	}
	return f.outputs[name], nil
}

func withFakeRun(t *testing.T, f *fakeRun) {
	t.Helper()
	old := runFunc
	runFunc = f.run
	t.Cleanup(func() { runFunc = old })
}

func withFakeRAM(t *testing.T, ramGB float64, err error) {
	t.Helper()
	old := detectRAMFunc
	detectRAMFunc = func(context.Context) (float64, error) { return ramGB, err }
	t.Cleanup(func() { detectRAMFunc = old })
}

func assertGPUs(t *testing.T, got, want []GPU) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d gpus %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("gpu[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func hasNote(notes []string, want string) bool {
	for _, n := range notes {
		if n == want {
			return true
		}
	}
	return false
}

func TestParseNvidiaSMI(t *testing.T) {
	out := "NVIDIA GeForce RTX 5070 Ti, 16315\r\nNVIDIA RTX A6000, 49140\n"
	gpus, err := parseNvidiaSMI(out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertGPUs(t, gpus, []GPU{
		{Name: "NVIDIA GeForce RTX 5070 Ti", VRAMGB: 16315.0 / 1024},
		{Name: "NVIDIA RTX A6000", VRAMGB: 49140.0 / 1024},
	})
}

func TestParseNvidiaSMICommaName(t *testing.T) {
	gpus, err := parseNvidiaSMI("Quadro, FX 4000, 8192\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertGPUs(t, gpus, []GPU{{Name: "Quadro, FX 4000", VRAMGB: 8}})
}

func TestParseNvidiaSMIBroken(t *testing.T) {
	for _, in := range []string{"", "   \n", "garbage without comma", "NVIDIA X, abc"} {
		if _, err := parseNvidiaSMI(in); err == nil {
			t.Errorf("input %q: expected an error", in)
		}
	}
}

func TestParseROCMSMI(t *testing.T) {
	out := "card, vram_total, vram_used, vram_free\n0, 17179869184, 48234496, 17131634688\n"
	gpus, err := parseROCMSMI(out)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertGPUs(t, gpus, []GPU{{Name: "AMD GPU 0", VRAMGB: 16}})
}

func TestParseROCSMIBroken(t *testing.T) {
	for _, in := range []string{
		"",
		"card, vram_used, vram_free\n0, 1, 1\n",
		"card, vram_total\n",
		"card, vram_total\n0, oops\n",
		"card, vram_total, vram_used\n0\n",
	} {
		if _, err := parseROCMSMI(in); err == nil {
			t.Errorf("input %q: expected an error", in)
		}
	}
}

func TestParseMemInfo(t *testing.T) {
	content := "MemTotal:       32768000 kB\nMemFree:         1234567 kB\nMemAvailable:    20000000 kB\n"
	gb, err := parseMemInfo(content)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gb != 31.25 {
		t.Errorf("got %v GB, want 31.25", gb)
	}
}

func TestParseMemInfoBroken(t *testing.T) {
	for _, in := range []string{"", "MemFree: 1 kB\n", "MemTotal: notanumber kB\n", "MemTotal:\n"} {
		if _, err := parseMemInfo(in); err == nil {
			t.Errorf("input %q: expected an error", in)
		}
	}
}

func TestParseMemSize(t *testing.T) {
	gb, err := parseMemSize("17179869184\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gb != 16 {
		t.Errorf("got %v GB, want 16", gb)
	}
	if _, err := parseMemSize("garbage"); err == nil {
		t.Error("expected an error for non-numeric output")
	}
}

func TestUnifiedByName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"NVIDIA GB10", true},
		{"Grace Hopper Superchip", true},
		{"nvidia grace blackwell", true},
		{"NVIDIA GeForce RTX 4090", false},
		{"AMD Radeon RX 7900 XTX", false},
	}
	for _, tc := range cases {
		if got := unifiedByName(tc.name); got != tc.want {
			t.Errorf("unifiedByName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestIsUnified(t *testing.T) {
	if !isUnified([]string{"NVIDIA GB10"}) {
		t.Error("GB10 GPU not reported unified")
	}
	if isUnified([]string{"NVIDIA GeForce RTX 4090"}) && !(runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") {
		t.Error("discrete GPU reported unified on a non-Apple host")
	}
}

func TestRamLinux(t *testing.T) {
	old := readMemInfoFunc
	readMemInfoFunc = func(path string) ([]byte, error) {
		if path != "/proc/meminfo" {
			t.Errorf("read %q, want /proc/meminfo", path)
		}
		return []byte("MemTotal:       16384000 kB\n"), nil
	}
	t.Cleanup(func() { readMemInfoFunc = old })

	gb, err := ramLinux()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gb != 15.625 {
		t.Errorf("got %v GB, want 15.625", gb)
	}
}

func TestRamLinuxError(t *testing.T) {
	old := readMemInfoFunc
	readMemInfoFunc = func(string) ([]byte, error) { return nil, errors.New("no such file") }
	t.Cleanup(func() { readMemInfoFunc = old })

	if _, err := ramLinux(); err == nil {
		t.Error("expected an error when /proc/meminfo cannot be read")
	}
}

func TestRamDarwin(t *testing.T) {
	withFakeRun(t, &fakeRun{outputs: map[string]string{"sysctl": "34359738368\n"}})
	gb, err := ramDarwin(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gb != 32 {
		t.Errorf("got %v GB, want 32", gb)
	}
}

func TestRamWindows(t *testing.T) {
	withFakeRun(t, &fakeRun{outputs: map[string]string{"powershell": "34359738368\r\n"}})
	gb, err := ramWindows(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gb != 32 {
		t.Errorf("got %v GB, want 32", gb)
	}
}

func TestRamWindowsError(t *testing.T) {
	withFakeRun(t, &fakeRun{errs: map[string]error{"powershell": errors.New("powershell failed")}})
	if _, err := ramWindows(context.Background()); err == nil {
		t.Error("expected an error when powershell fails")
	}
}

func TestDetectGPUsNvidia(t *testing.T) {
	f := &fakeRun{outputs: map[string]string{"nvidia-smi": "NVIDIA GeForce RTX 4090, 24564\n"}}
	withFakeRun(t, f)
	gpus, notes := detectGPUs(context.Background())
	assertGPUs(t, gpus, []GPU{{Name: "NVIDIA GeForce RTX 4090", VRAMGB: 24564.0 / 1024}})
	if len(notes) != 0 {
		t.Errorf("unexpected notes %v", notes)
	}
	if len(f.calls) != 1 || f.calls[0] != "nvidia-smi" {
		t.Errorf("calls %v, want [nvidia-smi]", f.calls)
	}
}

func TestDetectGPUsMissing(t *testing.T) {
	nvidiaErr := &exec.Error{Name: "nvidia-smi", Err: exec.ErrNotFound}
	rocmErr := &exec.Error{Name: "rocm-smi", Err: exec.ErrNotFound}
	f := &fakeRun{errs: map[string]error{
		"nvidia-smi": nvidiaErr,
		"rocm-smi":   rocmErr,
	}}
	withFakeRun(t, f)
	gpus, notes := detectGPUs(context.Background())
	if len(gpus) != 0 {
		t.Errorf("unexpected gpus %v", gpus)
	}
	if len(notes) == 0 || notes[0] != "nvidia-smi not found" {
		t.Fatalf("notes %v, want first note %q", notes, "nvidia-smi not found")
	}
	if runtime.GOOS == "linux" {
		if len(notes) != 2 || notes[1] != "rocm-smi not found" {
			t.Errorf("notes %v, want [nvidia-smi not found rocm-smi not found]", notes)
		}
	} else if len(notes) != 1 {
		t.Errorf("notes %v, want only the nvidia-smi note", notes)
	}
}

func TestDetectGPUsROCmFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the rocm-smi fallback is linux-only")
	}
	f := &fakeRun{
		errs:    map[string]error{"nvidia-smi": exec.ErrNotFound},
		outputs: map[string]string{"rocm-smi": "card, vram_total, vram_used, vram_free\n0, 17179869184, 0, 17179869184\n"},
	}
	withFakeRun(t, f)
	gpus, notes := detectGPUs(context.Background())
	assertGPUs(t, gpus, []GPU{{Name: "AMD GPU 0", VRAMGB: 16}})
	if len(notes) != 0 {
		t.Errorf("unexpected notes %v", notes)
	}
	if len(f.calls) != 2 || f.calls[0] != "nvidia-smi" || f.calls[1] != "rocm-smi" {
		t.Errorf("calls %v, want [nvidia-smi rocm-smi]", f.calls)
	}
}

func TestDetectGPUsBrokenNvidiaOutput(t *testing.T) {
	f := &fakeRun{
		outputs: map[string]string{"nvidia-smi": "total garbage"},
		errs:    map[string]error{"rocm-smi": exec.ErrNotFound},
	}
	withFakeRun(t, f)
	gpus, notes := detectGPUs(context.Background())
	if len(gpus) != 0 {
		t.Errorf("unexpected gpus %v", gpus)
	}
	if len(notes) == 0 || notes[0] != "nvidia-smi output could not be parsed: line \"total garbage\" has no memory field" {
		t.Errorf("notes %v, want a parse-failure note first", notes)
	}
}

func TestDetectNvidiaAndRAM(t *testing.T) {
	withFakeRun(t, &fakeRun{outputs: map[string]string{"nvidia-smi": "NVIDIA GeForce RTX 4090, 24564\n"}})
	withFakeRAM(t, 32, nil)
	info := Detect(context.Background())
	wantVRAM := 24564 / 1024.0
	unified := false
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		wantVRAM = 32
		unified = true
	}
	assertGPUs(t, info.GPUs, []GPU{{Name: "NVIDIA GeForce RTX 4090", VRAMGB: wantVRAM}})
	if info.RAMGB != 32 {
		t.Errorf("RAMGB = %v, want 32", info.RAMGB)
	}
	if info.Unified != unified {
		t.Errorf("Unified = %v, want %v", info.Unified, unified)
	}
	if len(info.Notes) != 0 {
		t.Errorf("unexpected notes %v", info.Notes)
	}
}

func TestDetectUnifiedGrace(t *testing.T) {
	withFakeRun(t, &fakeRun{outputs: map[string]string{"nvidia-smi": "NVIDIA GB10, 128000\n"}})
	withFakeRAM(t, 128, nil)
	info := Detect(context.Background())
	if !info.Unified {
		t.Fatal("Unified = false, want true for a GB10 GPU")
	}
	if info.RAMGB != 128 {
		t.Errorf("RAMGB = %v, want 128", info.RAMGB)
	}
	assertGPUs(t, info.GPUs, []GPU{{Name: "NVIDIA GB10", VRAMGB: 128}})
}

func TestDetectNoGPU(t *testing.T) {
	withFakeRun(t, &fakeRun{errs: map[string]error{
		"nvidia-smi": &exec.Error{Name: "nvidia-smi", Err: exec.ErrNotFound},
		"rocm-smi":   &exec.Error{Name: "rocm-smi", Err: exec.ErrNotFound},
	}})
	withFakeRAM(t, 16, nil)
	info := Detect(context.Background())
	if len(info.GPUs) != 0 {
		t.Errorf("unexpected gpus %v", info.GPUs)
	}
	if info.RAMGB != 16 {
		t.Errorf("RAMGB = %v, want 16", info.RAMGB)
	}
	if !hasNote(info.Notes, "nvidia-smi not found") {
		t.Errorf("notes %v missing the nvidia-smi note", info.Notes)
	}
}

func TestDetectRAMFailure(t *testing.T) {
	withFakeRun(t, &fakeRun{outputs: map[string]string{"nvidia-smi": "NVIDIA GeForce RTX 4090, 24564\n"}})
	withFakeRAM(t, 0, errors.New("boom"))
	info := Detect(context.Background())
	if info.RAMGB != 0 {
		t.Errorf("RAMGB = %v, want 0", info.RAMGB)
	}
	if !hasNote(info.Notes, "could not read system memory: boom") {
		t.Errorf("notes %v missing the memory note", info.Notes)
	}
}
