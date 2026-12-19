package main

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestPageURLFileAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local page.html")
	if err := os.WriteFile(path, []byte("<p>local</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	for _, tc := range []struct {
		arg, want  string
		allowFiles bool
	}{
		{path, local, true},
		{local, local, true},
		{"example.com", "https://example.com", false},
		{"https://example.com/", "https://example.com/", false},
		{"data:text/html,hello", "data:text/html,hello", false},
		{"-", "-", false},
	} {
		got, allowFiles, err := pageURL(tc.arg)
		if err != nil || got != tc.want || allowFiles != tc.allowFiles {
			t.Errorf("pageURL(%q) = %q, %t, %v, want %q, %t, nil", tc.arg, got, allowFiles, err, tc.want, tc.allowFiles)
		}
	}
}
