package textenc

import (
	"runtime"
	"strings"
	"testing"
)

func TestDecodeAndBack(t *testing.T) {
	for name, tc := range map[string]struct{ data, text string }{
		"utf-8":            {"Tür\r\n", "Tür\r\n"},
		"utf-8 with mark":  {"\xef\xbb\xbfTür", "Tür"},
		"utf-16":           {"\xff\xfeT\x00\xfc\x00r\x00\n\x00", "Tür\n"},
		"utf-16 be":        {"\xfe\xff\x00T\x00\xfc", "Tü"},
		"utf-16 no mark":   {"T\x00u\x00e\x00r\x00\n\x00", "Tuer\n"},
		"empty":            {"", ""},
		"binary":           {"\x00\x01\xff\xfe\x02", "\x00\x01\xff\xfe\x02"},
		"picture":          {"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"},
		"half a character": {"\xff\xfeT\x00\xfc", "\xff\xfeT\x00\xfc"},
	} {
		text, enc := Decode([]byte(tc.data))
		back, err := enc.Encode(text)
		if text != tc.text || err != nil || string(back) != tc.data {
			t.Errorf("%s: %q, back %q, %v", name, text, back, err)
		}
	}
	if ansiPage() == 1252 {
		text, enc := Decode([]byte("gr\xf6\xdfer \x96 T\xfcr"))
		if text != "größer – Tür" {
			t.Errorf("code page: %q", text)
		}
		if _, err := enc.Encode("a → b"); err == nil || !strings.Contains(err.Error(), "→") {
			t.Errorf("a character the page lacks: %v", err)
		}
	}
}

func TestOutput(t *testing.T) {
	if got := Output([]byte("ok ü\n")); got != "ok ü\n" {
		t.Errorf("%q", got)
	}
	if got := Output([]byte("H\x00i\x00\r\x00\n\x00")); got != "Hi\r\n" {
		t.Errorf("utf-16: %q", got)
	}
	if runtime.GOOS != "windows" {
		return
	}
	if oem, ansi := outputPages(); (oem == 437 || oem == 850) && ansi == 1252 {
		if got := Output([]byte("T\x81r\nT\xfcr\nTür\n\xc3\xc4\xc4 a\n")); got != "Tür\nTür\nTür\n├── a\n" {
			t.Errorf("%q", got)
		}
	}
}
