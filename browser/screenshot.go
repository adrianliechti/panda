package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"panda/layout"
	"panda/paint"
)

// Screenshots: the layout painted by panda/paint. Images the page shows
// (img, backgrounds, list markers, inline and external SVG) are fetched
// when a screenshot needs them, decoded and kept per document.

// ScreenshotOptions say what to capture.
type ScreenshotOptions struct {
	// Format is "png" (default) or "jpeg"; Quality is the JPEG quality.
	Format  string
	Quality int
	// Clip is the area to capture in CSS px, in document coordinates
	// (nil: the viewport).
	Clip *Rect
	// FullPage captures the whole document (when Clip is nil).
	FullPage bool
	// Selector captures the bounding box of the first matching element;
	// Element captures that element's.
	Selector string
	Element  *html.Node
	// MaxHeight caps the height of a FullPage capture in CSS px (0: no
	// cap but the painter's pixel limit).
	MaxHeight float64
	// Scale is the device scale factor (0: the page's, see
	// SetDeviceScaleFactor).
	Scale float64
	// ImageTimeout bounds fetching images (default 5s).
	ImageTimeout time.Duration
}

// Rect is a rectangle in CSS px.
type Rect struct{ X, Y, Width, Height float64 }

var shotDebug = os.Getenv("PANDA_SHOTDEBUG") != ""

// errNoElement is returned when Selector matches nothing.
var errNoElement = errors.New("screenshot: no element matches the selector")

// Screenshot renders the page as PNG or JPEG.
func (p *Page) Screenshot(ctx context.Context, o ScreenshotOptions) ([]byte, error) {
	img, err := p.ScreenshotImage(ctx, o)
	if err != nil {
		return nil, err
	}
	return paint.EncodeBytes(img, o.Format, o.Quality)
}

// ScreenshotImage renders the page into an image.
func (p *Page) ScreenshotImage(ctx context.Context, o ScreenshotOptions) (*image.RGBA, error) {
	// 1. lay out and list the images to fetch
	var urls []string
	var base *url.URL
	err := p.Do(func(c *Context) {
		if c == nil {
			return
		}
		urls = c.paintImageURLs()
		base = c.url
	})
	if err != nil {
		return nil, err
	}
	// 2. fetch them (off the event loop)
	fetched := p.fetchImages(ctx, urls, base, o.ImageTimeout)
	// 3. paint
	var img *image.RGBA
	var perr error
	err = p.Do(func(c *Context) {
		if c == nil {
			perr = errors.New("screenshot: no document")
			return
		}
		img, perr = c.screenshot(o, fetched)
	})
	if err != nil {
		return nil, err
	}
	return img, perr
}

// SetDeviceScaleFactor sets the device pixel ratio of screenshots (and
// window.devicePixelRatio); 0 restores the default.
func (p *Page) SetDeviceScaleFactor(f float64) {
	_ = p.Do(func(*Context) { p.deviceScale = f })
}

// DeviceScaleFactor returns the device scale factor set (0: default).
func (p *Page) DeviceScaleFactor() float64 {
	var f float64
	_ = p.Do(func(*Context) { f = p.deviceScale })
	return f
}

