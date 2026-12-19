package browser

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestModuleGraphReusesConnections(t *testing.T) {
	const modules = 48
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<script type=module>")
			for i := range modules {
				fmt.Fprintf(w, "import './%d.js';\n", i)
			}
			fmt.Fprint(w, "</script>")
			return
		}
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, "document.title += 'x'")
	}))
	var connections atomic.Int32
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	_, p := newTestPage(t)
	if err := p.Navigate(t.Context(), srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if got := p.Title(); got != strings.Repeat("x", modules) {
		t.Fatalf("modules did not all run: title = %q", got)
	}
	if n := connections.Load(); n > 6 {
		t.Errorf("opened %d connections to one HTTP/1.1 server, want at most 6", n)
	}
}

func TestFileURLsDisabledByDefault(t *testing.T) {
	_, p := newTestPage(t)
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "disabled.html"))}
	if err := p.Navigate(t.Context(), u.String()); err == nil || err.Error() != "file URLs are disabled" {
		t.Fatalf("navigate: %v", err)
	}
	if _, err := p.doRequest(t.Context(), resourceRequest{url: u, typ: "Fetch"}); err == nil || err.Error() != "file URLs are disabled" {
		t.Fatalf("fetch: %v", err)
	}
}

func TestAllowFileURLs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local page.html")
	if err := os.WriteFile(path, []byte(`<!doctype html><title>local</title><script src="app.js"></script>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte(`document.title += " script"`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{AllowFileURLs: true})
	defer b.Close()
	p := b.NewPage()
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if err := p.Navigate(t.Context(), u.String()); err != nil {
		t.Fatal(err)
	}
	if got := p.Title(); got != "local script" {
		t.Fatalf("title = %q, want local script", got)
	}
}
