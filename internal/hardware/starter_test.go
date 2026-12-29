package hardware

import "testing"

var wantLabels = map[string]string{
	"gpt-oss:120b": "GPT-OSS 120B",
	"qwen4:latest": "Qwen 4",
	"qwen3.8:27b":  "Qwen 3.8 27B",
	"gemma4:12b":   "Gemma 4 12B",
	"qwen3.5:9b":   "Qwen 3.5 9B",
	"qwen3.5:4b":   "Qwen 3.5 4B",
}

func oneGPU(vramGB float64) Info {
	return Info{GPUs: []GPU{{Name: "Test GPU", VRAMGB: vramGB}}}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func preselectedModel(t *testing.T, choices []Choice) string {
	t.Helper()
	var pre string
	n := 0
	for _, c := range choices {
		if c.Preselected {
			pre = c.Model
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d choices preselected in %v, want exactly 1", n, choices)
	}
	return pre
}

func modelsOf(choices []Choice) []string {
	var models []string
	for _, c := range choices {
		models = append(models, c.Model)
	}
	return models
}

func TestStarterBoundaries(t *testing.T) {
	cases := []struct {
		vram   float64
		models []string
	}{
		{60, []string{"gpt-oss:120b"}},
		{59.9, []string{"qwen4:latest"}},
		{44, []string{"qwen4:latest"}},
		{43.9, []string{"qwen3.8:27b"}},
		{22, []string{"qwen3.8:27b"}},
		{21.9, []string{"gemma4:12b", "qwen3.5:9b"}},
		{14.5, []string{"gemma4:12b", "qwen3.5:9b"}},
		{14.49, []string{"qwen3.5:9b"}},
		{7, []string{"qwen3.5:9b"}},
		{6.99, []string{"qwen3.5:4b"}},
	}
	for _, tc := range cases {
		choices, note := Starter(oneGPU(tc.vram))
		if got := preselectedModel(t, choices); got == "" {
			t.Errorf("vram %v: no preselection", tc.vram)
		}
		if got := modelsOf(choices); !equalStrings(got, tc.models) {
			t.Errorf("vram %v: models %v, want %v", tc.vram, got, tc.models)
		}
		for _, c := range choices {
			if c.Label != wantLabels[c.Model] {
				t.Errorf("vram %v: label for %s = %q, want %q", tc.vram, c.Model, c.Label, wantLabels[c.Model])
			}
		}
		if tc.vram >= 7 && note != "" {
			t.Errorf("vram %v: unexpected note %q", tc.vram, note)
		}
	}
}

func TestStarterNoGPU(t *testing.T) {
	choices, note := Starter(Info{})
	if got := modelsOf(choices); !equalStrings(got, []string{"qwen3.5:4b"}) {
		t.Errorf("models %v, want [qwen3.5:4b]", got)
	}
	preselectedModel(t, choices)
	want := "no graphics card detected; the model will be slow without a graphics card"
	if note != want {
		t.Errorf("note %q, want %q", note, want)
	}
}

func TestStarterSmallGPU(t *testing.T) {
	choices, note := Starter(oneGPU(6))
	if got := modelsOf(choices); !equalStrings(got, []string{"qwen3.5:4b"}) {
		t.Errorf("models %v, want [qwen3.5:4b]", got)
	}
	preselectedModel(t, choices)
	want := "the model will be slow without a graphics card"
	if note != want {
		t.Errorf("note %q, want %q", note, want)
	}
}

func TestStarterTwoGPUsLargestWins(t *testing.T) {
	info := Info{GPUs: []GPU{
		{Name: "big", VRAMGB: 16},
		{Name: "small", VRAMGB: 8},
	}}
	choices, _ := Starter(info)
	// 16 GB selects the gemma/qwen pair; the summed 24 GB would select
	// qwen3.8:27b.
	if got := modelsOf(choices); !equalStrings(got, []string{"gemma4:12b", "qwen3.5:9b"}) {
		t.Errorf("models %v, want [gemma4:12b qwen3.5:9b]", got)
	}
}

func TestStarterUnified(t *testing.T) {
	choices, note := Starter(Info{Unified: true, RAMGB: 80})
	if got := modelsOf(choices); !equalStrings(got, []string{"gpt-oss:120b"}) {
		t.Errorf("80 GB unified: models %v, want [gpt-oss:120b]", got)
	}
	if note != "" {
		t.Errorf("unexpected note %q", note)
	}
	choices, _ = Starter(Info{Unified: true, RAMGB: 16})
	if got := modelsOf(choices); !equalStrings(got, []string{"qwen3.5:9b"}) {
		t.Errorf("16 GB unified: models %v, want [qwen3.5:9b]", got)
	}
}

func TestStarterPreselectByRAM(t *testing.T) {
	cases := []struct {
		ram float64
		pre string
	}{
		{16, "qwen3.5:9b"},
		{31.7, "gemma4:12b"},
		{30, "gemma4:12b"},
		{0, "gemma4:12b"},
	}
	for _, tc := range cases {
		info := oneGPU(16)
		info.RAMGB = tc.ram
		choices, _ := Starter(info)
		if got := modelsOf(choices); !equalStrings(got, []string{"gemma4:12b", "qwen3.5:9b"}) {
			t.Fatalf("ram %v: models %v, want [gemma4:12b qwen3.5:9b]", tc.ram, got)
		}
		if got := preselectedModel(t, choices); got != tc.pre {
			t.Errorf("ram %v: preselected %q, want %q", tc.ram, got, tc.pre)
		}
	}
}

func TestStarterFacts(t *testing.T) {
	choices, _ := Starter(oneGPU(16))
	if len(choices) != 2 {
		t.Fatalf("got %d choices, want 2", len(choices))
	}
	gemma, qwen := choices[0], choices[1]
	wantGemma := []Fact{
		{Name: "Editing files", Value: "14 of 15"},
		{Name: "Tool checks", Value: "3 of 3"},
		{Name: "Coding", Value: "11 of 18 (11 s)"},
		{Name: "Writing speed", Value: "102 tokens/s"},
		{Name: "System RAM while editing", Value: "12.4 GB"},
	}
	wantQwen := []Fact{
		{Name: "Editing files", Value: "12 of 15"},
		{Name: "Tool checks", Value: "1 of 3"},
		{Name: "Coding", Value: "7 of 18 (10 s)"},
		{Name: "Writing speed", Value: "96 tokens/s"},
		{Name: "System RAM while editing", Value: "2.8 GB"},
	}
	if !equalFacts(gemma.Facts, wantGemma) {
		t.Errorf("gemma facts %v, want %v", gemma.Facts, wantGemma)
	}
	if !equalFacts(qwen.Facts, wantQwen) {
		t.Errorf("qwen facts %v, want %v", qwen.Facts, wantQwen)
	}
}

func equalFacts(a, b []Fact) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestStarterNoFactsOutsideBand(t *testing.T) {
	for _, vram := range []float64{60, 44, 22, 7, 6} {
		choices, _ := Starter(oneGPU(vram))
		for _, c := range choices {
			if len(c.Facts) != 0 {
				t.Errorf("vram %v: unexpected facts %v", vram, c.Facts)
			}
		}
	}
}

func TestStarterDownloadsAndWhy(t *testing.T) {
	cases := []struct {
		vram  float64
		model string
		dl    float64
		why   string
	}{
		{60, "gpt-oss:120b", 65, "100% clean tool calls in our probe"},
		{44, "qwen4:latest", 36, "83% clean tool calls, 1.3 s median per call, 1M context"},
		{22, "qwen3.8:27b", 19, "87% clean tool calls in our probe"},
		{7, "qwen3.5:9b", 6.6, "fits 8 GB cards with a smaller context"},
		{6, "qwen3.5:4b", 3.4, "small enough to run without much memory"},
	}
	for _, tc := range cases {
		choices, _ := Starter(oneGPU(tc.vram))
		found := false
		for _, c := range choices {
			if c.Model != tc.model {
				continue
			}
			found = true
			if c.DownloadGB != tc.dl {
				t.Errorf("vram %v: %s download = %v GB, want %v", tc.vram, c.Model, c.DownloadGB, tc.dl)
			}
			if c.Why != tc.why {
				t.Errorf("vram %v: %s why = %q, want %q", tc.vram, c.Model, c.Why, tc.why)
			}
		}
		if !found {
			t.Errorf("vram %v: model %s not offered", tc.vram, tc.model)
		}
	}
	choices, _ := Starter(oneGPU(16))
	if choices[0].DownloadGB != 8 || choices[1].DownloadGB != 6.6 {
		t.Errorf("16 GB band downloads = %v, %v; want 8, 6.6", choices[0].DownloadGB, choices[1].DownloadGB)
	}
}
