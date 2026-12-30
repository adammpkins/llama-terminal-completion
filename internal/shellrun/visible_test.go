package shellrun

import "testing"

func TestDisplay(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain text", "a\tb\nc", "a\tb\nc"},
		{"windows line ends", "a\r\nb", "a\nb"},
		{"overwriting a line", "rm -rf /\rls      ", "rm -rf /ls      "},
		{"color", "\x1b[31mred", `\x1b[31mred`},
		{"clipboard", "\x1b]52;c;ZXZpbA==\a", `\x1b]52;c;ZXZpbA==\a`},
		{"one-character escape", "\u009b31m", `\u009b31m`},
		{"reversed text", "a\u202egpj", `a\u202egpj`},
		{"special spaces", "1\u00a0000\u202f€", "1\u00a0000\u202f€"},
		{"joined emoji", "👩\u200d💻 ❤\ufe0f", "👩\u200d💻 ❤\ufe0f"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Display(tc.in); got != tc.want {
				t.Errorf("Display(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestVisibleShowsWhatShowsNothing(t *testing.T) {
	for in, want := range map[string]string{
		"a\U000e0148\U000e0155b": `a\U000e0148\U000e0155b`,
		"a\u3164b":               `a\u3164b`,
		"a\u034fb":               `a\u034fb`,
		"x\ufe0f\ufe0f\ufe0e":    "x\ufe0f" + `\ufe0f\ufe0e`,
		"\u2764\ufe0f 1\ufe0f":   "\u2764\ufe0f 1\ufe0f",
		"\ufe0fx":                `\ufe0fx`,
	} {
		if got := Visible(in); got != want {
			t.Errorf("%+q comes out as %+q, want %+q", in, got, want)
		}
	}
}
