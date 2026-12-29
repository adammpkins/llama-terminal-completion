package hardware

// Choice is one model the user can start with. Exactly one of the choices
// Starter returns has Preselected set.
type Choice struct {
	Model       string
	Label       string
	Why         string
	DownloadGB  float64
	Preselected bool
	Facts       []Fact
}

// Fact is one measured number shown next to a choice.
type Fact struct {
	Name  string
	Value string
}

// Starter picks the starter models that fit the memory of the machine and
// preselects exactly one of them. The returned note warns that the pick is
// slow without a graphics card, and mentions when no card was detected.
func Starter(i Info) ([]Choice, string) {
	switch u := usableGB(i); {
	case u >= 60:
		return []Choice{{
			Model:       "gpt-oss:120b",
			Label:       "GPT-OSS 120B",
			Why:         "100% clean tool calls in our probe",
			DownloadGB:  65,
			Preselected: true,
		}}, ""
	case u >= 44:
		return []Choice{{
			Model:       "qwen4:latest",
			Label:       "Qwen 4",
			Why:         "83% clean tool calls, 1.3 s median per call, 1M context",
			DownloadGB:  36,
			Preselected: true,
		}}, ""
	case u >= 22:
		return []Choice{{
			Model:       "qwen3.8:27b",
			Label:       "Qwen 3.8 27B",
			Why:         "87% clean tool calls in our probe",
			DownloadGB:  19,
			Preselected: true,
		}}, ""
	case u >= 14.5:
		gemma := Choice{
			Model:       "gemma4:12b",
			Label:       "Gemma 4 12B",
			Why:         "best file editing and tool checks in our probe",
			DownloadGB:  8,
			Preselected: true,
			Facts: []Fact{
				{Name: "Editing files", Value: "14 of 15"},
				{Name: "Tool checks", Value: "3 of 3"},
				{Name: "Coding", Value: "11 of 18 (11 s)"},
				{Name: "Writing speed", Value: "102 tokens/s"},
				{Name: "System RAM while editing", Value: "12.4 GB"},
			},
		}
		qwen := Choice{
			Model:      "qwen3.5:9b",
			Label:      "Qwen 3.5 9B",
			Why:        "uses less system RAM",
			DownloadGB: 6.6,
			Facts: []Fact{
				{Name: "Editing files", Value: "12 of 15"},
				{Name: "Tool checks", Value: "1 of 3"},
				{Name: "Coding", Value: "7 of 18 (10 s)"},
				{Name: "Writing speed", Value: "96 tokens/s"},
				{Name: "System RAM while editing", Value: "2.8 GB"},
			},
		}
		// A 32 GB PC reports 31.7 GB, so the cutoff is 30.
		if i.RAMGB > 0 && i.RAMGB < 30 {
			gemma.Preselected = false
			qwen.Preselected = true
		}
		return []Choice{gemma, qwen}, ""
	case u >= 7:
		return []Choice{{
			Model:       "qwen3.5:9b",
			Label:       "Qwen 3.5 9B",
			Why:         "fits 8 GB cards with a smaller context",
			DownloadGB:  6.6,
			Preselected: true,
		}}, ""
	default:
		note := "the model will be slow without a graphics card"
		if len(i.GPUs) == 0 && !i.Unified {
			note = "no graphics card detected; " + note
		}
		return []Choice{{
			Model:       "qwen3.5:4b",
			Label:       "Qwen 3.5 4B",
			Why:         "small enough to run without much memory",
			DownloadGB:  3.4,
			Preselected: true,
		}}, note
	}
}

// usableGB is the memory a model can use on the machine: the largest single
// GPU, or 75% of the RAM when the memory is unified.
func usableGB(i Info) float64 {
	if i.Unified {
		return 0.75 * i.RAMGB
	}
	var best float64
	for _, g := range i.GPUs {
		if g.VRAMGB > best {
			best = g.VRAMGB
		}
	}
	return best
}
