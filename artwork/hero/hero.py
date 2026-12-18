#!/usr/bin/env python3
"""Writes artwork/hero.svg: the README's animated hero.

A 16 second loop on the suite's desk, the same Tuesday afternoon every
Lamproom hero shows, under the real waybar. Claude, in a terminal, runs
`broker exec --request` for CLOUDFLARE_API_TOKEN to deploy storefront: the
Signal Box lamp turns to an amber key and broker's request window springs
up, waiting for a YubiKey touch. The touch grants it for an hour, the window
says so and closes, the deploy runs with the token redacted from its output,
and the lamp's count goes from 6 to 7. A click on the lamp opens the Signal
Box panel on Live: three grants with their time left, the deploy's among
them. A look at the Register tab, back to Live, and Revoke on the deploy's
grant puts the lamp back at 6. A click outside closes the panel.

The bar, the panel's frame and motion and the desk come from dot-files'
herokit (docs/bar/herokit, beside this checkout; DOT_FILES=<dir> points
elsewhere). Signal Box's panel is a web page, broker-board/ui.html, not a
GTK drawer: the kit reads that page's own stylesheet (and nothing of GTK's
or bar-anchor's look.css, which the page doesn't load), and the panel below
is built element for element the way the page's script builds it. broker's
request window is broker-dialog/ui.html, read the same way. dot-files'
desktop tour runs the part above the panel mark to show both in its own
hero.

Pure CSS animation inside the SVG, so GitHub plays it in an <img>. With
reduced motion it is a still of the open panel on Live.

    python3 artwork/hero/hero.py
"""

import math
import os
import re
import sys
from dataclasses import dataclass, replace
from pathlib import Path

sys.dont_write_bytecode = True  # leave no __pycache__ in dot-files
if "herokit" not in sys.modules:  # dot-files' build.py has it loaded already
    sys.path.insert(0, os.path.join(os.environ.get("DOT_FILES", os.path.expanduser("~/Sites/dot-files")), "docs/bar"))
import herokit as kit  # noqa: E402
from herokit.look import Color  # noqa: E402
from herokit.ui import Ctx, Widget, line_height, svg_text  # noqa: E402
from svgkit import REG  # noqa: E402

APP = Path(__file__).resolve().parents[2]
BOARD = APP / "broker-board/ui.html"
DIALOG = APP / "broker-dialog/ui.html"


# ---------------------------------------------------------------- the pages' stylesheets
# The kit reads GTK's CSS. A page's stylesheet says the same things in web
# terms, so it is put in the kit's words first: custom properties resolved,
# color-mix() as the kit's alpha() and mix(), the font shorthand as its
# parts, the selected tab as a state, and the page's body as the window.

def page_css(page: Path, body: str, inline: str = "") -> tuple[str, dict]:
    """The first stylesheet of `page` as the kit reads it, with its `body`
    rules on the node `body` names, and the page's custom properties.
    `inline` adds what the page's script sets in style attributes."""
    html = page.read_text(encoding="utf-8")
    css = re.search(r"<style[^>]*>(.*?)</style>", html, re.S).group(1) + inline
    css = re.sub(r"/\*.*?\*/", "", css, flags=re.S)
    # @media (the light scheme, reduced motion) and @keyframes hold rules in rules.
    css = re.sub(r"@(?:media|keyframes)[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}", "", css)
    root = re.search(r":root\s*\{(.*?)\}", css, re.S).group(1)
    var = {k: v.strip() for k, v in re.findall(r"--([\w-]+)\s*:\s*([^;]+);", root)}
    css = re.sub(r"var\(--([\w-]+)\)", lambda m: var[m.group(1)], css)

    def mix(m):
        a, p, b = m.group(1).strip(), float(m.group(2)) / 100, m.group(3).strip()
        return f"alpha({a}, {p:g})" if b == "transparent" else f"mix({b}, {a}, {p:g})"

    css = re.sub(r"color-mix\(in srgb,\s*([^,]+?)\s+([\d.]+)%,\s*([^)]+?)\)", mix, css)

    def font(m):
        f = re.match(r"(?:(\d{3}|bold)\s+)?([\d.]+px)(?:/([\d.]+(?:px)?))?", m.group(1).strip())
        if not f:
            return ""
        return (f"font-size: {f.group(2)};" + (f" line-height: {f.group(3)};" if f.group(3) else "")
                + (f" font-weight: {f.group(1)};" if f.group(1) else ""))

    css = re.sub(r"(?<![\w-])font\s*:\s*([^;}]+);?", font, css)
    css = re.sub(r"[\w-]+\s*:\s*inherit\s*;?", "", css)

    def rule(m):
        sel, decls = m.group(1), m.group(2)
        # letter-spacing in em, at the rule's own font size
        size = re.search(r"font-size:\s*([\d.]+)px", decls)
        decls = re.sub(r"(letter-spacing:\s*)([\d.]+)em",
                       lambda e: f"{e.group(1)}{float(e.group(2)) * float(size.group(1) if size else 13):g}px", decls)
        # `* { box-sizing: border-box }`: a min-height counts the rule's
        # padding and border, where GTK's (the kit's) counts the content.
        mh = re.search(r"min-height:\s*([\d.]+)px", decls)
        if mh and "box-sizing: border-box" in css:
            pad = re.search(r"(?<![\w-])padding:\s*([^;]+)", decls)
            p = [px(x) for x in pad.group(1).split()] if pad else [0]
            border = re.search(r"(?<![\w-])border:\s*([\d.]+)px", decls)
            less = p[0] + (p[2] if len(p) > 2 else p[0]) + 2 * (float(border.group(1)) if border else 0)
            decls = decls.replace(mh.group(0), f"min-height: {float(mh.group(1)) - less:g}px")
        return sel + decls

    css = re.sub(r"([^{}]*\{)([^{}]*)", rule, css)
    css = css.replace('[aria-selected="true"]', ":selected")
    css = re.sub(r"#(panel|toast)\b", r".\1", css)
    css = re.sub(r"(^|\})(\s*)(?:html,\s*)?body(\s*\{)", lambda m: m.group(1) + m.group(2) + body + m.group(3), css)
    return css, var


def px(v, default=0.0) -> float:
    m = re.match(r"\s*(-?[\d.]+)", v or "")
    return float(m.group(1)) if m else default


