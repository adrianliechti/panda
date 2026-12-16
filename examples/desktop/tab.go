package main

import (
	"context"
	"encoding/base64"
	"html"
	"image"
	"log"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"panda/browser"
	"panda/js"
)

// View is the window that shows a Tab. Its methods are called from the
// Tab's goroutines and must not block.
type View interface {
	// ShowFrame shows the rendered viewport; scale is the number of image
	// pixels per CSS pixel.
	ShowFrame(img *image.RGBA, scale float64)
	// ShowLocation updates the address bar, the window title and the
	// toolbar buttons.
	ShowLocation(loc Location)
	// ShowCursor sets the mouse cursor: a CSS cursor name such as
	// "default", "pointer" or "text".
	ShowCursor(cursor string)
}

// Location is what the toolbar shows.
type Location struct {
	URL, Title              string
	CanGoBack, CanGoForward bool
	Loading                 bool
}

// Tab is one panda page shown in a View. The window's input goes through
// its methods, which never block: they queue the work for a goroutine that
// drives the page, and another goroutine paints the page whenever it
// changed.
type Tab struct {
	page *browser.Page
	view View

	tasks   chan func()   // input and navigation, in order
	wake    chan struct{} // pending moves, scrolls or a resize to apply
	repaint chan struct{} // check the page for changes now
	done    chan struct{}
	close   sync.Once

	// Input the window sends faster than the page needs it: only the
	// latest mouse position and size count, scroll deltas add up.
	mu     sync.Mutex
	move   *mouseMove
	scroll *wheel
	resize *viewport
	size   viewport // the page's viewport

	// The tab's own pages, the start page and error pages, are data: URLs.
	// shown maps them to the URL the address bar shows instead: "" for the
	// start page, the URL that failed for an error page.
	shown map[string]string

	seq     atomic.Uint64 // counts input that may change what is painted
	hovered any           // the element under the mouse (input goroutine)
	cursor  string        // the cursor shown (input goroutine)

	locMu sync.Mutex
	loc   Location // the location shown
}

type mouseMove struct {
	x, y    float64
	buttons int
}

type wheel struct{ x, y, dx, dy float64 }

type viewport struct{ width, height, scale float64 }

// NewTab opens a page in b and shows it in view.
func NewTab(b *browser.Browser, view View, width, height, scale float64) *Tab {
	t := &Tab{
		page:    b.NewPage(),
		view:    view,
		tasks:   make(chan func(), 256),
		wake:    make(chan struct{}, 1),
		repaint: make(chan struct{}, 1),
		done:    make(chan struct{}),
		size:    viewport{width, height, scale},
		cursor:  "default",
		shown:   map[string]string{startURL: ""},
	}
	t.page.SetViewport(int(width), int(height))
	t.page.SetDeviceScaleFactor(scale)
	t.page.Subscribe(t.onEvent)
	go t.drive()
	go t.paint()
	return t
}

// Close closes the page.
func (t *Tab) Close() {
	t.close.Do(func() {
		close(t.done)
		t.page.Close()
	})
}

// ---------------------------------------------------------------------------
// Input from the window

// Navigate loads what was typed into the address bar: a URL, a host name
// or words to search for.
func (t *Tab) Navigate(input string) {
	u := resolveInput(input)
	if u == "" {
		return
	}
	t.post(func() { t.page.StartNavigation(u, "", func(string, error) {}) })
}

// Home shows the start page.
func (t *Tab) Home() {
	t.post(func() { t.page.StartNavigation(startURL, "", func(string, error) {}) })
}

// Back and Forward move through the session history.
func (t *Tab) Back()    { t.post(func() { t.page.GoHistory(-1) }) }
func (t *Tab) Forward() { t.post(func() { t.page.GoHistory(1) }) }

// Reload reloads the page, or retries the navigation its error page is for.
func (t *Tab) Reload() {
	t.post(func() {
		t.mu.Lock()
		failed := t.shown[t.page.URL()]
		t.mu.Unlock()
		if failed == "" {
			t.page.Reload(func(string, error) {})
			return
		}
		// Try again in place of the error page.
		t.do(func(c *browser.Context) {
			_, _ = c.CallFunction("function (u) { location.replace(u) }", js.Undefined, js.StringValue(failed))
		})
	})
}

// Resize sets the size of the page area in CSS px and its device scale.
func (t *Tab) Resize(width, height, scale float64) {
	t.mu.Lock()
	t.resize = &viewport{width, height, scale}
	t.mu.Unlock()
	t.signal(t.wake)
}

