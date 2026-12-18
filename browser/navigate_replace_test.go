package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// selfReplacingServer serves documents that navigate away while they load,
// as Google's search challenge does (location.replace, then a redirect to
// the captcha page).
func selfReplacingServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/parse": // while the parser runs
			w.Write([]byte(`<!doctype html><title>A</title><script>location.replace('/b')</script><p>never loads`))
		case "/microtask": // from a promise job before the load event
			w.Write([]byte(`<!doctype html><title>A</title><script>Promise.resolve().then(() => location.replace('/redirect'))</script>`))
		case "/twice": // a chain of them
			w.Write([]byte(`<!doctype html><title>A</title><script>location.replace('/parse')</script>`))
		case "/redirect":
			http.Redirect(w, r, "/b", http.StatusFound)
		case "/b":
			w.Write([]byte(`<!doctype html><title>B</title><p>landed`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestNavigateFollowsReplacedDocument checks that Navigate waits for the
// document that replaced the one it loaded when that document navigated
// away before its load event (it never loads), instead of hanging.
func TestNavigateFollowsReplacedDocument(t *testing.T) {
	srv := selfReplacingServer(t)
	for _, path := range []string{"/parse", "/microtask", "/twice"} {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		start := time.Now()
		err := p.Navigate(ctx, srv.URL+path)
		cancel()
		if err != nil {
			t.Errorf("%s: Navigate: %v (after %v)", path, err, time.Since(start).Round(time.Millisecond))
			continue
		}
		if got := eval(t, p, `document.title + ' ' + location.pathname + ' ' + document.readyState`); got != "B /b complete" {
			t.Errorf("%s: landed on %q", path, got)
		}
	}
}
