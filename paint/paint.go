// Package paint renders a laid-out document (panda/layout) into an image:
// backgrounds (colors, images, gradients), borders with radii, text in its
// fonts, images, form controls and list markers, in CSS paint order with
// overflow clipping, opacity and visibility, at a device scale factor.
package paint

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/vector"
	"golang.org/x/net/html"

	"panda/layout"
)

// Options control painting.
type Options struct {
	// Clip is the document area to paint in CSS px (default: the
	// viewport, or the whole document with FullPage).
	Clip layout.Rect
	// FullPage paints the whole document when Clip is empty.
	FullPage bool
	// ScrollX and ScrollY are the viewport's scroll position: fixed boxes
	// are painted relative to it.
	ScrollX, ScrollY float64
	// Scale is the device scale factor (default 1).
	Scale float64
	// Background is the canvas color where the document has none
	// (default white; transparent: a zero color.NRGBA).
	Background color.Color
	// Image returns the decoded content of a replaced element (img, video
	// poster, canvas, input type=image, svg), nil if none.
	Image func(n *html.Node) image.Image
	// URLImage returns a decoded background or list-style image, nil if
	// none.
	URLImage func(url string) image.Image
	// Checked returns the checkedness of a checkbox or radio button
	// (default: its checked attribute).
	Checked func(n *html.Node) bool
	// MaxPixels bounds the image size (default 16384×16384); a larger
	// area is cut at the bottom.
	MaxPixels int
}

type painter struct {
	dst    *image.RGBA
	opt    Options
	s      float64
	ox, oy float64 // document position of the image origin (CSS px)
	tree   *layout.Tree
	alpha  float64 // the opacity of the current group
	stack  []float64
	rz     vector.Rasterizer
	buf    sfnt.Buffer
}

