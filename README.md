# panda

A headless browser for AI agents, written in pure Go (no cgo).

panda loads web pages, runs their JavaScript and gives you the result as
Markdown, plain text, HTML, a compact agent view with numbered interactive
elements, or a screenshot. It runs as a command-line tool, as a
[Model Context Protocol](https://modelcontextprotocol.io) server, as a
Chrome DevTools Protocol server for Puppeteer, Playwright and chromedp, or
as a Go library.

- **Its own JavaScript engine.** [`panda/js`](js/README.md) compiles source
  to bytecode and interprets it. It supports ES2023+ and modules, and passes
  99.2% of test262 (excluding `intl402` and Temporal).
- **DOM and Web APIs.** HTML parsing, the CSS cascade and selectors, events,
  forms, shadow DOM and custom elements, mutation and intersection observers,
  `fetch`, XHR, WebSocket, workers, IndexedDB, Web Crypto, XPath, the
  Navigation API, cookies and storage.
- **Layout and painting.** An approximate CSS layout engine (block, inline,
  flex, grid, tables, positioning, transforms) gives elements real geometry
  for hit testing and renders screenshots.
- **Built for agents.** The page is a short text view in which every
  interactive element has an `[id]`. Each action reports what happened:
  `navigated to …`, `page changed`, or `no change`.

## Build

panda needs Go 1.27.5 or newer.

```sh
go build -o bin/ ./cmd/...
```

This builds `bin/panda` (CLI), `bin/mcp` (MCP server), `bin/cdp` (CDP
server) and `bin/pjs` (a JavaScript shell).

## Command line

```sh
panda <command> [flags] <url|file|-> [args]
```

| Command | Output |
|---|---|
| `markdown`, `md` | page content as Markdown |
| `text` | page content as plain text |
| `html` | the DOM serialized as HTML, after scripts ran |
| `state` | what an agent sees: content plus interactive `[id]`s |
| `eval` | the value of a JavaScript expression evaluated in the page |
| `screenshot` | a PNG or JPEG of the page |

The page is a URL (`https://` is added when the scheme is missing), a local
HTML file, or `-` for HTML on stdin.

```sh
panda md example.com
panda md -selector main -images https://go.dev/doc/
panda state -wait-for '#results' 'https://duckduckgo.com/html/?q=panda'
panda eval https://example.com 'document.querySelectorAll("a").length'
panda screenshot -full -scale 2 -o go.png https://go.dev
curl -s https://example.com | panda text -
```

Reading commands take their snapshot shortly after `DOMContentLoaded` and
then stop the page's scripts. For pages that render late, use `-until load`,
`-until idle`, `-wait 2s` or `-wait-for SELECTOR`. `-no-js` skips
JavaScript entirely, which is fastest for server-rendered pages. Run
`panda help` for all flags.

## MCP server

`mcp` gives an AI agent a browser through MCP tools. By default it speaks
MCP over stdin and stdout:

```json
{
  "mcpServers": {
    "panda": { "command": "/path/to/bin/mcp" }
  }
}
```

With `--port` it serves streamable HTTP instead, and each client session
gets its own tabs:

```sh
mcp --port 8931
```

```json
{
  "mcpServers": {
    "panda": { "type": "http", "url": "http://127.0.0.1:8931/mcp" }
  }
}
```

Tools: `browser_navigate`, `browser_state`, `browser_click`, `browser_type`,
`browser_select`, `browser_press`, `browser_scroll`, `browser_back`,
`browser_wait`, `browser_markdown`, `browser_search`, `browser_find`,
`browser_eval`, `browser_screenshot`, `browser_tabs`, `browser_switch_tab`
and `browser_close_tab`.

To restrict navigation, use `-allow-domain` and `-block-domain`.
`-no-eval` removes the JavaScript tool.

## CDP server

`cdp` serves the Chrome DevTools Protocol, so existing automation scripts can
drive panda:

```sh
cdp -addr 127.0.0.1:9222
```

```js
// Puppeteer
const browser = await puppeteer.connect({ browserURL: "http://127.0.0.1:9222" });

// Playwright
const browser = await chromium.connectOverCDP("http://127.0.0.1:9222");
```

## Go library

```go
b := browser.New(browser.Options{})
defer b.Close()

s := agent.New(b, agent.Options{})
defer s.Close()

if _, err := s.Navigate(ctx, "https://example.com", false); err != nil {
	log.Fatal(err)
}

state, err := s.State(ctx, agent.StateOptions{})
if err != nil {
	log.Fatal(err)
}
fmt.Println(state) // page content, interactive elements marked [1], [2], …

res, err := s.Click(ctx, 1)
if err != nil {
	log.Fatal(err)
}
fmt.Println(res) // e.g. clicked [1] link "Learn more" -> navigated to …
```

The module path is `panda`. To use it from another module, add a `replace`
directive that points to a checkout.

## Packages

| Package | Contents |
|---|---|
| [`browser`](browser) | pages, DOM, CSS, JavaScript bindings, networking, event loop ([ENGINE.md](browser/ENGINE.md)) |
| [`js`](js) | the JavaScript engine ([README](js/README.md)) |
| [`layout`](layout) | approximate CSS layout: box tree, line boxes, hit testing |
| [`paint`](paint) | renders a laid-out document to an image |
| [`agent`](agent) | the agent API: page state with `[id]`s, actions with outcomes, tabs |
| [`mcp`](mcp) | MCP tools on top of `agent` |
| [`cdp`](cdp) | Chrome DevTools Protocol server |
| [`markdown`](markdown) | page content as Markdown |
| [`ax`](ax) | accessibility tree |
| [`cmd`](cmd) | the `panda`, `mcp`, `cdp` and `pjs` commands, and the `lptest` runner |

## Tests

```sh
go test ./...
```

Two conformance runners need external checkouts:

```sh
go run ./js/test262 -dir /path/to/test262      # ECMAScript conformance
go run ./cmd/lptest -dir /path/to/lightpanda   # Lightpanda's web API tests
```

## Limitations

- Layout is approximate, so screenshots will not match Chrome's pixel for
  pixel.
- No `Intl` (locale formatting is fixed to en-US), no Temporal, and no
  WebAssembly.
- No audio or video decoding.

## License

[MIT](LICENSE)