def gaps(look: kit.Look, *path: str) -> tuple[float, float]:
    """A flex or grid container's `gap`: (between rows, between columns)."""
    g = [px(x) for x in (look.style(*path).get("gap") or "0").split()]
    return (g[0], g[-1])


def paint(c: Color, prop="fill") -> str:
    return c.paint(prop)


class Flow(kit.Box):
    """Blocks stacked as a page stacks them: one sibling's bottom margin and
    the next one's top margin collapse into the larger of the two."""

    def __init__(self, children, cls=(), **kw):
        super().__init__("v", children, 0, cls, **kw)

    def _overlap(self, ctx, path):
        kids, out = self.shown(), [0.0]
        for a, b in zip(kids, kids[1:]):
            out.append(min(a.style(ctx, path).margin[2], b.style(ctx, path).margin[0]))
        return out

    def content_h(self, ctx, path, w):
        return super().content_h(ctx, path, w) - sum(self._overlap(ctx, path))

    def draw_content(self, ctx, path, x, y, w, h):
        cy = y
        for c, ov in zip(self.shown(), self._overlap(ctx, path)):
            cy -= ov
            cw = self._child_w(ctx, path, c, w)
            ch = c.height(ctx, path, cw)
            c.draw(ctx, path, x, cy, cw, ch)
            cy += ch


class Block(kit.Box):
    """A box that also paints what the kit leaves out: a `border-left` of
    its own and a ring of `box-shadow: 0 0 0 Npx` round it (the selected
    tile)."""

    def frame(self, st):
        t, r, b, l = super().frame(st)
        return (t, r, b, l + px(st.get("border-left")))

    def draw(self, ctx, path, x, y, w, h):
        st = self.style(ctx, path)
        super().draw(ctx, path, x, y, w, h)
        m = st.margin
        bx, by, bw, bh = x + m[3], y + m[0], w - m[1] - m[3], h - m[0] - m[2]
        rx = st.radius
        left = st.get("border-left")
        if left:
            lw = px(left)
            color = ctx.look.color(left.split()[-1], st.color)
            # border-radius 0 6px 6px 0: the rule's own corners are square
            ctx.out.append(f'<rect x="{bx:.1f}" y="{by:.1f}" width="{lw:g}" height="{bh:.1f}" {paint(color)}/>')
        ring = re.fullmatch(r"0 0 0 ([\d.]+)px (.+)", (st.get("box-shadow") or "").strip())
        if ring:
            rw, rc = float(ring.group(1)), ctx.look.color(ring.group(2), st.color)
            ctx.out.append(f'<rect x="{bx - rw / 2:.1f}" y="{by - rw / 2:.1f}" width="{bw + rw:.1f}" height="{bh + rw:.1f}" '
                           f'rx="{rx + rw / 2:g}" fill="none" {paint(rc, "stroke")} stroke-width="{rw:g}"/>')


class Fixed(kit.Box):
    """A column the page gives a set height, its overflow clipped (the
    panel's scrolling <main>)."""
    n = 0

    def __init__(self, children, h, spacing=0.0, cls=(), **kw):
        super().__init__("v", children, spacing, cls, **kw)
        self.fixed = h

    def height(self, ctx, path, w):
        return self.fixed

    def draw(self, ctx, path, x, y, w, h):
        Fixed.n += 1
        cid = f"sb-main-{Fixed.n}"
        ctx.out.append(f'<clipPath id="{cid}"><rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}"/></clipPath>'
                       f'<g clip-path="url(#{cid})">')
        super().draw(ctx, path, x, y, w, h)
        ctx.out.append("</g>")


class Shape(Widget):
    """A fixed-size drawing: `fn(x, y, w, h)` returns its SVG."""

    def __init__(self, w, h, fn, **kw):
        super().__init__(size=(w, h), **kw)
        self.fn = fn

    def draw_content(self, ctx, path, x, y, w, h):
        ctx.out.append(self.fn(x, y, w, h))


def text_at(x, cy, s, size, color: Color, bold=False, anchor="start"):
    """Text centered on cy, as `dominant-baseline: central` sets it."""
    return svg_text(x, cy + (REG.ascent - REG.descent) / 2 * size, s, size, color, bold, anchor=anchor)


class Lead(kit.Label):
    """A label whose first line starts with a dot (the Register's `<i>`):
    the dot's room is held by two no-break spaces, its width at 11.5px."""

    def __init__(self, text, dot: Color, cls=(), **kw):
        super().__init__("\u00a0\u00a0" + text, cls, wrap=True, **kw)
        self.dot = dot

    def draw_content(self, ctx, path, x, y, w, h):
        super().draw_content(ctx, path, x, y, w, h)
        st = ctx.look.style(*path)
        size = st.font_size
        css = st.get("line-height")
        lh = float(css) * size if css else line_height(size)
        base = y + (lh - line_height(size)) / 2 + REG.ascent * size
        # inline-block 7x7, vertical-align 1px: its bottom 1px over the baseline
        ctx.out.append(f'<circle cx="{x + 3.5:.1f}" cy="{base - 4.5:.1f}" r="3.5" {paint(self.dot)}/>')


# ---------------------------------------------------------------- Signal Box
# broker-board/ui.html, element for element: what render() and its helpers
# build for a snapshot. Its sizes and colors are the page's stylesheet; the
# numbers its script draws with (the ring, the spark, the day strip) are
# taken from the script.

CSS, VARS = page_css(BOARD, "window", inline=".tile.day { padding: 7px 9px; }")  # registerBody's style attribute
LOOK = kit.Look(app_css=CSS, shared=False)
DRAWER_W = 460  # #panel's width, and place(): min(460, the screen less 20)
DRAWER_H = 640  # place(): min(640, the surface's height less 20)
SIDE_GAP = 10  # place()'s GAP: the panel sits this far above the bar's zone
C = {k: LOOK.color(v, None) for k, v in VARS.items() if v.startswith(("#", "rgb"))}


def left(sec: float) -> str:
    """The page's left(): how long, as the ring and the strip say it."""
    sec = max(0, round(sec))
    if sec >= 86400:
        return f"{sec // 86400}d"
    if sec >= 3600:
        hh, mm = sec // 3600, sec % 3600 // 60
        return f"{hh}h" + (f"{mm:02d}" if mm else "")
    if sec >= 60:
        return f"{sec // 60}m"
    return f"{sec}s"