// MouseMove moves the mouse to (x, y), in CSS px from the top left of the
// page area, with buttons (1 left, 2 right, 4 middle) held down.
func (t *Tab) MouseMove(x, y float64, buttons int) {
	t.mu.Lock()
	t.move = &mouseMove{x, y, buttons}
	t.mu.Unlock()
	t.signal(t.wake)
}

// MouseDown and MouseUp press and release button (0 left, 1 middle, 2
// right) at (x, y). modifiers is a bit field: Alt 1, Ctrl 2, Meta 4,
// Shift 8.
func (t *Tab) MouseDown(x, y float64, button, clicks, modifiers int) {
	t.mouse("mousePressed", browser.MouseInit{X: x, Y: y, Button: button, ClickCount: clicks, Modifiers: modifiers})
}

func (t *Tab) MouseUp(x, y float64, button, clicks, modifiers int) {
	t.mouse("mouseReleased", browser.MouseInit{X: x, Y: y, Button: button, ClickCount: clicks, Modifiers: modifiers})
}

func (t *Tab) mouse(kind string, m browser.MouseInit) {
	t.post(func() {
		t.do(func(c *browser.Context) { c.MouseEvent(kind, m) })
		t.seq.Add(1)
	})
}

// Wheel scrolls by (dx, dy) CSS px at (x, y).
func (t *Tab) Wheel(x, y, dx, dy float64) {
	t.mu.Lock()
	if t.scroll == nil {
		t.scroll = &wheel{}
	}
	t.scroll.x, t.scroll.y = x, y
	t.scroll.dx += dx
	t.scroll.dy += dy
	t.mu.Unlock()
	t.signal(t.wake)
}

// Key presses (down) or releases a key.
func (t *Tab) Key(down bool, k browser.KeyInit) {
	t.post(func() {
		t.do(func(c *browser.Context) {
			if !down {
				c.KeyUp(k)
				return
			}
			c.KeyDown(k)
			// Keys that scroll the page when nothing has the focus.
			switch k.Key {
			case "ArrowDown", "ArrowUp", "PageDown", "PageUp", " ", "Home", "End":
				_, _ = c.CallFunction(scrollKeyJS, js.Undefined, js.StringValue(k.Key), js.Bool(k.Modifiers&8 != 0))
			}
		})
		t.seq.Add(1)
	})
}

// InsertText types text into the focused field, as a paste does.
func (t *Tab) InsertText(text string) {
	t.post(func() {
		t.do(func(c *browser.Context) { c.InsertText(text) })
		t.seq.Add(1)
	})
}

// post queues fn for the input goroutine. It drops fn rather than block the
// window when the page is stuck and the queue full.
func (t *Tab) post(fn func()) {
	select {
	case t.tasks <- fn:
	default:
		log.Print("panda: page busy, input dropped")
	}
}

func (t *Tab) signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// do runs fn on the page's event loop, if the page has a document.
func (t *Tab) do(fn func(c *browser.Context)) {
	_ = t.page.Do(func(c *browser.Context) {
		if c != nil {
			fn(c)
		}
	})
}

// ---------------------------------------------------------------------------
// The input goroutine

func (t *Tab) drive() {
	for {
		select {
		case <-t.done:
			return
		case fn := <-t.tasks:
			t.applyPending()
			fn()
		case <-t.wake:
			t.applyPending()
		}
		t.signal(t.repaint)
	}
}

// applyPending applies the latest size, the scrolling and the latest mouse
// position the window sent.
func (t *Tab) applyPending() {
	t.mu.Lock()
	size, scroll, move := t.resize, t.scroll, t.move
	t.resize, t.scroll, t.move = nil, nil, nil
	if size != nil {
		t.size = *size
	}
	t.mu.Unlock()

	if size != nil {
		t.page.SetViewport(int(size.width), int(size.height))
		t.page.SetDeviceScaleFactor(size.scale)
	}
	if scroll != nil {
		t.do(func(c *browser.Context) {
			_, _ = c.CallFunction(wheelJS, js.Undefined,
				js.Number(scroll.x), js.Number(scroll.y), js.Number(scroll.dx), js.Number(scroll.dy))
		})
		t.seq.Add(1)
	}
	if move != nil {
		t.mouseMoved(move)
	}
}

// mouseMoved dispatches the mouse events of a move and updates the cursor.
func (t *Tab) mouseMoved(m *mouseMove) {
	cursor := t.cursor
	t.do(func(c *browser.Context) {
		n := c.HitTest(m.x, m.y)
		if any(n) != t.hovered {
			// :hover styles may change.
			t.hovered = n
			t.seq.Add(1)
			cursor = "default"
			if n != nil {
				if v, err := c.CallFunction(cursorJS, c.Wrap(n)); err == nil {
					cursor = v.String()
				}
			}
		}
		c.MouseEvent("mouseMoved", browser.MouseInit{X: m.x, Y: m.y, Buttons: m.buttons})
	})
	if cursor != t.cursor {
		t.cursor = cursor
		t.view.ShowCursor(cursor)
	}
}

