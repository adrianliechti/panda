package main

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// recorder is a View that remembers what it was shown. It keeps its copy
// of the frames as a window does, from their shifts and damage, and counts
// the frames whose copy differs from the frame.
type recorder struct {
	mu     sync.Mutex
	frame  *image.RGBA // its copy
	frames int
	wrong  int
	moved  int // frames with a shift
	loc    Location
	cursor string
}

func (r *recorder) ShowFrame(f browser.RenderFrame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames++
	b := f.Image.Bounds()
	if r.frame == nil || r.frame.Bounds() != b {
		r.frame = image.NewRGBA(b)
	} else if f.Shift != (image.Point{}) {
		r.moved++
		old := image.NewRGBA(b)
		copy(old.Pix, r.frame.Pix)
		draw.Draw(r.frame, b.Add(f.Shift), old, image.Point{}, draw.Src)
	}
	for _, d := range f.Damage {
		draw.Draw(r.frame, d, f.Image, d.Min, draw.Src)
	}
	if !bytes.Equal(r.frame.Pix, f.Image.Pix) {
		r.wrong++
	}
}

func (r *recorder) ShowLocation(loc Location) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loc = loc
}

func (r *recorder) ShowCursor(cursor string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cursor = cursor
}

// waitFor waits until cond holds for what r was shown.
func (r *recorder) waitFor(t *testing.T, what string, cond func(r *recorder) bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		ok := cond(r)
		r.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t.Fatalf("timed out waiting for %s; location %+v, cursor %q, %d frames", what, r.loc, r.cursor, r.frames)
}

// checkCopy checks that the frames' shifts and damage gave a copy of each.
func (r *recorder) checkCopy(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wrong > 0 {
		t.Errorf("%d of %d frames differ from the copy their shifts and damage give", r.wrong, r.frames)
	}
}

func (r *recorder) waitLocation(t *testing.T, url, title string) {
	t.Helper()
	r.waitFor(t, fmt.Sprintf("location %q %q", url, title), func(r *recorder) bool {
		return r.loc.URL == url && r.loc.Title == title && !r.loc.Loading
	})
}

// eval evaluates a JavaScript expression in the tab's page.
func eval(t *testing.T, tab *Tab, src string) string {
	t.Helper()
	var s string
	tab.do(func(c *browser.Context) {
		v, err := c.Evaluate(src)
		if err != nil {
			t.Errorf("eval %s: %v", src, err)
		}
		s = v.String()
	})
	return s
}

// settle waits until the tab has no input queued and the page no
// navigation pending.
func settle(t *testing.T, tab *Tab) {
	t.Helper()
	quiet := 0
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var navigating bool
		tab.do(func(c *browser.Context) { navigating, _, _ = c.LoadState() })
		if navigating || len(tab.tasks) > 0 {
			quiet = 0
		} else if quiet++; quiet == 5 {
			return
		}
	}
	t.Fatal("the tab did not settle")
}

func waitEval(t *testing.T, tab *Tab, src, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if eval(t, tab, src) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s = %q, want %q", src, eval(t, tab, src), want)
}

const testPage = `<!doctype html>
<title>Test</title>
<style>
  body { margin: 0; font: 16px sans-serif; }
  a, input { display: block; box-sizing: border-box; width: 200px; height: 40px; margin: 0; }
  .tall { height: 3000px; }
</style>
<a href="/next">next</a>
<input id="field">
<div class="tall"></div>
`

