# Scout apps

Choose a window and run its commands from that directory.

| App | Platform | Window |
|---|---|---|
| [Scout Desktop](desktop) | macOS and Windows 11 | go-shell with a draggable tab strip |
| [Scout for Mac](mac) | macOS | AppKit with native window tabs |

Both directories have their own Taskfile. Run `task run -- go.dev` to
open a page, `task build` to package the app and `task test` to run its tests.

The apps share [the Go tab engine](internal/engine). Each tab drives a
Scout page, its compositor and its web inspector. Scout Desktop sends
frames and input over a local WebSocket. Scout for Mac calls Go through
[a C bridge](mac/bridge).

The [Go module](go.mod) points at the checkout above it so the browser
library stays independent of the desktop dependencies.
