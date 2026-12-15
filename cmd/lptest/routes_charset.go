package main

// Fixtures of the character encoding tests (page/script_charset.html,
// page/encoding.html). The served bodies mirror the fixtures Lightpanda's
// test server defines.

import (
	"net/http"
	"path"
	"strings"
)

// serveCharsetRoute serves the script fixtures of the charset tests:
//
//	/scripts/bom-over-header.js   UTF-8 with a BOM, labelled ISO-8859-1
//	/scripts/latin1-header/<n>.js ISO-8859-1 bytes, labelled ISO-8859-1
//	/scripts/latin1/<n>.js        ISO-8859-1 bytes, no charset
//
// where <n> is the file stem, the global the script sets.
func serveCharsetRoute(w http.ResponseWriter, r *http.Request, text func(status int, ct, body string)) bool {
	p := r.URL.Path
	switch {
	case p == "/scripts/bom-over-header.js":
		text(200, "text/javascript; charset=iso-8859-1", "\xEF\xBB\xBFwindow.byBom = 'caf\xC3\xA9';")
		return true
	case strings.HasPrefix(p, "/scripts/latin1-header/") && strings.HasSuffix(p, ".js"):
		text(200, "text/javascript; charset=iso-8859-1", latin1Script(p))
		return true
	case strings.HasPrefix(p, "/scripts/latin1/") && strings.HasSuffix(p, ".js"):
		text(200, "text/javascript", latin1Script(p))
		return true
	}
	return false
}

func latin1Script(p string) string {
	name := strings.TrimSuffix(path.Base(p), ".js")
	return "window['" + name + "'] = 'caf\xE9';"
}

// charsetContentType is the Content-Type of a served file whose name
// carries a charset (*.GB2312.html), or "".
func charsetContentType(file string) string {
	if strings.HasSuffix(file, ".GB2312.html") {
		return "text/html; charset=GB2312"
	}
	return ""
}
