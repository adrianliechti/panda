package browser

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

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
