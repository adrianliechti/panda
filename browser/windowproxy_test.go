package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A same-origin WindowProxy forwards symbol keys and the prototype to the
// frame's Window (Object.prototype.toString used to recurse forever).
func TestWindowProxySymbols(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/f" {
			fmt.Fprint(w, `<p>in frame</p>`)
			return
		}
		fmt.Fprint(w, `<iframe id=fr src="/f"></iframe>`)
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	const w = `document.getElementById('fr').contentWindow`
	cases := map[string]string{
		w + ` === window.frames[0]`:                                       "true",
		`Object.prototype.toString.call(` + w + `)`:                       "[object Window]",
		`String(` + w + `[Symbol.toStringTag])`:                           "Window",
		`typeof ` + w + `[Symbol.iterator]`:                               "undefined",
		`Object.getPrototypeOf(` + w + `) === ` + w + `.Window.prototype`: "true",
		`Object.keys(` + w + `).includes('document')`:                     "true",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}