// onEvent runs on the page's event loop: it must not block or call
// Page.Do.
func (t *Tab) onEvent(ev browser.Event) {
	switch ev := ev.(type) {
	case browser.WindowOpenEvent:
		// One tab only: popups and target=_blank links open here.
		if u := ev.URL; u != "" && u != "about:blank" {
			t.post(func() { t.page.StartNavigation(u, "", func(string, error) {}) })
		}
	case browser.NavigationStartedEvent:
		t.locMu.Lock()
		loc := t.loc
		t.locMu.Unlock()
		loc.Loading = true
		t.showLocation(loc)
	case browser.NavigationFailedEvent:
		if !strings.HasPrefix(ev.URL, "data:") {
			failed, err := ev.URL, ev.Err
			t.post(func() { t.showError(failed, err) })
		}
	}
	t.signal(t.repaint)
}

// showError shows an error page for a navigation that failed. The address
// bar shows the URL that failed, and reloading tries it again.
func (t *Tab) showError(failed string, err error) {
	u := dataURL(strings.NewReplacer("{{url}}", html.EscapeString(failed), "{{error}}", html.EscapeString(err.Error())).Replace(errorPage))
	t.mu.Lock()
	t.shown[u] = failed
	t.mu.Unlock()
	if t.page.URL() == u {
		return // retrying failed the same way
	}
	t.page.StartNavigation(u, "", func(string, error) {})
}

// dataURL returns a data: URL for an HTML page.
func dataURL(page string) string {
	return "data:text/html;charset=utf-8;base64," + base64.StdEncoding.EncodeToString([]byte(page))
}

// ---------------------------------------------------------------------------
// The paint goroutine

// pageState is what decides whether the page needs to be painted again.
type pageState struct {
	loader     string
	mutations  uint64
	scrollX    float64
	scrollY    float64
	size       viewport
	input      uint64
	readyState string
}

// paint renders the page whenever its state changed, checking on every
// input and page event and, for pages that change by themselves, ten
// times a second.
func (t *Tab) paint() {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var painted pageState
	for {
		select {
		case <-t.done:
			return
		case <-t.repaint:
		case <-tick.C:
		}
		st, loc, ok := t.state()
		if !ok {
			continue
		}
		t.showLocation(loc)
		if st == painted {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		img, err := t.page.ScreenshotImage(ctx, browser.ScreenshotOptions{Scale: st.size.scale, ImageTimeout: 5 * time.Second})
		cancel()
		painted = st
		if err != nil {
			continue
		}
		t.view.ShowFrame(img, st.size.scale)
	}
}

// state reads the page's state and its location.
func (t *Tab) state() (st pageState, loc Location, ok bool) {
	urls, current := t.page.HistoryEntries()
	t.do(func(c *browser.Context) {
		ok = true
		navigating, loaded, _ := c.LoadState()
		m := c.LayoutMetrics()
		st = pageState{
			loader:     c.LoaderID(),
			mutations:  c.MutationVersion(),
			scrollX:    m.ScrollX,
			scrollY:    m.ScrollY,
			readyState: c.ReadyState(),
		}
		loc = Location{URL: c.URL().String(), Title: c.Title(), Loading: navigating || !loaded}
	})
	st.input = t.seq.Load()
	loc.CanGoBack = current > 0
	loc.CanGoForward = current < len(urls)-1
	t.mu.Lock()
	st.size = t.size
	if shown, ok := t.shown[loc.URL]; ok {
		loc.URL = shown
	}
	t.mu.Unlock()
	if loc.URL == "about:blank" {
		loc.URL = ""
	}
	return st, loc, ok
}

func (t *Tab) showLocation(loc Location) {
	t.locMu.Lock()
	changed := loc != t.loc
	t.loc = loc
	t.locMu.Unlock()
	if changed {
		t.view.ShowLocation(loc)
	}
}

// ---------------------------------------------------------------------------

// resolveInput turns what was typed into the address bar into a URL: URLs
// stay as they are, host names get a scheme, anything else is searched for.
func resolveInput(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "about:") || strings.HasPrefix(s, "data:") {
		return s
	}
	if !strings.ContainsAny(s, " \t") {
		host, _, _ := strings.Cut(s, "/")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		switch {
		case host == "localhost" || net.ParseIP(strings.Trim(host, "[]")) != nil:
			return "http://" + s
		case strings.Contains(host, ".") && !strings.HasPrefix(host, ".") && !strings.HasSuffix(host, "."):
			return "https://" + s
		}
	}
	return "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(s)
}

