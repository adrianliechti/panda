package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestScriptsDisabledAndFreeze(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/busy":
			// A script that keeps the event loop busy: 300ms tasks, forever.
			w.Write([]byte(`<p id=p>content</p><script>
				setInterval(() => { const t = Date.now(); while (Date.now() - t < 300) {} }, 1);
			</script>`))
		default:
			w.Write([]byte(`<p id=p>static</p><img src="/i.png"><script>document.getElementById('p').textContent = 'js ran'</script>`))
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Disabled before navigating: the script does not run, load still fires
	// (the image's internal task must not be blocked).
	p := b.NewPage()
	p.SetScriptsEnabled(false)
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	var text string
	p.Do(func(c *Context) { text = c.Document().LastChild.LastChild.FirstChild.FirstChild.Data })
	if text != "static" {
		t.Errorf("with scripts disabled, text = %q, want static", text)
	}

	// Frozen while a script hogs the loop: Do returns promptly.
	p2 := b.NewPage()
	if err := p2.Navigate(ctx, srv.URL+"/busy"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the interval start
	p2.Freeze()
	start := time.Now()
	p2.Do(func(c *Context) {})
	if d := time.Since(start); d > 150*time.Millisecond {
		t.Errorf("Do after Freeze waited %v", d)
	}
	time.Sleep(50 * time.Millisecond)
	start = time.Now()
	p2.Do(func(c *Context) {})
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Errorf("second Do after Freeze waited %v: timers still run", d)
	}
}