def names(lst, most=2) -> str:
    return ", ".join(lst) if len(lst) <= most else ", ".join(lst[:most]) + f" +{len(lst) - most}"


def plural(n, word):
    return f"{n} {word}" + ("" if n == 1 else "s")


def clock(hm: str) -> int:
    h, m = hm.split(":")[:2]
    s = hm.split(":")[2] if hm.count(":") == 2 else 0
    return int(h) * 3600 + int(m) * 60 + int(s)


NOW = clock("14:32")  # the desk's clock, Tue Nov 10


@dataclass(frozen=True)
class Grant:
    names: tuple
    granted: str
    total: int  # seconds
    who: str
    cwd: str = ""
    reason: str = ""
    via: str = ""
    runs: int = 0
    last_used: str = ""
    spark: tuple = (0,) * 12
    bundle: str = ""

    @property
    def expires(self) -> int:
        return clock(self.granted) + self.total


@dataclass(frozen=True)
class Episode:
    start: str
    kind: str
    names: tuple
    who: str = ""
    cwd: str = ""
    cmd: str = ""
    runs: int = 0
    span: int = 0  # seconds from first run to last
    detail: str = ""
    why: str = ""
    live: bool = False


@dataclass(frozen=True)
class Bundle:
    name: str
    names: tuple
    seconds: int
    key: str = ""
    live: bool = False


@dataclass(frozen=True)
class Board:
    """A snapshot as broker sends it, and where the page is: the tab, the
    selected row, the button under the pointer."""
    grants: tuple
    episodes: tuple = ()
    marks: tuple = ()
    bundles: tuple = ()
    vault: int = 38
    asks: int = 0
    tab: str = "live"
    sel: int = 0
    hover: str = ""  # a spot the pointer is on (:hover)
    host: str = "frostyarch"
    zone: str = "hardware"
    device: str = "YubiKey"

    @property
    def count(self) -> int:
        return sum(len(g.names) for g in self.grants)

    @property
    def level(self) -> str:
        return "live" if self.grants else "quiet"


HOMELAB = ("PLEX_TOKEN", "PROWLARR_API_KEY", "RADARR_API_KEY", "SABNZBD_API_KEY", "SONARR_API_KEY")
STRIPE = Grant(("STRIPE_API_KEY",), "14:00", 3600, "codex", "~/Sites/ledger", "Reconcile the November payouts",
               via="phone pixel", runs=9, last_used="14:29", spark=(0, 1, 0, 2, 1, 0, 1, 2, 2, 0, 0, 0))
DEPLOY = Grant(("CLOUDFLARE_API_TOKEN",), "14:31:30", 3600, "claude", "~/Sites/storefront", "Deploy storefront to Workers",
               runs=1, last_used="14:31:35", spark=(1,) + (0,) * 11)
HOMELAB_GRANT = Grant(HOMELAB, "13:50", 7200, "Signal Box", reason="From Signal Box: the homelab bundle", runs=38,
                      last_used="14:30", spark=(2, 5, 4, 6, 3, 4, 2, 5, 3, 0, 0, 0), bundle="homelab")
EPISODES = (
    Episode("14:31:35", "run", ("CLOUDFLARE_API_TOKEN",), "claude", "~/Sites/storefront", "npm", runs=1, span=17),
    Episode("14:31:30", "grant", ("CLOUDFLARE_API_TOKEN",), "claude", "~/Sites/storefront", detail="for 1h",
            why="Deploy storefront to Workers"),
    Episode("14:03", "run", ("STRIPE_API_KEY",), "codex", "~/Sites/ledger", "python", runs=9, span=26 * 60),
    Episode("14:00", "grant", ("STRIPE_API_KEY",), "codex", "~/Sites/ledger", detail="for 1h via phone pixel",
            why="Reconcile the November payouts"),
    Episode("13:50", "grant", HOMELAB, "Signal Box", detail="for 2h", why="From Signal Box: the homelab bundle"),
    Episode("12:02", "revoke", ("GITHUB_TOKEN",), "you"),
)


def day_marks() -> tuple:
    """The Register's strip over the last 24 hours, as (seconds before now,
    kind): made up, shaped like a working day with this afternoon's grants."""
    import random
    r = random.Random(7)
    marks = []
    for a, b, n in [("16:10", "17:30", 18), ("21:00", "21:50", 7)]:  # yesterday
        for _ in range(n):
            marks.append((NOW + 86400 - r.randint(clock(a), clock(b)), "run"))
    for a, b, n in [("09:05", "10:20", 22), ("11:00", "11:40", 12), ("13:52", "14:30", 30), ("14:03", "14:29", 9),
                    ("14:31:35", "14:31:52", 1)]:
        for _ in range(n):
            marks.append((NOW - r.randint(clock(a), clock(b)), "run"))
    for hm, k, yday in [("16:05", "grant", 1), ("21:00", "grant", 1), ("09:02", "grant", 0), ("11:48", "missed", 0),
                        ("12:02", "revoke", 0), ("13:50", "grant", 0), ("14:00", "grant", 0), ("14:31:30", "grant", 0)]:
        marks.append((NOW + 86400 * yday - clock(hm), k))
    return tuple(marks)


BUNDLE = Bundle("homelab", HOMELAB, 7200, key="h", live=True)
BEFORE = Board((STRIPE, HOMELAB_GRANT), EPISODES[2:], day_marks(), (BUNDLE,))  # the desk's 6 live, before the ask
LIVE = Board((STRIPE, DEPLOY, HOMELAB_GRANT), EPISODES, day_marks(), (BUNDLE,))  # after the touch: 7 live
# The story's moments: the panel open on Live, on Register, the pointer on
# the deploy's Revoke (its row selected, the button lit), and after it.
STATES = {
    "live": LIVE,
    "register": replace(LIVE, tab="register"),
    "hover": replace(LIVE, sel=1, hover="revoke:1"),
    "revoked": replace(LIVE, grants=(STRIPE, HOMELAB_GRANT), sel=1,
                       episodes=(Episode("14:32", "revoke", ("CLOUDFLARE_API_TOKEN",), "Signal Box"),) + EPISODES),
    # What Revoke all leaves (the dot-files tour clicks it).
    "empty": replace(LIVE, grants=(), sel=0, bundles=(replace(BUNDLE, live=False),)),
}
TOAST = "Revoked CLOUDFLARE_API_TOKEN"  # board_serve.go: summarize("Revoked", ...)


