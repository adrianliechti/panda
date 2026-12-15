package main

// Fixtures and per-test options of the image loading tests. The bodies are
// generated to match what the tests expect of each route.

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"sync"
)

// imageTests run with image fetching on (LoadImages); the others run with
// it off, which is Lightpanda's default.
var imageTests = map[string]bool{"element/html/image_fetch.html": true}

func loadImages(name string) bool { return imageTests[strings.TrimPrefix(name, "/")] }

var imageBodies = struct {
	sync.Once
	ok, small, photo []byte
}{}

func encodeImage(w, h int, jpg bool) []byte {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 251)
	}
	img.Set(0, 0, color.Gray{Y: 7})
	var buf bytes.Buffer
	if jpg {
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 50})
	} else {
		_ = png.Encode(&buf, img)
	}
	return buf.Bytes()
}

// serveImageRoute serves /images/*. It reports whether it handled the
// request.
func serveImageRoute(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/images/") {
		return false
	}
	imageBodies.Do(func() {
		imageBodies.ok = encodeImage(1000, 750, false)
		imageBodies.small = encodeImage(320, 240, false)
		imageBodies.photo = encodeImage(1000, 750, true)
	})
	body := func(status int, ct string, b []byte) {
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}
	switch r.URL.Path {
	case "/images/ok.png":
		body(200, "image/png", imageBodies.ok)
	case "/images/small.png":
		body(200, "image/png", imageBodies.small)
	case "/images/photo.jpg":
		body(200, "image/jpeg", imageBodies.photo)
	case "/images/chunked.png":
		// No Content-Length: the body goes out chunked.
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte(`<rect width="10" height="10"/></svg>`))
	case "/images/redirect.png":
		http.Redirect(w, r, "/images/ok.png", http.StatusFound)
	case "/images/500.png":
		body(500, "text/plain", []byte("server error"))
	default:
		body(404, "text/plain", []byte("not found"))
	}
	return true
}
