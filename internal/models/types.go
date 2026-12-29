// Package models knows the models work can be pinned to: what the config
// declares (Target) and what probing them measured (Profile).
package models

import "time"

// Target is one usable model, with every default filled in.
type Target struct {
	Name          string // the short handle, unique without regard to case
	Model         string // the server's model ID
	BaseURL       string
	APIKey        string `json:"-"`
	GPU           string
	VRAMGB        float64 // 0 = unknown
	MaxParallel   int     // at least 1
	ContextWindow int     // 0 = unknown
	GoodFor       string
}

// Profile is what probing a model measured. A nil or zero field was not
// measured; it never means "no".
type Profile struct {
	Model           string    `json:"model"`
	BaseURL         string    `json:"base_url"`
	ProbedAt        time.Time `json:"probed_at"`
	ContextWindow   int       `json:"context_window,omitempty"`
	ToolTries       int       `json:"tool_tries,omitempty"`
	ToolOK          int       `json:"tool_ok,omitempty"`
	Vision          *bool     `json:"vision,omitempty"`
	TokensPerSecond float64   `json:"tokens_per_second,omitempty"`
	MedianCallMs    int64     `json:"median_call_ms,omitempty"`
	// Errors holds one line per part of the probe that failed.
	Errors []string `json:"errors,omitempty"`
}
