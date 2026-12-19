# Scout Desktop

A tabbed browser for macOS 14+ and Windows 11. Scout loads, runs and
paints the pages. The desktop window uses the platform web view for
the controls, the page canvases and Scout's web inspector.

Use Go 1.27.5+ with [Task](https://taskfile.dev). Install the Xcode
command line tools on macOS or the WebView2 runtime on Windows.

```sh
cd app/desktop
task run             # start page
task run -- go.dev   # open a page
task build           # package the app
task test            # run the window and engine tests
```

## How it works

[`main.go`](main.go) starts [go-shell](https://github.com/adrianliechti/go-shell)
with an embedded HTML interface. WKWebView on macOS and WebView2 on
Windows display the tabs, toolbar and inspector. The tab strip reserves
space for the native window buttons on either side. Drag a tab to reorder
it, or drag the empty strip to move the window.

[`tab.go`](tab.go) gives each tab one WebSocket on go-shell's
authenticated loopback server. Tabs share cookies and storage through
one `browser.Browser`, with separate history, scroll positions and
inspectors. A hidden tab stops painting. Closing its socket releases the
page. Closing the last tab opens the start page.

[`web/page.js`](web/page.js) displays the layers in canvases.
Each binary frame has a line of JSON describing the layers and the
updated rectangles followed by their RGBA pixels. The web view scrolls
locally, sends input to Scout and acknowledges each frame after applying
it. Only the window interface and the inspector run in the web view.

| Action | macOS | Windows |
|---|---|---|
| New / close tab | ⌘T / ⌘W | Ctrl+T / Ctrl+W |
| Address bar | ⌘L | Ctrl+L or Alt+D |
| Back / forward | ⌘[ / ⌘] | Alt+Left / Alt+Right |
| Reload tab | ⌘R | Ctrl+R or F5 |
| Toggle Scout's inspector | ⌥⌘I | Ctrl+Shift+I or F12 |

`task build` uses go-shell's `appbundle` tool and Scout's SVG
renderer to package the app with the meerkat icon. The output is
`build/Scout Desktop.app` on macOS or `build/Scout Desktop.exe` on
Windows. To cross-compile for Windows x64, run
`task build TARGET_OS=windows TARGET_ARCH=amd64`.