func TestTab(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, testPage)
	})
	mux.HandleFunc("/next", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Next</title><p>next page`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := srv.URL + "/"

	b := browser.New(browser.Options{})
	defer b.Close()
	view := &recorder{}
	tab := NewTab(b, view, 800, 600, 1)
	defer tab.Close()

	tab.Navigate(home)
	view.waitLocation(t, home, "Test")
	view.waitFor(t, "a frame of the viewport", func(r *recorder) bool {
		return r.frame != nil && r.frame.Bounds().Dx() == 800 && r.frame.Bounds().Dy() == 600
	})

	t.Run("cursor", func(t *testing.T) {
		tab.MouseMove(100, 20, 0) // the link
		view.waitFor(t, "the pointer cursor", func(r *recorder) bool { return r.cursor == "pointer" })
		tab.MouseMove(100, 60, 0) // the input
		view.waitFor(t, "the text cursor", func(r *recorder) bool { return r.cursor == "text" })
		tab.MouseMove(400, 300, 0)
		view.waitFor(t, "the default cursor", func(r *recorder) bool { return r.cursor == "default" })
	})

	t.Run("type", func(t *testing.T) {
		tab.MouseDown(100, 60, 0, 1, 0)
		tab.MouseUp(100, 60, 0, 1, 0)
		for _, k := range []struct {
			code  int
			chars string
			flags uint64
		}{{4, "h", 0}, {34, "I", macShift}, {51, "\x7f", 0}, {34, "i", 0}, {49, " ", 0}} {
			key, ok := macKey(k.code, k.chars, k.flags)
			if !ok {
				t.Fatalf("macKey(%d, %q) not ok", k.code, k.chars)
			}
			tab.Key(true, key)
			tab.Key(false, key)
		}
		tab.InsertText("there")
		waitEval(t, tab, `document.getElementById("field").value`, "hi there")
	})

	t.Run("scroll", func(t *testing.T) {
		view.mu.Lock()
		frames := view.frames
		view.mu.Unlock()
		tab.MouseDown(400, 300, 0, 1, 0) // blur the input, so keys scroll
		tab.MouseUp(400, 300, 0, 1, 0)
		tab.Wheel(400, 300, 0, 200)
		tab.Wheel(400, 300, 0, 300)
		waitEval(t, tab, "scrollY", "500")
		key, _ := macKey(125, "\uf701", 0) // arrow down
		tab.Key(true, key)
		waitEval(t, tab, "scrollY", "540")
		key, _ = macKey(115, "\uf729", 0) // home
		tab.Key(true, key)
		waitEval(t, tab, "scrollY", "0")
		view.waitFor(t, "frames of the scrolled page", func(r *recorder) bool { return r.frames > frames })
		// a scroll by less than the viewport moves the pixels (a long one
		// may be painted in full)
		view.mu.Lock()
		moved := view.moved
		view.mu.Unlock()
		tab.Wheel(400, 300, 0, 30)
		waitEval(t, tab, "scrollY", "30")
		view.waitFor(t, "a frame that moved the pixels", func(r *recorder) bool { return r.moved > moved })
		tab.Key(true, key) // home
		waitEval(t, tab, "scrollY", "0")
		view.checkCopy(t)
	})

	t.Run("fractional scrolling", func(t *testing.T) {
		tab.Resize(800, 600, 1.5)
		waitEval(t, tab, "devicePixelRatio", "1.5")
		for range 3 {
			tab.Wheel(400, 300, 0, 10.4)
		}
		// 31.2 CSS px: 46.8 device px, scrolled by 47; the rest, -0.2, is kept
		waitEval(t, tab, "String(Math.round(scrollY * 1.5 * 1000) / 1000)", "47")
		tab.Wheel(400, 300, 0, -31.2)
		waitEval(t, tab, "String(Math.round(scrollY * 1000) / 1000)", "0")
		tab.Resize(800, 600, 1)
		waitEval(t, tab, "devicePixelRatio", "1")
		view.checkCopy(t)
	})

	t.Run("links and history", func(t *testing.T) {
		tab.MouseDown(100, 20, 0, 1, 0)
		tab.MouseUp(100, 20, 0, 1, 0)
		view.waitLocation(t, srv.URL+"/next", "Next")
		view.waitFor(t, "back enabled", func(r *recorder) bool { return r.loc.CanGoBack && !r.loc.CanGoForward })
		tab.Back()
		view.waitLocation(t, home, "Test")
		view.waitFor(t, "forward enabled", func(r *recorder) bool { return r.loc.CanGoForward })
		tab.Forward()
		view.waitLocation(t, srv.URL+"/next", "Next")
	})

	t.Run("error page", func(t *testing.T) {
		bad := "http://127.0.0.1:1/"
		tab.Navigate(bad)
		view.waitLocation(t, bad, "Can't open the page")
		tab.Reload()
		settle(t, tab)
		view.waitLocation(t, bad, "Can't open the page")
		tab.Back()
		view.waitLocation(t, srv.URL+"/next", "Next")
	})

	t.Run("resize", func(t *testing.T) {
		tab.Resize(640, 480, 2)
		view.waitFor(t, "a frame of the new size", func(r *recorder) bool {
			return r.frame.Bounds().Dx() == 1280 && r.frame.Bounds().Dy() == 960
		})
		waitEval(t, tab, "innerWidth + 'x' + innerHeight + '@' + devicePixelRatio", "640x480@2")
	})

	t.Run("start page", func(t *testing.T) {
		tab.Home()
		view.waitLocation(t, "", "scout")
	})
	view.checkCopy(t)
}

func TestResolveInput(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"  go.dev ":              "https://go.dev",
		"go.dev/doc":             "https://go.dev/doc",
		"https://example.com":    "https://example.com",
		"file:///tmp/a.html":     "file:///tmp/a.html",
		"about:blank":            "about:blank",
		"localhost:8080/x":       "http://localhost:8080/x",
		"127.0.0.1:3000":         "http://127.0.0.1:3000",
		"[::1]:3000":             "http://[::1]:3000",
		"giant panda":            "https://html.duckduckgo.com/html/?q=giant+panda",
		"scout":                  "https://html.duckduckgo.com/html/?q=scout",
		"what is go.dev":         "https://html.duckduckgo.com/html/?q=what+is+go.dev",
		"example.com/a b":        "https://html.duckduckgo.com/html/?q=example.com%2Fa+b",
		"version 1.2":            "https://html.duckduckgo.com/html/?q=version+1.2",
		"news.ycombinator.com/x": "https://news.ycombinator.com/x",
	} {
		if got := resolveInput(in); got != want {
			t.Errorf("resolveInput(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMacKey(t *testing.T) {
	for _, tc := range []struct {
		code  int
		chars string
		flags uint64
		want  browser.KeyInit
		ok    bool
	}{
		{0, "a", 0, browser.KeyInit{Key: "a", Code: "KeyA", KeyCode: 'A', Text: "a"}, true},
		{0, "A", macShift, browser.KeyInit{Key: "A", Code: "KeyA", KeyCode: 'A', Text: "A", Modifiers: 8}, true},
		{18, "!", macShift, browser.KeyInit{Key: "!", Code: "Digit1", KeyCode: '1', Text: "!", Modifiers: 8}, true},
		{0, "a", macCommand, browser.KeyInit{Key: "a", Code: "KeyA", KeyCode: 'A', Text: "a", Modifiers: 4}, true},
		{36, "\r", 0, browser.KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"}, true},
		{51, "\x7f", macOption, browser.KeyInit{Key: "Backspace", Code: "Backspace", KeyCode: 8, Modifiers: 1}, true},
		{123, "\uf702", macControl, browser.KeyInit{Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37, Modifiers: 2}, true},
		{14, "é", 0, browser.KeyInit{Key: "é", Code: "KeyE", KeyCode: 'E', Text: "é"}, true},
		{14, "", macOption, browser.KeyInit{}, false},            // a dead key
		{122, "\uf704", 0, browser.KeyInit{}, false},             // F1
		{10, "§", 0, browser.KeyInit{Key: "§", Text: "§"}, true}, // no code known
	} {
		got, ok := macKey(tc.code, tc.chars, tc.flags)
		if got != tc.want || ok != tc.ok {
			t.Errorf("macKey(%d, %q, %#x) = %+v, %v; want %+v, %v", tc.code, tc.chars, tc.flags, got, ok, tc.want, tc.ok)
		}
	}
}

func TestWinKey(t *testing.T) {
	if k := winNamedKeys[0x0d]; k.Key != "Enter" || k.Code != "Enter" || k.Text != "\r" {
		t.Errorf("VK_RETURN = %+v", k)
	}
	if k := winNamedKeys[0x25]; k.Key != "ArrowLeft" || k.KeyCode != 0x25 {
		t.Errorf("VK_LEFT = %+v", k)
	}
	if len(winNamedKeys) != len(macNamedKeys)-1 { // no NumpadEnter
		t.Errorf("%d named keys, want %d", len(winNamedKeys), len(macNamedKeys)-1)
	}
	for _, tc := range []struct {
		got, want browser.KeyInit
	}{
		{winCharKey('A', "a", 0), browser.KeyInit{Key: "a", Text: "a", Code: "KeyA", KeyCode: 'A'}},
		{winCharKey('A', "A", 8), browser.KeyInit{Key: "A", Text: "A", Code: "KeyA", KeyCode: 'A', Modifiers: 8}},
		{winCharKey('1', "!", 8), browser.KeyInit{Key: "!", Text: "!", Code: "Digit1", KeyCode: '1', Modifiers: 8}},
		{winCharKey(0xbe, ".", 0), browser.KeyInit{Key: ".", Text: ".", Code: "Period", KeyCode: 0xbe}},
		{winCharKey('Q', "@", 3), browser.KeyInit{Key: "@", Text: "@", Code: "KeyQ", KeyCode: 'Q'}}, // AltGr+Q
	} {
		if tc.got != tc.want {
			t.Errorf("got %+v, want %+v", tc.got, tc.want)
		}
	}
	for _, tc := range []struct {
		vk, mods int
		want     browser.KeyInit
		ok       bool
	}{
		{'C', 2, browser.KeyInit{Key: "c", Code: "KeyC", KeyCode: 'C', Modifiers: 2}, true},
		{'C', 10, browser.KeyInit{Key: "C", Code: "KeyC", KeyCode: 'C', Modifiers: 10}, true},
		{'5', 2, browser.KeyInit{Key: "5", Code: "Digit5", KeyCode: '5', Modifiers: 2}, true},
		{0x70, 2, browser.KeyInit{}, false}, // F1
	} {
		if got, ok := winShortcutKey(tc.vk, tc.mods); got != tc.want || ok != tc.ok {
			t.Errorf("winShortcutKey(%#x, %d) = %+v, %v; want %+v, %v", tc.vk, tc.mods, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 7, 5))
	for y := 0; y < 5; y++ {
		for x := 0; x < 7; x++ {
			img.Pix[img.PixOffset(x, y)] = uint8(x)
			img.Pix[img.PixOffset(x, y)+1] = 0x80
			img.Pix[img.PixOffset(x, y)+2] = uint8(y)
			img.Pix[img.PixOffset(x, y)+3] = 0xff
		}
	}
	pix := make([]byte, 7*5*4)
	copyBGRX(pix, 7*4, img, image.Rect(0, 0, 7, 5))
	at := func(x, y int) (r, g, b byte) {
		i := y*7*4 + 4*x
		return pix[i+2], pix[i+1], pix[i]
	}
	if r, g, b := at(3, 2); r != 3 || g != 0x80 || b != 2 {
		t.Fatalf("BGRX pixel 3,2: %d %d %d", r, g, b)
	}
	for _, d := range []image.Point{{0, -2}, {0, 3}, {2, 0}, {-3, 0}, {2, -1}, {-1, 2}} {
		copyBGRX(pix, 7*4, img, img.Bounds())
		shiftPixels(pix, 7*4, 7, 5, d)
		for y := 0; y < 5; y++ {
			for x := 0; x < 7; x++ {
				sx, sy := x-d.X, y-d.Y
				if sx < 0 || sx >= 7 || sy < 0 || sy >= 5 {
					continue
				}
				if r, _, b := at(x, y); r != uint8(sx) || b != uint8(sy) {
					t.Fatalf("shift %v: pixel %d,%d is %d,%d", d, x, y, r, b)
				}
			}
		}
	}
}

func TestWholePixels(t *testing.T) {
	var rest float64
	sum := 0.0
	for range 10 {
		d := wholePixels(1.3, 1.5, &rest)
		if v := d * 1.5; v != float64(int(v)) {
			t.Fatalf("%v device px", v)
		}
		sum += d
	}
	if got := sum + rest; got < 12.999 || got > 13.001 {
		t.Errorf("scrolled %v + %v, want 13", sum, rest)
	}
}
