// Package plain makes text broker did not write (a command line, a process
// name, an agent's reason) safe to show a human: characters that draw
// nothing, reorder what is around them, or drive a terminal come out as
// visible escapes.
package plain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Line is s on one line: every control or format character, line breaks
// and tabs included, becomes an escape.
func Line(s string) string { return escape(s, "") }

// Text is Line but keeps line breaks and tabs, for text shown in a box of
// its own.
func Text(s string) string { return escape(s, "\n\t") }

// Lines applies Line to each of ss.
func Lines(ss []string) []string { return each(ss, Line) }

// Texts applies Text to each of ss.
func Texts(ss []string) []string { return each(ss, Text) }

func each(ss []string, f func(string) string) []string {
	if ss == nil {
		return nil
	}
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = f(s)
	}
	return out
}

// Cut is s cut to max characters, saying how many it left out.
func Cut(s string, max int) string {
	n := utf8.RuneCountInString(s)
	if n <= max {
		return s
	}
	return string([]rune(s)[:max]) + fmt.Sprintf("… (%d more characters)", n-max)
}

func escape(s, keep string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case strings.ContainsRune(keep, r) || shown(r):
			b.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u{%x}`, r)
		}
		i += n
	}
	return b.String()
}

// shown reports whether r draws something, or is an ordinary space.
func shown(r rune) bool { return r == ' ' || unicode.IsPrint(r) }