// Paint renders a laid-out document.
func Paint(t *layout.Tree, opt Options) *image.RGBA {
	if opt.Scale <= 0 || math.IsNaN(opt.Scale) {
		opt.Scale = 1
	}
	clip := opt.Clip
	if clip.W <= 0 || clip.H <= 0 {
		if opt.FullPage {
			clip = layout.Rect{X: 0, Y: 0, W: t.Width, H: t.Height}
		} else {
			clip = layout.Rect{X: opt.ScrollX, Y: opt.ScrollY, W: t.Viewport.W, H: t.Viewport.H}
		}
	}
	w := int(math.Ceil(clip.W*opt.Scale - 0.001))
	h := int(math.Ceil(clip.H*opt.Scale - 0.001))
	w = min(max(w, 1), 16384)
	h = max(h, 1)
	maxPx := opt.MaxPixels
	if maxPx <= 0 {
		maxPx = 16384 * 16384
	}
	if w*h > maxPx {
		h = max(1, maxPx/w)
	}
	p := &painter{dst: image.NewRGBA(image.Rect(0, 0, w, h)), opt: opt, s: opt.Scale, ox: clip.X, oy: clip.Y, tree: t, alpha: 1}
	var bg color.Color = color.White
	if opt.Background != nil {
		bg = opt.Background
	}
	draw.Draw(p.dst, p.dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	p.canvas()
	items := t.DisplayList()
	for i := range items {
		p.item(&items[i])
	}
	return p.dst
}

// canvas paints the root's background (or the body's, propagated to it)
// over the whole canvas.
func (p *painter) canvas() {
	src := p.canvasSource()
	if src == nil {
		return
	}
	full := p.dst.Bounds()
	if c := src.Style.BgColor; c.A > 0 {
		fillRect(p.dst, full, c)
	}
	if len(src.Style.BgLayers) > 0 {
		p.backgroundLayers(p.dst, src, src.BorderBox(), full, false)
	}
}

// canvasSource returns the box whose background paints the canvas.
func (p *painter) canvasSource() *layout.Box {
	r := p.tree.Root
	if r == nil {
		return nil
	}
	if hasBackground(r.Style) {
		return r
	}
	if r.Node != nil && r.Node.Data == "html" {
		for _, c := range r.Children {
			if c.Node != nil && c.Node.Data == "body" && c.Node.Parent == r.Node {
				if hasBackground(c.Style) {
					return c
				}
				break
			}
		}
	}
	return nil
}

func hasBackground(st *layout.Style) bool {
	return st.BgColor.A > 0 || len(st.BgLayers) > 0
}

// item paints one display item.
func (p *painter) item(it *layout.DisplayItem) {
	switch it.Kind {
	case layout.ItemPushOpacity:
		p.stack = append(p.stack, p.alpha)
		p.alpha *= it.Opacity
		return
	case layout.ItemPopOpacity:
		if n := len(p.stack); n > 0 {
			p.alpha = p.stack[n-1]
			p.stack = p.stack[:n-1]
		}
		return
	}
	if p.alpha <= 0.002 {
		return
	}
	b := it.Box
	if b.Style.Visibility != layout.Visible {
		return
	}
	clip := p.dst.Bounds()
	if it.Clipped {
		clip = clip.Intersect(p.boxRect(b, it.Clip))
	}
	if clip.Empty() {
		return
	}
	dst := p.dst.SubImage(clip).(*image.RGBA)
	if xf := it.Xform; !xf.IsIdentity() {
		if xf.K <= 0 || math.IsNaN(xf.K) {
			return
		}
		// paint in the transformed coordinates: x' = K*x + E maps to
		// device pixels as (x - ox')*s'
		s0, ox0, oy0 := p.s, p.ox, p.oy
		var sx, sy float64
		if b.Fixed() {
			sx, sy = p.opt.ScrollX, p.opt.ScrollY
		}
		p.s = s0 * xf.K
		p.ox = (ox0 - xf.E - (1-xf.K)*sx) / xf.K
		p.oy = (oy0 - xf.F - (1-xf.K)*sy) / xf.K
		defer func() { p.s, p.ox, p.oy = s0, ox0, oy0 }()
	}
	switch it.Kind {
	case layout.ItemBox:
		bb := b.BorderBox()
		if !p.visible(b, bb, dst) {
			return
		}
		canvas := b == p.tree.Root || b == p.canvasSource()
		p.decorations(dst, b, bb, true, true, !canvas)
	case layout.ItemInline:
		f := b.Frags[it.Frag]
		if !p.visible(b, f.Rect, dst) {
			return
		}
		p.decorations(dst, b, f.Rect, f.First, f.Last, true)
	case layout.ItemText:
		f := &b.Frags[it.Frag]
		if !p.visible(b, layout.Rect{X: f.X - f.H, Y: f.Y - f.H, W: f.W + 2*f.H, H: 3 * f.H}, dst) {
			return
		}
		p.text(dst, b, f)
	case layout.ItemReplaced:
		if !p.visible(b, b.BorderBox(), dst) {
			return
		}
		p.replaced(dst, b)
	case layout.ItemMarker:
		p.marker(dst, b)
	}
}

// visible reports whether a box rectangle intersects the area painted.
func (p *painter) visible(b *layout.Box, r layout.Rect, dst *image.RGBA) bool {
	d := p.boxRect(b, r).Inset(-2)
	return d.Overlaps(dst.Bounds())
}

// fx and fy convert document coordinates of a box to device pixels.
func (p *painter) fx(b *layout.Box, x float64) float64 {
	if b != nil && b.Fixed() {
		x += p.opt.ScrollX
	}
	return (x - p.ox) * p.s
}

func (p *painter) fy(b *layout.Box, y float64) float64 {
	if b != nil && b.Fixed() {
		y += p.opt.ScrollY
	}
	return (y - p.oy) * p.s
}

// frect converts a box's document rectangle to device pixels, unsnapped.
func (p *painter) frect(b *layout.Box, r layout.Rect) frect {
	x0, y0 := p.fx(b, r.X), p.fy(b, r.Y)
	return frect{x0, y0, x0 + r.W*p.s, y0 + r.H*p.s}
}

// boxRect converts a box's document rectangle to device pixels, snapped.
func (p *painter) boxRect(b *layout.Box, r layout.Rect) image.Rectangle {
	return p.frect(b, r).snap().Canon()
}

// col applies the group opacity to a color.
func (p *painter) col(c color.NRGBA) color.NRGBA {
	if p.alpha < 1 {
		c.A = uint8(math.Round(float64(c.A) * p.alpha))
	}
	return c
}

// frect is a rectangle in device pixels.
type frect struct{ x0, y0, x1, y1 float64 }

func (r frect) snap() image.Rectangle {
	return image.Rect(int(math.Round(r.x0)), int(math.Round(r.y0)), int(math.Round(r.x1)), int(math.Round(r.y1)))
}

func (r frect) w() float64 { return r.x1 - r.x0 }
func (r frect) h() float64 { return r.y1 - r.y0 }

func (r frect) empty() bool { return r.x1 <= r.x0 || r.y1 <= r.y0 }

// inset shrinks r by top, right, bottom and left amounts.
func (r frect) inset(t, rt, b, l float64) frect {
	return frect{r.x0 + l, r.y0 + t, math.Max(r.x0+l, r.x1-rt), math.Max(r.y0+t, r.y1-b)}
}

// fillRect fills r with a color (source-over).
func fillRect(dst *image.RGBA, r image.Rectangle, c color.NRGBA) {
	r = r.Intersect(dst.Bounds())
	if r.Empty() || c.A == 0 {
		return
	}
	if c.A == 255 {
		draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
		return
	}
	draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Over)
}