// screenshot paints the document on the event loop.
func (c *Context) screenshot(o ScreenshotOptions, fetched map[string]image.Image) (*image.RGBA, error) {
	ly := c.lyState()
	if ly.images == nil {
		ly.images = map[string]image.Image{}
	}
	changed := false
	for u, im := range fetched {
		if _, ok := ly.images[u]; !ok {
			ly.images[u] = im
			changed = true
		}
	}
	if changed {
		c.layoutChanged() // natural sizes of images not loaded before
	}
	tree := c.layoutTree()
	if tree == nil {
		return nil, errors.New("screenshot: no document")
	}
	sx, sy := c.windowScroll()
	opt := paint.Options{ScrollX: sx, ScrollY: sy, Scale: o.Scale}
	if opt.Scale <= 0 {
		opt.Scale = c.page.deviceScale
	}
	switch {
	case o.Selector != "" || o.Element != nil:
		n := o.Element
		if n == nil {
			var err error
			if n, err = c.QuerySelector(c.doc, o.Selector); err != nil {
				return nil, err
			}
		}
		if n == nil {
			return nil, errNoElement
		}
		if !c.isConnected(n) {
			return nil, errors.New("screenshot: the element is not in the document")
		}
		c.ScrollIntoView(n)
		sx, sy = c.windowScroll()
		opt.ScrollX, opt.ScrollY = sx, sy
		tree = c.layoutTree()
		r := c.box(n)
		if r.w <= 0 || r.h <= 0 {
			return nil, errors.New("screenshot: the element has no visible box")
		}
		opt.Clip = layout.Rect{X: r.x + sx, Y: r.y + sy, W: r.w, H: r.h}
	case o.Clip != nil && o.Clip.Width > 0 && o.Clip.Height > 0:
		opt.Clip = layout.Rect{X: o.Clip.X, Y: o.Clip.Y, W: o.Clip.Width, H: o.Clip.Height}
	case o.FullPage:
		opt.FullPage = true
		vw, vh := c.viewport()
		opt.Clip = layout.Rect{W: max(vw, tree.Width), H: max(vh, tree.Height)}
		if o.MaxHeight > 0 && opt.Clip.H > o.MaxHeight {
			opt.Clip.H = o.MaxHeight
		}
		opt.ScrollX, opt.ScrollY = 0, 0
	}
	opt.Image = func(n *html.Node) image.Image { return c.paintImage(n) }
	opt.URLImage = func(u string) image.Image { return ly.images[u] }
	opt.Checked = c.isChecked
	return paint.Paint(tree, opt), nil
}

// paintImageURLs lists the images the rendered document shows.
func (c *Context) paintImageURLs() []string {
	tree := c.layoutTree()
	if tree == nil || tree.Root == nil {
		return nil
	}
	ly := c.lyState()
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		if _, ok := ly.images[u]; ok {
			return
		}
		out = append(out, u)
	}
	tree.Root.Walk(func(b *layout.Box) bool {
		st := b.Style
		if st == nil {
			return true
		}
		if st.Display == layout.DisplayNone {
			return false
		}
		for _, l := range st.BgLayers {
			add(l.URL)
		}
		if st.ListStyleImage != "" && b.Marker != nil {
			add(st.ListStyleImage)
		}
		if b.Node != nil && b.Pseudo == "" && b.IsReplaced() {
			add(c.replacedURL(b.Node))
			if shotDebug {
				fmt.Fprintf(os.Stderr, "shot: replaced %s %q %v\n", b.Node.Data, c.replacedURL(b.Node), b.BorderBox())
			}
		}
		return true
	})
	return out
}

// replacedURL returns the URL of the image a replaced element shows.
func (c *Context) replacedURL(n *html.Node) string {
	if n.Namespace != "" {
		return ""
	}
	switch n.Data {
	case "img":
		if is := c.hstate().img[n]; is != nil && is.url != "" {
			return is.url
		}
		if src := attr(n, "src"); src != "" {
			if u := c.parseURLW(src); u != nil {
				return u.String()
			}
		}
	case "video":
		if p := attr(n, "poster"); p != "" {
			if u := c.parseURLW(p); u != nil {
				return u.String()
			}
		}
	case "input":
		if strings.EqualFold(attr(n, "type"), "image") {
			if u := c.parseURLW(attr(n, "src")); u != nil {
				return u.String()
			}
		}
	case "object", "embed":
		k := "data"
		if n.Data == "embed" {
			k = "src"
		}
		if v := attr(n, k); v != "" {
			if u := c.parseURLW(v); u != nil {
				return u.String()
			}
		}
	}
	return ""
}

// paintImage returns the content of a replaced element.
func (c *Context) paintImage(n *html.Node) image.Image {
	if n.Namespace == "svg" && n.Data == "svg" {
		return c.inlineSVG(n)
	}
	if u := c.replacedURL(n); u != "" {
		if im := c.lyState().images[u]; im != nil {
			return im
		}
	}
	return nil
}

