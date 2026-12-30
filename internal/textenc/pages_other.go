//go:build !windows

package textenc

func ansiPage() uint32 { return 1252 }

// outputPages: elsewhere programs write UTF-8, and other bytes stay as they are.
func outputPages() (oem, ansi uint32) { return 0, 0 }
