# The README hero

`artwork/hero.svg` is generated. Edit `hero.py` and run it again:

```sh
python3 artwork/hero/hero.py
```

It needs Python 3 and a dot-files checkout beside this one (`~/Sites/dot-files`, or `DOT_FILES=<dir>`): the bar, the desk, the window chrome, the cursor, the panel's frame and its motion all come from dot-files' herokit (`docs/bar/herokit`), the same kit every Lamproom hero is drawn with.

## The loop

16 seconds on the suite's desk (Tuesday, Nov 10, 14:32), under the real waybar. Claude, in kitty, runs `broker exec --request` for CLOUDFLARE_API_TOKEN to deploy storefront. The Signal Box lamp turns to an amber key, broker's request window springs up in the middle of the screen and the camera rises to it while its countdown runs. A YubiKey touch grants it for an hour, the window says so and closes, the deploy runs with the token redacted, and the lamp's count goes from 6 to 7. A click on the lamp opens the Signal Box panel on Live; a look at Register, back to Live, and Revoke on the deploy's grant puts the lamp back at 6 with the page's toast. A click outside closes the panel. With reduced motion it is a still of the open panel on Live.

## How the file is built

`hero.py` has two halves split by the line `# ---- end of the panel ----`.

- **Above the mark: the two windows broker draws**, with no desk, bar or timeline in them. dot-files' desktop tour (`docs/bar/apps.py`) runs only this half, so keep it free of story globals.
  - `page_css()` reads the stylesheet of `broker-board/ui.html` (and `broker-dialog/ui.html`) into the kit's CSS: `var()` resolved, `color-mix()` turned into `alpha()` and `mix()`, `body` mapped to the window, `#panel` and `#toast` to classes. The kit's `Look` is made with `shared=False`, since the page loads neither GTK's theme nor bar-anchor's `look.css`.
  - `panel(board)` builds the page node for node the way its script does (header, tabs, the Live or Register body, the footer) from a `Board` snapshot. `STATES` holds the looks the story uses: `live`, `register`, `hover`, `revoked` and `empty`.
  - `request(done)` builds the request window, waiting for a touch or granted, with Hyprland's rounding and active border.
  - `draw_drawer`, `draw_request`, `center`, `DRAWER_W`, `REQUEST_W` and `PULSE_CSS` are what `apps.py` calls. `PANELS` lets `preview.py --panel broker <look>` in dot-files draw one look alone.
- **Below the mark: the story.** The bar's states over time (`changes`, from dot-files' `widgets.py`: the lamp's `live`, `asking` and `granted`, and the window title), the camera (`kit.View`), the terminal's lines, the request window, the panel's looks, the clicks and the toast, all with absolute times in seconds. The kit turns them into one CSS loop.

## Following the real interface

The panel and the request window follow the pages as a browser lays them out: load each `ui.html` in headless Chrome with the same made-up snapshot the hero uses, and compare its boxes with the kit's (`preview.py --panel broker live` draws the kit's side). When either page changes, change `hero.py` to match, never the other way round.

- The lamp is what `broker bar` prints (`internal/board/bar.go`): a pie for the soonest grant and the count of live secrets, or the amber key while an agent asks. Its states live in dot-files' `widgets.py`, so the bar here matches every other hero.
- The panel is 640 tall on a 1080p screen and scrolls its middle, so on Live with three grants the Bundles section sits below the fold, as it does in the page.
- The toast is the page's own: centered on the screen 24px above the bar, gone when the panel's surface hides.

## Previewing

Render frames at given seconds with dot-files' preview tool:

```sh
python3 ~/Sites/dot-files/docs/bar/preview.py --svg "$PWD/artwork/hero.svg" 2.6 8.9 12.8 --out /tmp/frames
```

## Rules

- **CSS only.** GitHub shows the hero through an `<img>`, which runs CSS animations but no scripts and no external files. The kit embeds the font it needs.
- **The bar is never redrawn.** Crop or zoom it with `kit.View`, with the crop edges in the gaps between pills, and add any new bar state to dot-files' `widgets.py`.
