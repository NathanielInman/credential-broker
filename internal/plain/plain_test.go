package plain

import "testing"

func TestLine(t *testing.T) {
	for in, want := range map[string]string{
		"deploy to dev":   "deploy to dev",
		"a\nb\tc":         `a\x0ab\x09c`,
		"\x1b]52;c;x\x07": `\x1b]52;c;x\x07`,
		"a‮b":             `a\u{202e}b`,
		"zero​width":      `zero\u{200b}width`,
		"bad\xffbyte":     `bad\xffbyte`,
		"naïve 日本 🔑 …":    "naïve 日本 🔑 …",
		"next\u0085line":  `next\u{85}line`,
		"para graph":      `para\u{2029}graph`,
	} {
		if got := Line(in); got != want {
			t.Errorf("Line(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Text("a\nb\tc\r\x1b"); got != "a\nb\tc"+`\x0d\x1b` {
		t.Errorf("Text = %q", got)
	}
}

func TestCut(t *testing.T) {
	if got := Cut("日本語", 3); got != "日本語" {
		t.Errorf("Cut = %q", got)
	}
	if got := Cut("日本語です", 3); got != "日本語… (2 more characters)" {
		t.Errorf("Cut = %q", got)
	}
}