def ring(frac: float, label: str, color: Color) -> Shape:
    """ring(): a 44px track with the time left as an arc, the label inside."""
    def draw(x, y, w, h):
        cx, cy, r = x + 22, y + 22, 18
        c = 2 * math.pi * r
        return (f'<circle cx="{cx:.1f}" cy="{cy:.1f}" r="{r}" fill="none" {paint(C["track"], "stroke")} stroke-width="4"/>'
                f'<circle cx="{cx:.1f}" cy="{cy:.1f}" r="{r}" fill="none" {paint(color, "stroke")} stroke-width="4" '
                f'stroke-linecap="round" stroke-dasharray="{c:.2f}" stroke-dashoffset="{c * (1 - frac):.2f}" '
                f'transform="rotate(-90 {cx:.1f} {cy:.1f})"/>' + text_at(cx, cy, label, 10, C["bright"], anchor="middle"))
    return Shape(44, 44, draw, valign="start")


def spark(vals, w, h, color: Color) -> Shape:
    """spark(): a line over a faint fill, a dot on the newest value."""
    def draw(x, y, _w, _h):
        mx, n = max(1, *vals), len(vals)
        pts = [(x + i / (n - 1) * (w - 2) + 1, y + h - 1 - v / mx * (h - 3)) for i, v in enumerate(vals)]
        d = "M" + " L".join(f"{a:.1f} {b:.1f}" for a, b in pts)
        return (f'<path d="{d} L{x + w - 1:.1f} {y + h:.1f} L{x + 1:.1f} {y + h:.1f} Z" {paint(color.with_alpha(0.14))}/>'
                f'<path d="{d}" fill="none" {paint(color, "stroke")} stroke-width="1.5" stroke-linejoin="round"/>'
                f'<circle cx="{x + w - 1:.1f}" cy="{pts[-1][1]:.1f}" r="2" {paint(color)}/>')
    return Shape(w, h, draw, valign="center")


def btn(text: str, cls: str, b: Board, spot: str, key: str = "", valign="fill") -> kit.Button:
    """A `.btn`, lit as :hover when the pointer is on it, with its key."""
    kids = [kit.Label(text)] + ([kit.Label(key, node="kbd", valign="center")] if key else [])
    hover = [":hover"] if b.hover == spot else []
    return kit.Button(kit.HBox(kids, 0, halign="center"), ["btn"] + cls.split() + hover, spot=spot, valign=valign)


def bright(text, where=("div.strip", "b")):
    return (text, LOOK.style(*where).color.hex)


def strip_live(b: Board):
    live = b.grants
    soon = min(live, key=lambda g: g.expires)
    line = kit.Label([(f"{plural(b.count, 'secret')} in {plural(len(live), 'grant')} \u00b7 next to end: ",),
                      bright(soon.names[0]), (f" in {left(soon.expires - NOW)}",)],
                     node="span", cls="grow", wrap=True, hexpand=True)
    return kit.HBox([line, btn("Revoke all", "warn", b, "revoke-all", "R", "center")], gaps(LOOK, "div.strip")[1],
                    node="div", cls="strip stag")


def grant_tile(b: Board, i: int, g: Grant) -> Block:
    ms = g.expires - NOW
    frac = max(0.02, min(1, ms / g.total))
    color = C["caution"] if ms < 15 * 60 else C["frost"]
    who = {"you": "you, from a terminal", "Signal Box": "you, from Signal Box"}.get(g.who, g.who)
    q = LOOK.style("div.gwho", "q").color.hex
    path = ("div.tile.grant",)
    row_gap, col_gap = gaps(LOOK, *path)
    # Row 1 is as tall as the ring's inline <span>: the 44px svg on the
    # baseline of a 13px/1.45 line, with the line's room under it.
    lh = 13 * 1.45
    row1 = 44 + (lh - line_height(13)) / 2 + REG.descent * 13
    if g.bundle:
        name = kit.HBox([kit.Label(g.bundle, node="span", cls="bundle", valign="center"),
                         kit.Label(plural(len(g.names), "secret"))], 0, node="div", cls="gnames", valign="center")
    else:
        name = kit.Label(names(list(g.names), 2), node="div", cls="gnames", valign="center")
    spans = [(who + (f" in {g.cwd}" if g.cwd else ""),)]
    if g.reason:
        spans += [(" \u00b7 ",), (g.reason, q, None, True)]
    if g.via:
        spans += [(f" \u00b7 via {g.via}",)]
    used = plural(g.runs, "run") + (f" \u00b7 last {left(NOW - clock(g.last_used))} ago" if g.last_used else " \u00b7 not used yet")
    mid = kit.VBox([
        kit.HBox([name], 0, size=(-1, row1)),  # align-items: center
        kit.Label(spans, node="div", cls="gwho", wrap=True),
        kit.HBox([spark(g.spark, 80, 14, color), kit.Label(used, node="span", valign="center")],
                 gaps(LOOK, "div.guse")[1], node="div", cls="guse"),
    ], row_gap, hexpand=True)
    acts = kit.VBox([btn("Revoke", "warn", b, f"revoke:{i}"), btn("+1h", "", b, f"extend:{i}")],
                    gaps(LOOK, "div.gact")[0], node="div", cls="gact", valign="start")
    cls = ["tile", "grant", "stag"] + (["sel"] if i == b.sel else [])
    return Block("h", [kit.VBox([ring(frac, left(ms), color)], 0, valign="start"), mid, acts], col_gap,
                 cls, node="div", spot=f"grant:{i}")


def section(a: str, z: str) -> kit.Box:
    """`.sect`: two words at the ends, set in capitals (text-transform)."""
    return kit.HBox([kit.Label(a.upper(), node="span", hexpand=True), kit.Label(z.upper(), node="span")], 0,
                    node="div", cls="sect stag")


def bundles(b: Board) -> list:
    out = [section("Bundles", "one touch each")]
    for bd in b.bundles:
        tail = [(" \u00b7 live", C["frost"].hex)] if bd.live else []
        line = kit.Label([bright(bd.name), (f" \u00b7 {plural(len(bd.names), 'secret')} for {left(bd.seconds)}",)] + tail,
                         node="span", cls="grow", wrap=True, hexpand=True)
        button = btn("Renew" if bd.live else "Grant", "" if bd.live else "go", b, f"bundle:{bd.name}", bd.key, "center")
        out.append(kit.HBox([line, button], gaps(LOOK, "div.strip")[1], node="div", cls="strip stag"))
    return out


