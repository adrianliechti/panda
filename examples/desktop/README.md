# desktop

A minimal web browser for macOS and Windows. The window has back, forward
and reload buttons and an address bar, all native controls. Each page is
loaded, run and painted by panda.

```sh
cd examples/desktop
go run .            # start page
go run . go.dev     # open a page
```

- **macOS** (12 or newer): the window is Cocoa, written in Objective-C
  and built with cgo, so it needs the Xcode command line tools.
- **Windows** (10 or newer): the window is Win32, called through package
  `syscall`. It needs no cgo, so it cross-compiles:
  `GOOS=windows go build -ldflags -H=windowsgui` builds an `.exe` that
  opens without a console window.

The example has its own `go.mod`, which points to the checkout with a
`replace` directive. It needs no modules beyond panda's own, and the panda
module does not depend on it.

## How it works

A frame is not a new screenshot. `browser.Renderer` keeps the viewport's
image and repaints only what changed since the frame before:

- **Scrolling moves the pixels.** Only the strip that scrolls into view
  is painted, plus the fixed and sticky boxes, where they were and where
  they are. The tab rounds wheel and trackpad deltas to whole device
  pixels, keeping the rest for the next event, so that pixels can move.
- **Other changes repaint what differs.** When the layout changed (a
  `:hover` style, typing, a script changing the DOM), the renderer
  compares the display items with those of the frame before. Only the
  items that differ in what they paint, where, or in paint order are
  painted, where they were and where they are. Canvases are painted again
  for every frame, and count as changed only when their pixels did.
- **The rest is painted in parallel.** A first frame, a resize or a change
  to most of the page is painted in bands, on all cores.
- **Images load in the background.** A frame doesn't wait for them. A
  later frame shows them once they have loaded.

Each frame tells the window how far its pixels moved (`Shift`) and which
areas it painted (`Damage`):

- `tab.go` drives one `browser.Page`. Input is queued, so the window never
  waits for the page. Mouse moves and scroll deltas are merged. The paint
  goroutine renders a frame on every input and page event. It also renders
  one 60 times a second while the page is changing, and 10 times a second
  once it has been still for a second.
- `app_darwin.m` and `main_darwin.go` are the macOS window. The page view
  is a layer-hosting view: it shows the frame as a grid of 256×256-pixel
  Core Animation tiles, which the GPU composites. A frame gives new contents
  only to the tiles it changed, or to all of them when it scrolled.
- `main_windows.go` is the Windows window. It keeps a BGRX copy of the
  frame and applies each frame's shift and damage to it. It invalidates
  only the changed areas, which `WM_PAINT` copies with `SetDIBitsToDevice`.
  It is aware of per-monitor DPI, and it activates version 6 of the common
  controls for the current look.
- `keys.go` maps macOS key codes and Windows virtual-key codes to DOM key
  events. `pixels.go` moves and converts the Windows copy's pixels.

Clicks, typing, pasting, wheel and keyboard scrolling, links, forms,
history and `:hover` styles all work. Popups open in the same window.
Failed navigations show an error page, and reloading it tries the URL
again. Anything that isn't a URL or a host name is searched on DuckDuckGo.

| macOS | Windows | |
|---|---|---|
| Cmd+L | Ctrl+L, Alt+D, F6 | focus the address bar |
| Cmd+R | Ctrl+R, F5 | reload |
| Cmd+[ / Cmd+] | Alt+Left / Alt+Right, mouse back / forward | back / forward |
| Cmd+W, Cmd+Q | Ctrl+W | close |

## Tests

The Go side builds on any platform, and its tests run without a window:

```sh
go test ./...
```
