# desktop

A minimal web browser for macOS. The window is plain Cocoa, with back,
forward and reload buttons and an address bar. Each page is loaded, run and
painted by panda.

```sh
cd examples/desktop
go run .            # start page
go run . go.dev     # open a page
```

It needs macOS 12 or newer and the Xcode command line tools: the window is
Objective-C, built with cgo. The example has its own `go.mod`, which points
to the checkout with a `replace` directive. It needs no modules beyond
panda's own, and the panda module does not depend on it.

## How it works

- `app_darwin.m` is the window. Its page view draws the latest frame and
  passes mouse, wheel and keyboard events to Go. The address bar,
  buttons, menus, cursor and window title are AppKit.
- `tab.go` drives one `browser.Page`. Input is queued, so the window never
  waits for the page. Mouse moves and scroll deltas are merged. A paint
  goroutine checks the page whenever input or a page event arrives, and
  ten times a second otherwise. It takes a new `ScreenshotImage` only when
  the document, its mutations, the scroll position, the viewport or the
  input have changed.
- `keys.go` maps macOS key codes and modifier flags to DOM key events.

Clicks, typing, pasting (Cmd+V), wheel and keyboard scrolling, links,
forms, history and `:hover` styles all work. Popups open in the same
window. Failed navigations show an error page, and reloading it tries the
URL again. Anything that isn't a URL or a host name is searched on
DuckDuckGo.

| Keys | |
|---|---|
| Cmd+L | focus the address bar |
| Cmd+R | reload |
| Cmd+[ / Cmd+] | back / forward |
| Cmd+W, Cmd+Q | close / quit |

## Tests

The Go side builds on any platform, and its tests run without a window:

```sh
go test ./...
```
