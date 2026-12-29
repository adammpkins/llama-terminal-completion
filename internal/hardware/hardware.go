// Package hardware detects the graphics cards and memory of the machine
// Llama Terminal runs on, and picks starter models that fit them.
package hardware

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// commandTimeout bounds every external command Detect runs.
const commandTimeout = 5 * time.Second

// gb is one gibibyte; every size in this package is in these GB.
const gb = 1024.0 * 1024 * 1024

// GPU is one graphics adapter.
type GPU struct {
	Name   string
	VRAMGB float64
}

// Info is what Detect could read about the machine. A field it could not
// read stays zero, and Notes says why.
type Info struct {
	GPUs    []GPU
	RAMGB   float64
	Unified bool
	Notes   []string
}

// runFunc runs a command and returns its stdout. Tests replace it.
var runFunc = runCommand

// readMemInfoFunc reads /proc/meminfo. Tests replace it.
var readMemInfoFunc = os.ReadFile

// detectRAMFunc reads the total system memory in GB. Tests replace it.
var detectRAMFunc = detectRAM

// Detect reports the GPUs and memory of this machine. It never fails:
// anything it cannot read becomes a note in Info.Notes. When Unified is
// true the GPUs share the system memory, so their VRAMGB is set to RAMGB.
func Detect(ctx context.Context) Info {
	var info Info
	info.GPUs, info.Notes = detectGPUs(ctx)
	if ram, err := detectRAMFunc(ctx); err != nil {
		info.Notes = append(info.Notes, "could not read system memory: "+err.Error())
	} else {
		info.RAMGB = ram
	}
	names := make([]string, len(info.GPUs))
	for i, g := range info.GPUs {
		names[i] = g.Name
	}
	if info.Unified = isUnified(names); info.Unified && info.RAMGB > 0 {
		for i := range info.GPUs {
			info.GPUs[i].VRAMGB = info.RAMGB
		}
	}
	return info
}

// runCommand runs name with args under a 5 second deadline and returns its
// stdout.
func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// detectGPUs lists the GPUs, trying nvidia-smi first and rocm-smi on linux
// when nvidia-smi is unavailable. Notes explain what could not be read.
func detectGPUs(ctx context.Context) ([]GPU, []string) {
	var notes []string
	out, err := runFunc(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")
	if err == nil {
		gpus, perr := parseNvidiaSMI(out)
		if perr != nil {
			return nil, append(notes, "nvidia-smi output could not be parsed: "+perr.Error())
		}
		return gpus, notes
	}
	notes = append(notes, commandNote("nvidia-smi", err))
	nvidiaMissing := errors.Is(err, exec.ErrNotFound)
	if runtime.GOOS != "linux" {
		return nil, notes
	}
	out, err = runFunc(ctx, "rocm-smi", "--showmeminfo", "vram", "--csv")
	if err != nil {
		return nil, append(notes, commandNote("rocm-smi", err))
	}
	gpus, perr := parseROCMSMI(out)
	if perr != nil {
		return nil, append(notes, "rocm-smi output could not be parsed: "+perr.Error())
	}
	if nvidiaMissing {
		notes = nil // a computer with an AMD card needs no nvidia-smi
	}
	return gpus, notes
}

// commandNote turns a failed command into a short note.
func commandNote(name string, err error) string {
	if errors.Is(err, exec.ErrNotFound) {
		return name + " not found"
	}
	return name + " failed: " + err.Error()
}

// parseNvidiaSMI parses rows of "nvidia-smi --query-gpu=name,memory.total
// --format=csv,noheader,nounits": "<name>,<MiB>". A name may contain commas,
// so the last field is the memory.
func parseNvidiaSMI(out string) ([]GPU, error) {
	var gpus []GPU
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.LastIndex(line, ",")
		if i < 0 {
			return nil, fmt.Errorf("line %q has no memory field", line)
		}
		mem := strings.TrimSpace(line[i+1:])
		mib, err := strconv.ParseFloat(mem, 64)
		if err != nil {
			return nil, fmt.Errorf("memory %q is not a number", mem)
		}
		gpus = append(gpus, GPU{Name: strings.TrimSpace(line[:i]), VRAMGB: mib / 1024})
	}
	if len(gpus) == 0 {
		return nil, errors.New("no gpu rows")
	}
	return gpus, nil
}