// cursorJS returns the cursor to show over an element.
const cursorJS = `function () {
	const cursor = getComputedStyle(this).cursor;
	if (cursor && cursor !== 'auto') return cursor;
	if (this.closest('a[href], area[href]')) return 'pointer';
	if (this.isContentEditable || this.closest('textarea') ||
		(this.localName === 'input' && !/^(button|submit|reset|checkbox|radio|image|range|color|file|hidden)$/.test(this.type))) return 'text';
	return 'default';
}`

// wheelJS dispatches a wheel event at (x, y) and, unless a handler
// cancels it, scrolls the element under the point or the page.
const wheelJS = `function (x, y, dx, dy) {
	const target = document.elementFromPoint(x, y) || document.documentElement;
	const ev = new WheelEvent('wheel', {deltaX: dx, deltaY: dy, clientX: x, clientY: y, bubbles: true, cancelable: true});
	if (!target.dispatchEvent(ev)) return;
	for (let el = target; el && el !== document.body && el !== document.documentElement; el = el.parentElement) {
		const style = getComputedStyle(el);
		if (!/(auto|scroll)/.test(style.overflowX + style.overflowY)) continue;
		const left = el.scrollLeft, top = el.scrollTop;
		el.scrollBy(dx, dy);
		if (el.scrollLeft !== left || el.scrollTop !== top) return;
	}
	window.scrollBy(dx, dy);
}`

// scrollKeyJS scrolls the page for a key when no element has the focus.
const scrollKeyJS = `function (key, shift) {
	const active = document.activeElement;
	if (active && active !== document.body && active !== document.documentElement) return;
	const page = innerHeight * 0.875;
	switch (key) {
	case 'ArrowDown': scrollBy(0, 40); break;
	case 'ArrowUp': scrollBy(0, -40); break;
	case 'PageDown': scrollBy(0, page); break;
	case 'PageUp': scrollBy(0, -page); break;
	case ' ': scrollBy(0, shift ? -page : page); break;
	case 'Home': scrollTo(0, 0); break;
	case 'End': scrollTo(0, document.documentElement.scrollHeight); break;
	}
}`

var startURL = dataURL(startPage)

const startPage = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<title>panda</title>
<style>
  body { margin: 0; font: 16px/1.5 -apple-system, "Helvetica Neue", Helvetica, Arial, sans-serif; color: #1d1d1f; background: #f5f5f7; }
  main { max-width: 560px; margin: 0 auto; padding: 72px 24px; }
  h1 { font-size: 40px; margin: 0 0 4px; }
  p { margin: 0 0 32px; color: #6e6e73; }
  form { display: flex; gap: 8px; margin-bottom: 32px; }
  input { flex: 1; font: inherit; padding: 8px 12px; border: 1px solid #d2d2d7; border-radius: 8px; background: #fff; }
  button { font: inherit; padding: 8px 16px; border: 0; border-radius: 8px; background: #0071e3; color: #fff; }
  ul { list-style: none; margin: 0; padding: 0; }
  li { margin: 0 0 8px; }
  a { color: #0066cc; text-decoration: none; }
</style>
</head>
<body>
<main>
  <h1>panda</h1>
  <p>A browser engine in pure Go, in a native window.</p>
  <form action="https://html.duckduckgo.com/html/">
    <input name="q" placeholder="Search DuckDuckGo">
    <button>Search</button>
  </form>
  <ul>
    <li><a href="https://example.com">example.com</a></li>
    <li><a href="https://go.dev">go.dev</a></li>
    <li><a href="https://news.ycombinator.com">Hacker News</a></li>
    <li><a href="https://en.wikipedia.org/wiki/Giant_panda">Wikipedia: Giant panda</a></li>
  </ul>
</main>
</body>
</html>
`

const errorPage = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<title>Can't open the page</title>
<style>
  body { margin: 0; font: 16px/1.5 -apple-system, "Helvetica Neue", Helvetica, Arial, sans-serif; color: #1d1d1f; }
  main { max-width: 560px; margin: 0 auto; padding: 72px 24px; }
  h1 { font-size: 24px; margin: 0 0 8px; }
  p { margin: 0 0 8px; color: #6e6e73; overflow-wrap: anywhere; }
</style>
</head>
<body>
<main>
  <h1>Can't open the page</h1>
  <p>{{url}}</p>
  <p>{{error}}</p>
</main>
</body>
</html>
`
