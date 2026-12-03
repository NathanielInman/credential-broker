package outside

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// timeout is how long a compositor gets to answer, connecting included.
const timeout = 800 * time.Millisecond

// maxReply bounds a reply. A layers reply is a few kilobytes.
const maxReply = 16 << 20

const (
	hyprland = "Hyprland"
	niri     = "niri"
	sway     = "sway"
)

// candidate is a compositor with a socket here.
type candidate struct {
	name, socket string
	// display is the Wayland display it serves, "" when it does not say.
	display string
	// elsewhere: that display is not the one this process is on.
	elsewhere bool
}

// compositor is the compositor whose IPC answers here, or "".
//
// A compositor started inside another inherits the outer one's variables,
// so one that serves a different WAYLAND_DISPLAY than ours only counts when
// no other answers.
func compositor() string {
	for _, c := range candidates() {
		if conn, err := net.DialTimeout("unix", c.socket, timeout); err == nil {
			conn.Close()
			return c.name
		}
	}
	return ""
}

// expectsHyprland says whether this session looks like Hyprland's, without
// asking it.
func expectsHyprland() bool {
	all := candidates()
	return len(all) > 0 && all[0].name == hyprland
}

// candidates are the compositors with a socket here, the likeliest first.
func candidates() []candidate {
	var all []candidate
	if s := hyprSocket(); s != "" {
		all = append(all, candidate{name: hyprland, socket: s, display: hyprDisplay(s)})
	}
	if s := os.Getenv("NIRI_SOCKET"); exists(s) {
		all = append(all, candidate{name: niri, socket: s, display: niriDisplay(s)})
	}
	if s := os.Getenv("SWAYSOCK"); exists(s) {
		all = append(all, candidate{name: sway, socket: s})
	}
	return order(os.Getenv("WAYLAND_DISPLAY"), all)
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func order(ours string, all []candidate) []candidate {
	// It may be a path.
	ours = ours[strings.LastIndexByte(ours, '/')+1:]
	for i := range all {
		all[i].elsewhere = ours != "" && all[i].display != "" && all[i].display != ours
	}
	sort.SliceStable(all, func(i, j int) bool { return !all[i].elsewhere && all[j].elsewhere })
	return all
}

// hyprSocket is Hyprland's request socket, or "" outside Hyprland.
func hyprSocket() string {
	sig := os.Getenv("HYPRLAND_INSTANCE_SIGNATURE")
	if sig == "" {
		return ""
	}
	var dirs []string
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" {
		dirs = append(dirs, rt)
	}
	for _, d := range append(dirs, "/tmp") {
		if s := filepath.Join(d, "hypr", sig, ".socket.sock"); exists(s) {
			return s
		}
	}
	return ""
}

// hyprDisplay is the Wayland display the Hyprland at sock serves: the
// second line of the lock file next to it.
func hyprDisplay(sock string) string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(sock), "hyprland.lock"))
	lines := strings.Split(string(b), "\n")
	if len(lines) < 2 {
		return ""
	}
	return strings.TrimSpace(lines[1])
}

// niriDisplay reads the display out of niri.<display>.<pid>.sock.
func niriDisplay(sock string) string {
	name, ok := strings.CutPrefix(filepath.Base(sock), "niri.")
	if !ok {
		return ""
	}
	if name, ok = strings.CutSuffix(name, ".sock"); !ok {
		return ""
	}
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return ""
	}
	return name[:i]
}

// query sends Hyprland one request and returns the reply, in one deadline
// over the whole exchange.
func query(sock, request string) ([]byte, error) {
	until := time.Now().Add(timeout)
	conn, err := net.DialTimeout("unix", sock, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(until)
	if _, err := io.WriteString(conn, request); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(conn, maxReply))
}

// layer is one layer-shell surface, in layout coordinates.
type layer struct {
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	W         float64 `json:"w"`
	H         float64 `json:"h"`
	Namespace string  `json:"namespace"`
	PID       int     `json:"pid"`
	// level is "0" (background) to "3" (overlay).
	level string
}

func (l layer) contains(x, y float64) bool {
	return Rect{l.X, l.Y, l.W, l.H}.contains(x, y)
}

func parseLayers(b []byte) ([]layer, error) {
	var monitors map[string]struct {
		Levels map[string][]layer `json:"levels"`
	}
	if err := json.Unmarshal(b, &monitors); err != nil {
		return nil, err
	}
	var all []layer
	for _, m := range monitors {
		for level, ls := range m.Levels {
			for _, l := range ls {
				l.level = level
				all = append(all, l)
			}
		}
	}
	return all, nil
}

// client is one window, in layout coordinates.
type client struct {
	Address      string     `json:"address"`
	Mapped       bool       `json:"mapped"`
	At           [2]float64 `json:"at"`
	Size         [2]float64 `json:"size"`
	Class        string     `json:"class"`
	InitialClass string     `json:"initialClass"`
	Title        string     `json:"title"`
	InitialTitle string     `json:"initialTitle"`
}

func (c client) contains(p Press) bool {
	return Rect{c.At[0], c.At[1], c.Size[0], c.Size[1]}.contains(p.X, p.Y)
}

// request says whether this is broker's request window (broker-dialog).
func (c client) request() bool {
	const class, title = "broker", "broker request"
	return c.Class == class || c.InitialClass == class || c.Title == title || c.InitialTitle == title
}