// parseROCMSMI parses "rocm-smi --showmeminfo vram --csv". The header names
// the columns; vram_total is in bytes. Rows carry no card name, so GPUs are
// named after their card number.
func parseROCMSMI(out string) ([]GPU, error) {
	lines := strings.Split(out, "\n")
	header, col := -1, -1
	for i, line := range lines {
		for j, f := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(f), "vram_total") {
				header, col = i, j
			}
		}
		if header >= 0 {
			break
		}
	}
	if header < 0 {
		return nil, errors.New("no vram_total column")
	}
	var gpus []GPU
	for _, line := range lines[header+1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if col >= len(fields) {
			return nil, fmt.Errorf("row %q has no vram_total value", line)
		}
		vram := strings.TrimSpace(fields[col])
		b, err := strconv.ParseFloat(vram, 64)
		if err != nil {
			return nil, fmt.Errorf("vram_total %q is not a number", vram)
		}
		gpus = append(gpus, GPU{Name: "AMD GPU " + strings.TrimSpace(fields[0]), VRAMGB: b / gb})
	}
	if len(gpus) == 0 {
		return nil, errors.New("no gpu rows")
	}
	return gpus, nil
}

// detectRAM reads the total system memory in GB for the current operating
// system.
func detectRAM(ctx context.Context) (float64, error) {
	switch runtime.GOOS {
	case "linux":
		return ramLinux()
	case "darwin":
		return ramDarwin(ctx)
	case "windows":
		return ramWindows(ctx)
	default:
		return 0, fmt.Errorf("unsupported operating system %q", runtime.GOOS)
	}
}

// ramLinux reads MemTotal from /proc/meminfo.
func ramLinux() (float64, error) {
	b, err := readMemInfoFunc("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	return parseMemInfo(string(b))
}

// ramDarwin asks sysctl for hw.memsize in bytes.
func ramDarwin(ctx context.Context) (float64, error) {
	out, err := runFunc(ctx, "sysctl", "-n", "hw.memsize")
	if err != nil {
		return 0, err
	}
	return parseMemSize(out)
}

// ramWindows asks PowerShell for the total physical memory in bytes. The
// kernel32 route cannot be shared across platforms because the syscall
// package exposes different LazyDLL methods on Windows and on Unix.
func ramWindows(ctx context.Context) (float64, error) {
	out, err := runFunc(ctx, "powershell", "-NoProfile", "-Command", "(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory")
	if err != nil {
		return 0, err
	}
	return parseMemSize(out)
}

// parseMemInfo returns MemTotal from /proc/meminfo content, in GB.
func parseMemInfo(content string) (float64, error) {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		// The value may carry a "kB" unit suffix, as /proc/meminfo does.
		if len(fields) != 2 && len(fields) != 3 {
			return 0, fmt.Errorf("malformed memtotal line %q", line)
		}
		kb, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			return 0, fmt.Errorf("memtotal %q is not a number", fields[1])
		}
		return kb / 1024 / 1024, nil
	}
	return 0, errors.New("memtotal not found")
}

// parseMemSize parses the byte count printed by "sysctl -n hw.memsize" and
// returns it in GB.
func parseMemSize(out string) (float64, error) {
	s := strings.TrimSpace(out)
	b, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a byte count", s)
	}
	return b / gb, nil
}

// isUnified reports whether CPU and GPU share one memory pool: Apple
// silicon, or any GPU whose name contains GB10 or Grace.
func isUnified(names []string) bool {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return true
	}
	for _, n := range names {
		if unifiedByName(n) {
			return true
		}
	}
	return false
}

// unifiedByName reports whether a GPU name marks a unified-memory chip.
func unifiedByName(name string) bool {
	u := strings.ToUpper(name)
	return strings.Contains(u, "GB10") || strings.Contains(u, "GRACE")
}
