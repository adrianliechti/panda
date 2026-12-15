package main

// Fixtures and per-test options of the CSS tests (style sheet loading).
// The served bodies mirror the fixtures Lightpanda's test server defines.

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// stylesheetTests are the tests registered with external style sheet
// loading enabled (`.load_resources = .{ .stylesheet = true }`); the others
// run with fetching off, which is Lightpanda's default.
var stylesheetTests = map[string]bool{}

func loadCSSTestOptions(root string) {
	re := regexp.MustCompile(`htmlRunner\("([^"]+)",\s*\.\{([^;]*?)\}\s*\)\s*;`)
	_ = filepath.WalkDir(filepath.Join(root, "src"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".zig") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if strings.Contains(m[2], ".stylesheet = true") {
				stylesheetTests[m[1]] = true
			}
		}
		return nil
	})
}

// skipStylesheets reports whether a test runs with style sheet fetching off.
func skipStylesheets(name string) bool { return !stylesheetTests[name] }

const cssImagesSheet = ".ext-bg { background-image: url(rel.png); } .ext-bg-short { background: url('../up.png') no-repeat; }"

// serveCSSRoute serves the style sheet fixtures. It reports whether it
// handled the request.
func serveCSSRoute(w http.ResponseWriter, r *http.Request, text func(status int, ct, body string)) bool {
	switch r.URL.Path {
	case "/styles/visibility.css":
		text(200, "text/css", ".ext-hide { display: none; }")
	case "/styles/visibility2.css":
		text(200, "text/css", ".ext-hide-2 { display: none; }")
	case "/styles/color-scheme.css":
		text(200, "text/css", ".scheme-hide { display: none; }")
	case "/styles/important-cascade.css":
		text(200, "text/css", ".no-js-flex { display: none !important; }")
	case "/styles/images.css", "/styles/copy/images.css":
		text(200, "text/css", cssImagesSheet)
	case "/styles/latin1-header.css":
		text(200, "text/css; charset=iso-8859-1", "/* caf\xe9 */ .by-header { display: none; --name: \"caf\xe9\"; }")
	case "/styles/latin1-at-charset.css":
		text(200, "text/css", "@charset \"windows-1252\"; /* caf\xe9 */ .by-at-charset { display: none; }")
	case "/styles/truncated-utf8.css":
		text(200, "text/css", ".before-truncated { display: none; } \xe2")
	case "/styles/404.css":
		text(404, "text/css", "/* unused */")
	case "/styles/large.css":
		text(200, "text/css", "/*"+strings.Repeat(" ", 5<<19)+"*/ .large-hide { display: none; }")
	case "/styles/oversize.css":
		text(200, "text/css", strings.Repeat(".pad { color: #abcdef; } ", (5<<20)/25))
	case "/defer-marker.js":
		text(200, "text/javascript", "window.__deferRan = true;")
	default:
		return false
	}
	return true
}
