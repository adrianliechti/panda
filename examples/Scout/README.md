# Scout

A web browser for macOS: a native app in Swift (AppKit and Core
Animation) whose pages scout loads, runs and paints. The window scrolls
the page itself, at the display's rate, compositing the page's layers on
the GPU; the engine paints the parts that come into view.

```sh
cd examples/Scout
task                # build build/Scout.app (or: make)
task run            # build and open it
task run -- go.dev  # open a page
task test           # the engine's tests
```

It needs macOS 14 or newer, Go, and the Xcode command line tools (Swift
5.9 or newer); [Task](https://taskfile.dev) or make. No Xcode project: the
app is a Swift package, linked with the engine, which `go build
-buildmode=c-archive` builds from `engine/`.

## How it works

Like a browser's compositor, the window keeps the page as layers and
moves them itself; the page never draws the window's frames.

- **The engine** (`engine/`, Go) runs each tab's page and its
  `browser.Compositor`, which splits the page into layers: the document,
  in tiles of 512 device pixels; the fixed boxes, which stay in the
  viewport; and each sticky box, with its constraint (where it may move
  as the viewport scrolls). A frame sends only what changed: the tiles
  painted, the layers' new contents, the tiles dropped. Tiles that come
  near the viewport are painted ahead, in the direction it scrolls, by
  all cores; those far from it are dropped.
- **The window** (`Sources/Scout/`, Swift) shows the layers as
  `CALayer`s in an `NSScrollView`. Scrolling, momentum and rubber-banding
  are AppKit's and never wait for the page: Core Animation moves the
  tiles on the GPU, puts the fixed layers in the viewport and the sticky
  ones where their constraints put them. Tile pixels go into IOSurfaces
  on the engine's thread, so the main thread only swaps a layer's
  contents.
- **Scroll positions go both ways.** The window tells the page where it
  scrolled (the page runs its scroll events and lays out sticky boxes
  there); a page that scrolls itself (a script, an anchor, a key) moves
  the window, smoothly for keys. Wheel events go to the page too: over an
  element that scrolls, or on a page that cancels them, the page
  scrolls.
- **The C interface** between the two is
  `Sources/ScoutEngine/include/scout.h`: tabs, input, and callbacks with
  the frames. Pixels are not copied on the way: a frame's are valid
  during the callback.

Each window is a tab (native window tabs: ⌘T, the tab bar's +); ⌘L, ⌘R,
⌘[ ⌘], ⌘+ ⌘− ⌘0 do what they do in Safari.

## Web Inspector

The ⓘ button of the toolbar (or ⌥⌘I, the Develop menu) docks scout's web
inspector, [`devtools`](../../devtools/README.md), under the page: its
DOM and styles, its console, its network requests and its storage
(cookies, localStorage, sessionStorage, IndexedDB, the origin private file
system). ⌥⌘C opens the console, ⇧⌘C picks an element on the page (Escape
stops). A tab records its console and network from the start, so they are
there when the inspector opens.

The inspector's frontend is HTML, in a WKWebView (`InspectorView.swift`):
it posts its messages to the engine (`scout_tab_devtools_send`), and the
engine's come back through the `devtools` callback. The element the
inspector highlights is drawn by the window, over the page's layers, from
the boxes the `highlight` callback gives; while the picker is on, the
engine takes the mouse over the page for it.

The mascot, Scout the meerkat, is `engine/mascot.svg`: the start page
shows it, and `Tools/icon.swift` draws the app's icons from it, a light
one and a dark one, which the Dock shows in dark mode. (Finder shows the
light one: an icon with a dark variant takes an asset catalog, which only
Xcode's tools build.)

## Measuring

`task bench` opens a page, scrolls it down at a fling's speed (3000 points
a second, one step a display frame) and prints how smooth that was: the
display frames' intervals, the main thread's time on the engine's frames,
and the frames that showed a part of the page not painted yet:

```
$ task bench URL=https://www.blick.ch
bench: display frames 601: interval median 8.33 ms (120 Hz), p95 8.33, max 8.33, long 0
bench: engine frames 271 (2440 tiles, 1384 of them repainted): main thread 0.10 ms median, 0.65 p95, 1.92 max, 58.5 ms total
bench: frames showing unpainted tiles: 12 of 601 (2.0%), 5 tiles missing at most
```

`SCOUT_BENCH_SPEED` sets the speed; `build/bench` gets what the window
showed before and after, as PNGs. `SCOUT_CPUPROFILE=<file>` profiles the
engine.

When the engine crashes, Go's account of it (the panic, or the signal and
the goroutines' stacks) goes to `~/Library/Logs/Scout/engine-crash.log`:
macOS's crash report shows only a bare `raise` on the thread that
crashed.
