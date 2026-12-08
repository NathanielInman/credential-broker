package board

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Theme is what the panel takes from outside its own look, which is the
// drawers' shared one (bar-anchor's palette and look.css, built into
// ui.html). Empty fields keep the panel's defaults.
type Theme struct {
	// Font is the font family every drawer uses, from bar-anchor's
	// style.css.
	Font string `json:"font,omitempty"`
	// CSS is the user's own stylesheet, applied last.
	CSS string `json:"css,omitempty"`
}

var (
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssRule    = regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`)
)

// DrawerFont reads the font family a bar-anchor style.css gives every
// drawer: the last font-family on a rule for window.drawer itself (not
// something inside it), as GTK would apply it.
func DrawerFont(css string) string {
	css = cssComment.ReplaceAllString(css, "")
	font := ""
	for _, m := range cssRule.FindAllStringSubmatch(css, -1) {
		// A rule's selector starts after any statement before it
		// (@define-color ...;, @import ...;).
		sel := m[1]
		if i := strings.LastIndexByte(sel, ';'); i >= 0 {
			sel = sel[i+1:]
		}
		drawer := false
		for _, s := range strings.Split(sel, ",") {
			if strings.TrimSpace(s) == "window.drawer" {
				drawer = true
			}
		}
		if f := declarations(m[2])["font-family"]; drawer && f != "" {
			font = f
		}
	}
	return font
}

func declarations(body string) map[string]string {
	out := map[string]string{}
	for _, d := range strings.Split(body, ";") {
		k, v, ok := strings.Cut(d, ":")
		if !ok {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}

// DrawersCSS is bar-anchor's stylesheet for every drawer,
// ~/.config/bar-anchor/style.css.
func DrawersCSS(home string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" || !filepath.IsAbs(dir) {
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "bar-anchor", "style.css")
}

// LoadTheme builds the panel's theme: the drawers' font from drawersCSS,
// and the user's own userCSS on top.
func LoadTheme(drawersCSS, userCSS string) Theme {
	var t Theme
	if b, err := os.ReadFile(drawersCSS); err == nil {
		t.Font = DrawerFont(string(b))
	}
	if b, err := os.ReadFile(userCSS); err == nil {
		t.CSS = string(b)
	}
	return t
}
