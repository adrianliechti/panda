# chromesurface

Regenerates the two tables that give panda's JavaScript objects Chrome's
shape:

- `js/v8order.txt`: the member order of the ECMAScript builtins and
  intrinsics in V8 (`Object.getOwnPropertyNames(Array.prototype)`), which
  the engine applies as it builds them (`js/v8order.go`).
- `browser/chromesurface.txt`: for every interface object, prototype and
  namespace panda has (and the window, `document` and `location`), Chrome's
  own keys in order, which of them are enumerable and the length of each
  method, which the browser applies once a realm is set up
  (`browser/surface.go`).

Both list only the objects and keys panda has too: rerun the tool when
panda gains interfaces or members, and after a Chrome update.

```sh
CHROME_BIN=/path/to/chrome node tools/chromesurface/dump.mjs
```

It builds panda from the checkout (or uses `PANDA_BIN`), loads a blank page
from 127.0.0.1 (a secure context) in both over CDP and writes the tables.
It needs Node.js 22 or later (for its built-in WebSocket) and Go.
