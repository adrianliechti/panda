package browser

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	"golang.org/x/net/html"
	"panda/js"
)

// canvasColor parses a CSS color for the 2D context (fillStyle, strokeStyle,
// gradient stops) and returns the HTML serialization of the color: #rrggbb
// when opaque, rgba(...) otherwise; colors in other spaces keep them
// (oklch(…), color(…)), as computed. currentcolor resolves to black, and
// light-dark() is not accepted.
func canvasColor(s string) (string, bool) {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return "", false
	}
	v := &vals[0]
	if v.fn && strings.EqualFold(v.tok.value, "light-dark") {
		return "", false
	}
	if cssModernColorFunction(v) {
		black := cssColor{space: csSRGB, alpha: 1, legacy: true}
		p := cssColorParser{cur: &black}
		mc, ok := p.modern(v)
		if !ok {
			return "", false
		}
		if !mc.legacy {
			return mc.String(), true
		}
		return canvasRGBA(mc.rgba()), true
	}
	c, kw, ok := cssParseColor(v)
	if !ok {
		return "", false
	}
	if kw == "currentcolor" {
		return "#000000", true
	}
	return canvasRGBA(c), true
}

// canvasRGBA serializes an sRGB color the way the 2D context does.
func canvasRGBA(c cssRGBA) string {
	if c.a >= 1 {
		byte := func(v float64) int { return int(math.Max(0, math.Min(255, math.Round(v)))) }
		return fmt.Sprintf("#%02x%02x%02x", byte(c.r), byte(c.g), byte(c.b))
	}
	return c.String()
}

// installCanvasNatives adds the helpers canvas.js needs.
func (c *Context) installCanvasNatives(n *js.Object) {
	_ = n.Set("canvasBlit", newFn(c.realm, "canvasBlit", c.canvasBlit))
	_ = n.Set("canvasColor", newFn(c.realm, "canvasColor", func(call *js.Call) (js.Value, error) {
		s, ok := canvasColor(call.String(0))
		if !ok {
			return js.Null, nil
		}
		return js.Str(s), nil
	}))
}

// canvasBlit paints a source image rectangle using the current canvas
// transform. A null source clears the transformed rectangle.
func (c *Context) canvasBlit(call *js.Call) (js.Value, error) {
	target := c.nodeArg(call.Arg(0))
	w, h := call.Int(1), call.Int(2)
	if !isHTMLTag(target, "canvas") || w <= 0 || h <= 0 || w > maxRasterPixels/h {
		return js.Undefined, nil
	}
	ly := c.lyState()
	dst := ly.canvases[target]
	var src image.Image
	var sr image.Rectangle
	op := draw.Over
	if call.Arg(3).IsNull() {
		if dst == nil {
			return js.Undefined, nil
		}
		src, sr, op = image.Transparent, image.Rect(0, 0, 1, 1), draw.Src
	} else {
		source := c.nodeArg(call.Arg(3))
		if source == nil {
			return js.Undefined, nil
		}
		owner := c.nodeHome(source)
		if owner == nil {
			owner = c
		}
		switch {
		case isHTMLTag(source, "img"):
			if st := owner.hstate().img[source]; st != nil && !st.broken && !st.pending && len(st.encoded) > 0 {
				src = decodeImage(st.encoded, st.mime)
			}
		case isHTMLTag(source, "canvas"):
			if im := owner.lyState().canvases[source]; im != nil {
				src = im
			}
		}
		if src == nil {
			return js.Undefined, nil
		}
		b := src.Bounds()
		// Clip in source coordinates, keeping the original mapping to the destination.
		left, top := max(float64(b.Min.X), call.Float(4)), max(float64(b.Min.Y), call.Float(5))
		right, bottom := min(float64(b.Max.X), call.Float(6)), min(float64(b.Max.Y), call.Float(7))
		if left >= right || top >= bottom {
			return js.Undefined, nil
		}
		sr = image.Rect(int(math.Floor(left)), int(math.Floor(top)), int(math.Ceil(right)), int(math.Ceil(bottom)))
		if src == dst {
			// Overlapping copies must sample the bitmap from before the draw.
			copy := image.NewRGBA(sr)
			draw.Draw(copy, sr, dst, sr.Min, draw.Src)
			src = copy
		}
	}
	if dst == nil {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
		if ly.canvases == nil {
			ly.canvases = make(map[*html.Node]*image.RGBA)
		}
		ly.canvases[target] = dst
	}
	// Canvas uses [a,b,c,d,e,f], x/image uses the two rows of the affine matrix.
	m := f64.Aff3{call.Float(8), call.Float(10), call.Float(12), call.Float(9), call.Float(11), call.Float(13)}
	var sampler xdraw.Interpolator = xdraw.NearestNeighbor
	if call.Bool(15) {
		sampler = xdraw.ApproxBiLinear
	}
	var opts *xdraw.Options
	if alpha := call.Float(14); op == draw.Over && alpha < 1 {
		opts = &xdraw.Options{SrcMask: image.NewUniform(color.Alpha{A: uint8(math.Round(255 * alpha))})}
	}
	sampler.Transform(dst, m, src, sr, op, opts)
	return js.Undefined, nil
}
