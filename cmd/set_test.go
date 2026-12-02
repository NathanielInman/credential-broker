package cmd

import (
	"strings"
	"testing"
)

func TestCheckTyped(t *testing.T) {
	for _, tc := range []struct {
		value string
		more  bool
		max   int
		want  string
	}{
		{"ghp_token", false, 4095, ""},
		{strings.Repeat("x", 4094), false, 4095, ""},
		{strings.Repeat("x", 4095), false, 4095, "too long for a terminal"},
		{strings.Repeat("x", 9000), false, 0, ""},
		{"first line", true, 4095, "more than one line"},
		{"-----BEGIN PRIVATE KEY-----", false, 4095, "more than one line"},
	} {
		err := checkTyped("API_TOKEN", []byte(tc.value), tc.more, tc.max)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%.20q more=%v max=%d: %v, want %q", tc.value, tc.more, tc.max, err, tc.want)
		}
	}
}