// fetchImages downloads and decodes images concurrently.
func (p *Page) fetchImages(ctx context.Context, urls []string, base *url.URL, timeout time.Duration) map[string]image.Image {
	if len(urls) == 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	go func() {
		select {
		case <-p.closed:
			cancel()
		case <-ctx.Done():
		}
	}()
	if len(urls) > 300 {
		urls = urls[:300]
	}
	var mu sync.Mutex
	out := map[string]image.Image{}
	sem := make(chan struct{}, 12)
	var wg sync.WaitGroup
	referrer := ""
	if base != nil {
		referrer = base.String()
	}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "data" && u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "file" && u.Scheme != "blob" {
			continue
		}
		wg.Add(1)
		go func(raw string, u *url.URL) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			// no AVIF: panda decodes PNG, JPEG, GIF, WebP, BMP and SVG
			res, err := p.doRequest(ctx, resourceRequest{url: u, typ: "Image", referrer: referrer,
				headers: http.Header{"Accept": {"image/webp,image/png,image/jpeg,image/gif,image/svg+xml,image/*;q=0.5"}}})
			if err != nil || res.status == 0 || res.status >= 400 || len(res.body) == 0 {
				if shotDebug {
					st := 0
					if res != nil {
						st = res.status
					}
					fmt.Fprintf(os.Stderr, "shot: fetch %s: %v %d\n", raw, err, st)
				}
				return
			}
			im := decodeImage(res.body, res.headers.Get("Content-Type"))
			if shotDebug {
				fmt.Fprintf(os.Stderr, "shot: %s %s %d bytes -> %v\n", raw, res.headers.Get("Content-Type"), len(res.body), im != nil)
			}
			if im == nil {
				return
			}
			mu.Lock()
			out[raw] = im
			mu.Unlock()
		}(raw, u)
	}
	wg.Wait()
	return out
}

// decodeImage decodes a raster image or renders an SVG document.
func decodeImage(b []byte, contentType string) image.Image {
	if strings.Contains(contentType, "svg") || looksLikeSVG(b) {
		return renderSVGDocument(b)
	}
	if len(b) > 64<<20 {
		return nil
	}
	if cfg, err := paint.DecodeConfig(b); err != nil || cfg.Width*cfg.Height > 50_000_000 {
		return nil
	}
	im, err := paint.Decode(b)
	if err != nil {
		return nil
	}
	return im
}

func looksLikeSVG(b []byte) bool {
	head := b
	if len(head) > 512 {
		head = head[:512]
	}
	head = bytes.TrimSpace(head)
	return bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml")) && bytes.Contains(head, []byte("<svg"))
}

// inlineSVG returns an inline <svg> element as a renderable image, with
// its elements' presentation properties from the cascade.
func (c *Context) inlineSVG(n *html.Node) image.Image {
	b := c.lyBox(n)
	if b == nil {
		return nil
	}
	cb := b.ContentBox()
	if cb.W <= 0 || cb.H <= 0 {
		return nil
	}
	return &paint.SVG{Root: n, W: cb.W, H: cb.H,
		Prop: func(e *html.Node, name string) string {
			if e.Type != html.ElementNode || !c.isConnected(e) {
				return ""
			}
			spec, _, inherit := c.cssSpecified(c.cssStyleOf(e, ""), name)
			if inherit {
				return ""
			}
			return spec
		},
		Color: func(e *html.Node) color.NRGBA {
			if e.Type != html.ElementNode || !c.isConnected(e) {
				return color.NRGBA{A: 255}
			}
			return lyColor(c.cssGet(c.cssStyleOf(e, ""), "color"))
		},
	}
}

// renderSVGDocument parses an SVG image.
func renderSVGDocument(b []byte) image.Image {
	if len(b) > 8<<20 {
		return nil
	}
	if s := paint.ParseSVG(b); s != nil {
		return s
	}
	return nil
}

// Viewport returns the page's viewport size in CSS px.
func (p *Page) Viewport() (w, h int) {
	_ = p.Do(func(*Context) {
		w, h = p.b.opts.ViewportWidth, p.b.opts.ViewportHeight
		if p.viewportW > 0 {
			w, h = p.viewportW, p.viewportH
		}
	})
	return w, h
}