def live_body(b: Board) -> list:
    if not b.grants:
        empty = kit.VBox([kit.Label("Nothing is granted.", node="b", xalign=0.5),
                          kit.Label("Agents that need a private secret will ask, and the lamp will tell you.",
                                    wrap=True, xalign=0.5)], 0, node="div", cls="tile empty stag")
        rows = [empty]
    else:
        rows = [strip_live(b)] + [grant_tile(b, i, g) for i, g in enumerate(b.grants)]
        rows.append(kit.Label("A live secret works for any agent on this machine, not only the one that asked.",
                              node="p", cls="note stag", wrap=True))
    return rows + (bundles(b) if b.bundles else [])


KIND = {"run": "frost", "grant": "go", "missed": "caution", "denied": "stop", "revoke": "violet", "lock": "violet",
        "change": "idle"}


def hhmm(t: str) -> str:
    return t[:5]


def day_strip(b: Board, width: float) -> Shape:
    """registerBody()'s svg: 420x58 in its own units, as wide as the tile."""
    W, H = 420, 58
    k = width / W

    def draw(x, y, w, h):
        out = [f'<g transform="translate({x:.1f},{y:.1f}) scale({k:.5f})">']
        xs = lambda ago: 10 + (86400 - ago) / 86400 * (W - 20)  # noqa: E731
        for ago, kind in b.marks:
            if kind == "run":
                out.append(f'<line x1="{xs(ago):.1f}" x2="{xs(ago):.1f}" y1="18" y2="33" {paint(C["frost"], "stroke")} '
                           f'stroke-opacity=".5"/>')
        for ago, kind in b.marks:
            if kind != "run":
                out.append(f'<circle cx="{xs(ago):.1f}" cy="43" r="3.2" {paint(C[KIND[kind]])}/>')
        for hour in (18, 0, 6, 12):
            ago = (NOW - hour * 3600) % 86400
            out.append(svg_text(xs(ago), 56, f"{hour:02d}", 9, C["dim"], anchor="middle"))
        out.append(f'<line x1="{xs(0):.1f}" x2="{xs(0):.1f}" y1="10" y2="47" {paint(C["bright"], "stroke")} '
                   f'stroke-opacity=".45" stroke-dasharray="2 2"/>')
        out.append(svg_text(xs(0) - 2, 8, "now", 9, C["fg"], anchor="end") + "</g>")
        return "".join(out)
    return Shape(width, H * k, draw)


def episode(e: Episode) -> kit.Box:
    who = e.who + (f" in {e.cwd}" if e.cwd else "")
    italic = lambda s: (s, None, None, True)  # noqa: E731
    if e.kind == "run":
        head = names(list(e.names), 3) + (f" \u00b7 {e.cmd}" if e.cmd else "")
        sub = [(plural(e.runs, "run") + (", all ok" if e.runs else "") + f" \u00b7 {who}"
                + (f" \u00b7 {left(e.span)}" if e.span > 60 else ""),)]
        if e.live:
            sub.append((" \u00b7 running", C["frost"].hex))
    elif e.kind == "grant":
        head = "Granted " + names(list(e.names), 3)
        sub = [(f"{e.detail} \u00b7 {who}",)] + ([(" \u00b7 ",), italic(e.why)] if e.why else [])
    else:  # revoke
        head = "Revoked " + names(list(e.names), 3)
        sub = [("from Signal Box" if e.who == "Signal Box" else e.who,)]
    col_gap = gaps(LOOK, "div.tile.ep")[1]
    return kit.HBox([
        kit.Label(hhmm(e.start), node="span", cls="t", size=(46, -1), valign="start"),
        kit.VBox([Lead(head, C[KIND[e.kind]], node="span", cls="h"),
                  kit.Label(sub, node="span", cls="s", wrap=True)], gaps(LOOK, "div.tile.ep")[0], hexpand=True),
    ], col_gap, node="div", cls="tile ep")


def register_body(b: Board) -> list:
    inner = 434 - 2 - 18  # the tile's width less its border and inline padding
    day = kit.VBox([day_strip(b, inner)], 0, node="div", cls="tile day stag")
    flt = kit.HBox([kit.Label("/", node="span", valign="center"),
                    kit.Label([("filter by secret, directory or agent", C["dim"].hex)], node="input", hexpand=True,
                              valign="center")], gaps(LOOK, "label.filter")[1], node="label", cls="filter stag")
    return [day, flt] + [episode(e) for e in b.episodes]


FOOT = {
    "live": [("r", "revoke"), ("R", "revoke all"), ("e", "+1h"), ("j/k", "select"), ("esc", "close")],
    "register": [("/", "filter"), ("tab", "next tab"), ("esc", "close")],
}


def footer(b: Board) -> kit.Label:
    keys = list(FOOT[b.tab])
    if b.tab == "live" and any(bd.key for bd in b.bundles):
        keys.insert(len(keys) - 1, ("/".join(bd.key for bd in b.bundles if bd.key), "bundle"))
    key = LOOK.style("footer", "b").color.hex
    spans = []
    for n, (k, what) in enumerate(keys):
        spans += ([(" \u00b7 ",)] if n else []) + [(k, key), (f" {what}",)]
    return kit.Label(spans, node="footer", wrap=True)


def header(b: Board) -> kit.Box:
    chip = {"live": f"{b.count} live", "quiet": "nothing live"}[b.level]
    name = kit.HBox([Widget(node="i", cls=b.level, size=(9, 9), valign="center"), kit.Label("SIGNAL BOX")],
                    gaps(LOOK, "header", "div.name")[1], node="div", cls="name")
    meta = kit.Label(" \u00b7 ".join([b.host, f"vault: {b.zone}", b.device]), node="div", cls="meta", ellipsize=True)
    ttl = kit.VBox([name, meta], 0, node="div", cls="ttl", hexpand=True)
    return kit.HBox([ttl, kit.Label(chip, node="span", cls=["chip", b.level], valign="start")], gaps(LOOK, "header")[1],
                    node="header")


