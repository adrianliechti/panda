# desktop

A minimal web browser for macOS and Windows. The window has back, forward
and reload buttons and an address bar, all native controls. Each page is
loaded, run and painted by scout.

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
`replace` directive. It needs no modules beyond scout's own, and the scout
module does not depend on it.

## How it works

- `tab.go` drives one `browser.Page`. Input is queued, so the window never
  waits for the page. Mouse moves and scroll deltas are merged. A paint
  goroutine checks the page whenever input or a page event arrives, and
  ten times a second otherwise. It takes a new `ScreenshotImage` only when
  the document, its mutations, the scroll position, the viewport or the
  input have changed. The window is a `View` that shows the frames, the
  location and the cursor.
- `app_darwin.m` and `main_darwin.go` are the macOS window. A page view
  draws the latest frame and passes mouse, wheel and keyboard events to
  Go.
- `main_windows.go` is the Windows window. A child window blits the frames
  with `SetDIBitsToDevice` and passes the input to Go. It is aware of
  per-monitor DPI, and it activates version 6 of the common controls for
  the current look.
- `keys.go` maps macOS key codes and Windows virtual-key codes to DOM key
  events.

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