def tabs(b: Board) -> kit.Box:
    counts = {"live": len(b.grants), "asks": b.asks, "register": "", "vault": b.vault}
    out = []
    for t in ("live", "asks", "register", "vault"):
        kids = [kit.Label(t.capitalize())] + ([kit.Label(str(counts[t]), node="span", cls="n")] if counts[t] != "" else [])
        out.append(kit.Button(kit.HBox(kids, 0, halign="center"), [":selected"] if t == b.tab else [], spot=f"tab:{t}"))
    return kit.HBox(out, gaps(LOOK, "nav")[1], node="nav", homogeneous=True)


def panel(b: Board) -> kit.Drawn:
    """The panel for a snapshot, 460x640: the header, the tabs, the tab's
    body in <main> (which scrolls, so what runs past its foot is cut), the
    keys."""
    head, nav, foot = header(b), tabs(b), footer(b)
    ctx, path = Ctx(LOOK), ("window.drawer.broker", "box.panel")
    st = LOOK.style(*path)
    inner = DRAWER_W - 2 * px(st.get("border")) - st.padding[1] - st.padding[3]
    room = DRAWER_H - 2 * px(st.get("border")) - st.padding[0] - st.padding[2]
    main_h = room - sum(w.height(ctx, path, inner) for w in (head, nav, foot))
    body = live_body(b) if b.tab == "live" else register_body(b)
    main = Fixed(body, main_h, gaps(LOOK, "main")[0], node="main")
    return kit.Panel(LOOK, "broker", DRAWER_W, [head, nav, main, foot], 0, cls=("panel",)).draw()


def toast(text: str) -> kit.Drawn:
    """#toast, shown: a passing line the page centers 24px off the bottom of
    its surface."""
    label = kit.Label(text)
    ctx, path = Ctx(LOOK), ("window.drawer.broker", "box.toast.show")
    st = LOOK.style(*path)
    w = label.nat_w(ctx, path) + st.padding[1] + st.padding[3] + 2 * px(st.get("border"))
    return kit.Panel(LOOK, "broker", w, [label], 0, cls=("toast", "show")).draw()


# ---------------------------------------------------------------- the request window
# broker-dialog/ui.html, as render() builds it for one secret: waiting for a
# touch, then granted. The window is Hyprland's, so it wears Hyprland's
# frame (dot-files' hypr/options.lua: rounding 6, a 3px nord9 border on the
# focused window). The page sets itself in the system's sans; the hero sets
# it in the kit's mono, like everything else.

HYPR = ".panel { border-radius: 6px; box-shadow: 0 0 0 3px #81a1c1, 0 6px 24px rgba(0, 0, 0, .55); }"
DCSS, DVARS = page_css(DIALOG, ".panel", inline=HYPR)
DLOOK = kit.Look(app_css=DCSS, shared=False)
DC = {k: DLOOK.color(v, None) for k, v in DVARS.items() if v.startswith(("#", "rgb"))}
REQUEST_W = 470  # broker-dialog/main.go width
CHAIN = "bash < claude < zsh < kitty"  # the ancestry up to Hyprland, where the session starts
UNTIL = "03:31 PM"  # toLocaleTimeString in en-US, an hour on


def key_icon(x, y, w, h):
    """keySVG(): 20px in a 24 unit box, stroked in the primary color."""
    s = 20 / 24
    return (f'<g transform="translate({x + 9:.1f},{y + 9:.1f}) scale({s:.4f})" fill="none" {paint(DC["primary"], "stroke")} '
            'stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15.5 7.5 19 4"/>'
            '<path d="m21 2-9.6 9.6"/><path d="M17 6l3 3"/><circle cx="7.5" cy="15.5" r="5.5"/></g>')


def request(done: bool, wait: str = "1:58") -> kit.Drawn:
    head = kit.HBox([
        kit.VBox([Shape(38, 38, key_icon)], 0, node="div", cls="icon", valign="center"),
        kit.VBox([kit.Label("An agent wants to use a secret", node="h1"),
                  kit.Label("broker request" if done else f"broker request \u00b7 expires in {wait}", node="div",
                            cls="sub")], 0, node="div", valign="center", hexpand=True),
    ], gaps(DLOOK, "header")[1], node="header")
    secret = kit.HBox([kit.Label("CLOUDFLARE_API_TOKEN", node="span", cls="mono", valign="end"),
                       kit.Label("Cloudflare API, DNS and Workers", node="span", cls="desc", hexpand=True, xalign=1,
                                 valign="end")], gaps(DLOOK, "div.secret")[1], node="div", cls="secret")
    if done:
        for_v = kit.Label(f"1 hour, until {UNTIL}", node="div", cls="v")
    else:
        select = kit.HBox([kit.Label("1 hour (asked)", valign="center")], 0, node="select", spot="for")
        for_v = kit.HBox([kit.VBox([select], 0, valign="center"),
                          kit.Label(f" until {UNTIL}", node="span", cls="sub", valign="center")], 0, node="span")
    row_gap, col_gap = gaps(DLOOK, "div.grid")

    def kv(k, v):
        return kit.HBox([kit.Label(k, node="div", cls="k", size=(92, -1), valign="start"),
                         v if isinstance(v, Widget) else kit.Label(v, node="div", cls="v mono", valign="start", wrap=True,
                                                                    hexpand=True)],
                        col_gap)
    grid = kit.VBox([kv("For", for_v), kv("Asked by", CHAIN), kv("Directory", "~/Sites/storefront"),
                     kv("Will run", "npm run deploy")], row_gap, node="div", cls="grid")
    claim = Block("v", [kit.Label("The agent says (unverified)", node="div", cls="who"),
                        kit.Label("Deploy storefront to Workers", node="div", cls="long", wrap=True)], 0,
                  node="div", cls="claim")
    note = kit.Label("While granted, any agent on this machine can use it, not just this one.", node="div", cls="note",
                     wrap=True)
    if done:
        mark = kit.VBox([Shape(22, 22, lambda x, y, w, h: (
            f'<circle cx="{x + 11:.1f}" cy="{y + 11:.1f}" r="11" {paint(DC["ok"])}/>'
            + text_at(x + 11, y + 11, "\u2713", 13, Color(255, 255, 255), anchor="middle")))], 0, valign="center")
        action = kit.VBox([kit.HBox([mark, kit.Label("Granted for 1h", valign="center")], gaps(DLOOK, "div.result")[1],
                                    node="div", cls="result")], 0, node="div", cls="action")
        dock = kit.VBox([action], 0, node="div", cls="dock")
    else:
        # .dot's pulse: a box-shadow of the ok color spreading 10px as it
        # fades (PULSE_CSS below plays it; without it the ring stays hidden).
        dot = Shape(12, 12, lambda x, y, w, h: (
            f'<circle class="sb-pulse" opacity="0" cx="{x + 6:.1f}" cy="{y + 6:.1f}" r="16" {paint(DC["ok"].with_alpha(.6))} '
            f'style="transform-box:fill-box;transform-origin:center"/>'
            f'<circle cx="{x + 6:.1f}" cy="{y + 6:.1f}" r="6" {paint(DC["ok"])}/>'), valign="center")
        action = kit.HBox([kit.VBox([dot], 0, valign="center"),
                           kit.VBox([kit.Label("Touch your YubiKey to approve", node="div", cls="title"),
                                     kit.Label("or press Deny to turn it down", node="div", cls="hint")], 0)],
                          gaps(DLOOK, "div.action.touch")[1], node="div", cls="action touch")
        foot = kit.HBox([kit.Space(), kit.Button("Deny", spot="deny")], gaps(DLOOK, "footer")[1], node="footer")
        dock = kit.VBox([action, foot], 0, node="div", cls="dock")
    # .label is set in capitals (text-transform)
    view = Flow([head, kit.Label("SECRET", node="div", cls="label"), secret,
                 kit.Label("REQUEST", node="div", cls="label"), grid, claim, note, dock], node="div")
    d = kit.Panel(DLOOK, "request", REQUEST_W, [view], 0, cls=("panel",)).draw()
    if not done:  # the select's chevron: 10x6, 8px from its right edge
        x, y, w, h = d.spots["for"]
        d.svg += (f'<path d="M{x + w - 18:.1f} {y + h / 2 - 3:.1f}l5 5 5-5" fill="none" {paint(DC["muted"], "stroke")} '
                  f'stroke-width="1.5"/>')
    return d


# The touch dot's @keyframes pulse, for a page that wants it playing.
PULSE_CSS = ("<style>.sb-pulse { animation: sb-pulse 1.4s infinite; }"
             "@keyframes sb-pulse { 0% { opacity: 1; transform: scale(.375); } 70% { opacity: 0; transform: scale(1); }"
             " 100% { opacity: 0; transform: scale(.375); } }"
             "@media (prefers-reduced-motion: reduce) { .sb-pulse { animation: none; } }</style>")


# ---- the dot-files tour's interface (docs/bar/apps.py)

def draw_drawer(state: str):
    """A Signal Box look by name (STATES): (svg, height, spots), spots as
    (x, y, w, h) in the panel's own coordinates: tab:<name>, revoke-all,
    revoke:<i> and extend:<i> (the grants' buttons), bundle:<name>."""
    p = panel(STATES[state])
    return p.svg, p.h, p.spots


def draw_request(done: bool):
    """The request window, waiting for a touch or granted: (svg, h, spots)."""
    p = request(done)
    return p.svg, p.h, p.spots


def center(spot):
    x, y, w, h = spot
    return x + w / 2, y + h / 2


# Each look by name, for `preview.py --panel broker live` in dot-files.
PANELS = {**{k: (lambda k=k: panel(STATES[k])) for k in STATES},
          "request": lambda: request(False), "granted": lambda: request(True)}


# ---- end of the panel ----
# dot-files' bar hero (docs/bar/apps.py) runs everything above this line
# to draw the panel in its own tour, so keep the panel's code above it and
# the story below it.

from bar import BAR_Y, W as DESK_W  # noqa: E402
from svgkit import CAUTION, CUT, DIM, FG, FROST, GO, Svg, at, visible_points  # noqa: E402

T = 16.0  # loop seconds
ASK = 1.3  # broker exec --request finds no grant and asks
OPEN_REQ = ASK + 0.05  # the request window maps
CAM_UP, CAM_DOWN = 1.75, 5.6  # the camera goes up to the window and back to the bar
TOUCH = 4.6  # the YubiKey is touched: granted
CLOSE_REQ = TOUCH + 1.1  # finish(): the window exits 1.1 s after it says granted
CLICK_LAMP, OPEN = 7.9, 7.98
CLICK_REG, CLICK_LIVE = 9.5, 11.0
CLICK_REVOKE = 12.4
LAG = 0.15  # an action goes to broker and a new snapshot comes back
CLICK_OUT = 14.3
RESET = 15.3
STILL = 8.9  # reduced motion: the panel open on Live, the deploy done

ALT = (
    "A dark desktop under a floating waybar of frosted pills, whose Signal Box lamp is a frost pie with a 6 beside "
    "it. In a terminal Claude runs broker exec --request for CLOUDFLARE_API_TOKEN to deploy storefront. The lamp "
    "turns to an amber key and broker's request window springs up: the secret, the hour asked for, the chain that "
    "asked, the directory, the command, the agent's reason, and Touch your YubiKey to approve, with its countdown "
    "running. A touch grants it for 1h and the window closes; the deploy runs with the token shown as "
    "[REDACTED:CLOUDFLARE_API_TOKEN], and the lamp reads 7. A click on the lamp opens the Signal Box panel on Live: "
    "7 secrets in 3 grants, each with a ring of the time left, who asked from where and why, and Revoke and +1h "
    "buttons. A click on Register shows the last 24 hours, the deploy's grant and run on top; back on Live, Revoke "
    "on the deploy's grant drops it, a toast says Revoked CLOUDFLARE_API_TOKEN, and the lamp reads 6 again. A click "
    "outside closes the panel."
)

hero = kit.Hero(T, STILL, ALT, made_by="artwork/hero/hero.py with dot-files' docs/bar/herokit", changes={
    # The bar names the focused window: the agent's terminal, then the
    # request window while it asks.
    "hyprland/window": [(0.0, "storefront"), (OPEN_REQ, "request"), (CLOSE_REQ + 0.17, "storefront")],
    "custom/broker": [(ASK, "asking"), (TOUCH, "granted"), (CLICK_REVOKE + LAG, "live")],
})
hero.defs.append(PULSE_CSS)

# The camera: the bar's right half, the panel above the lamp and the
# terminal beside it (the view's left edge falls between the window title
# and the media pill), and higher up while the request window asks, since
# Hyprland centers it on the screen (the bar is out of view there, so the
# camera may also slide left to show the window whole).
VIEW = kit.View(720, BAR_Y + 34 - kit.CANVAS_H, 1200)
hero.view(VIEW)
hero.view(replace(VIEW, x=705, y=225), CAM_UP)
hero.view(VIEW, CAM_DOWN)

# The terminal the agent works in.
TX, TY, TW, TH = 1385, 440, 505, 430
hero.window(TX, TY, TW, TH, "kitty \u00b7 claude \u00b7 ~/Sites/storefront")
svg: Svg = hero.svg


def term(y, s, color=FG, spans=None, bold=False):
    """A terminal line, shown during `spans` (always, without)."""
    if spans:
        name = svg.keyframes("opacity", visible_points(spans, fade=0.05, loop=T))
        svg.add(f'<g class="a" style="animation-name:{name}" opacity="{1 if at(spans, STILL) else 0}">')
    svg.text(TX + 20, y, s, 13, color, 700 if bold else 400)
    if spans:
        svg.add("</g>")


y = TY + 66
term(y, "\u25cf Deploying storefront. The token stays in broker.", DIM)
y += 30
term(y, "$ broker exec --request CLOUDFLARE_API_TOKEN \\", FROST, [(0.35, RESET)])
term(y + 22, '    --reason "Deploy storefront to Workers" \\', FROST, [(0.6, RESET)])
term(y + 44, "    -- npm run deploy", FROST, [(0.85, RESET)])
# Once granted, broker's line on stderr (request.go), then the deploy's own
# output, the token's value replaced on its way out (exec.go, redact).
y += 76
term(y, "granted CLOUDFLARE_API_TOKEN for 1h (until 2026-11-10", FG, [(TOUCH + 0.15, RESET)])
term(y + 22, "15:31:30)", FG, [(TOUCH + 0.15, RESET)])
out = [("> storefront@1.4.0 deploy", DIM), ("> wrangler deploy", DIM), ("token [REDACTED:CLOUDFLARE_API_TOKEN]", CAUTION),
       ("Uploaded storefront (2.31 sec)", FG), ("Deployed storefront triggers (0.84 sec)", FG)]
for i, (s, c) in enumerate(out):
    term(y + 54 + 22 * i, s, c, [(CLOSE_REQ + 0.15 + 0.22 * i, RESET)])
term(y + 54 + 22 * len(out) + 10, "\u25cf Deployed. The token never entered my context.", GO,
     [(CLOSE_REQ + 0.4 + 0.22 * len(out), RESET)])

# broker's request window: Hyprland floats it centered on the screen above
# the bar, and keeps its top where it was when the granted view is shorter.
# Its countdown ticks each second until the touch.
ticks = [(OPEN_REQ + k, request(False, "%d:%02d" % divmod(120 - k, 60))) for k in range(int(TOUCH - OPEN_REQ) + 1)]
ask = ticks[0][1]
granted = request(True)
granted = kit.Drawn(granted.svg, granted.w, ask.h, granted.spots, granted.rows)
RX, RY = (DESK_W - REQUEST_W) / 2, (BAR_Y - ask.h) / 2
hero.panels.append(kit.Placed(RX, RY + ask.h, (DESK_W / 2, RY + ask.h / 2), ticks + [(TOUCH, granted)], OPEN_REQ,
                              CLOSE_REQ))

# The panel: open on Live, a look at Register, back to Live, the pointer on
# the deploy's Revoke, and the grant gone.
looks = {k: panel(v) for k, v in STATES.items()}
drawer = hero.panel("custom/broker", [(0.0, looks["live"]), (CLICK_REG + 0.02, looks["register"]),
                                      (CLICK_LIVE + 0.02, looks["live"]), (CLICK_REVOKE - 0.45, looks["hover"]),
                                      (CLICK_REVOKE + LAG, looks["revoked"])], OPEN, CLICK_OUT + 0.05, gap=SIDE_GAP)
hero.hover(CLICK_LAMP - 1.3, (TX + TW - 90, TY + TH - 50))  # waits by the terminal while the key is touched
hero.click(CLICK_LAMP, "custom/broker")
for t, spot in [(CLICK_REG, "tab:register"), (CLICK_LIVE, "tab:live"), (CLICK_REVOKE, "revoke:1")]:
    hero.click(t, drawer.point(spot, t))
    hero.press(drawer, spot, t)
hero.click(CLICK_OUT, (840, 600))
hero.rest = hero.to_canvas((TX + TW - 90, TY + TH - 50), 0)

# The page's toast, centered 24px off the bottom of the panel's surface (the
# whole screen above the bar), over the panel; it goes when the surface
# hides after the close. It slides in solid (half faded, the footer reads
# through it), and like the panel it paints nothing on the bar's strip.
tst = toast(TOAST)
shown_from, gone = CLICK_REVOKE + LAG + 0.05, CLICK_OUT + 0.05 + 0.17
low = {"opacity": "1", "transform": "translateY(10px)"}
hidden, up = {**low, "opacity": "0"}, {**low, "transform": "translateY(0px)"}
name = svg.frames([(0.0, hidden), (shown_from, hidden), (shown_from + CUT, low), (shown_from + 0.22, up), (gone, up), (gone + CUT, hidden)])
hero.defs.append(f'<clipPath id="toast-above-bar"><rect width="{DESK_W}" height="{BAR_Y}"/></clipPath>')
hero.over.append(f'<g clip-path="url(#toast-above-bar)"><g class="a" style="animation-name:{name}" opacity="{1 if shown_from < STILL < gone else 0}">'
                 f'<g transform="translate({DESK_W / 2 - tst.w / 2:.1f},{BAR_Y - 24 - tst.h:.1f})">{tst.svg}</g></g></g>')

result = hero.render()
Path(__file__).resolve().parents[1].joinpath("hero.svg").write_text(result, encoding="utf-8")
print(f"wrote artwork/hero.svg ({len(result) // 1024} KB); panel {DRAWER_W}x{looks['live'].h:.0f} at "
      f"({drawer.x:.0f}, {drawer.bottom - looks['live'].h:.0f}); request window {REQUEST_W}x{ask.h:.0f} at ({RX:.0f}, {RY:.0f})")
