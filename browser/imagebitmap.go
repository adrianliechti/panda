package browser

// ImageBitmap pixels (canvas.js keeps the ImageBitmap objects): a bitmap is
// a cvImage handle, premultiplied RGBA like the canvas surfaces it is drawn
// into.

import (
	"image"
	"image/draw"
	"math"

	"panda/js"
)

func (c *Context) installImageBitmap(n *js.Object) {
	vm := c.realm
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// cvBitmap(source, sx, sy, sw, sh, outW, outH, flipY, smooth): the
	// source rectangle (normalized, non-empty) scaled to outW×outH, with
	// what lies outside the source transparent black; null when the source
	// can't be read or the bitmap would be too large.
	def("cvBitmap", func(call *js.Call) js.Value {
		img, iw, ih, ok := c.cvSource(call.Arg(0))
		if !ok {
			return js.Null
		}
		sx, sy, sw, sh := call.Float(1), call.Float(2), call.Float(3), call.Float(4)
		ow, oh := call.Float(5), call.Float(6)
		if !(ow >= 1 && oh >= 1 && ow*oh <= cvMaxPixels && sw > 0 && sh > 0) || math.IsInf(sx, 0) || math.IsInf(sy, 0) {
			return js.Null
		}
		s := &cvSurface{w: int(ow), h: int(oh)}
		out := s.bitmap()
		if img != nil && iw > 0 && ih > 0 {
			st := cvState{m: identity6, alpha: 1, smoothing: call.Bool(8)}
			s.drawImage(img, iw, ih, sx, sy, sw, sh, 0, 0, ow, oh, &st)
		}
		if call.Bool(7) {
			flipRows(out)
		}
		return c.cvHandle(&cvImage{img: out})
	})
	// cvImageFromData(bytes, w, h): a bitmap of unpremultiplied RGBA bytes
	// (an ImageData's).
	def("cvImageFromData", func(call *js.Call) js.Value {
		data := bytesOf(call.Arg(0))
		w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2)))
		if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(data) < w*h*4 {
			return js.Null
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < w*h*4; i += 4 {
			a := int(data[i+3])
			img.Pix[i+3] = data[i+3]
			for k := 0; k < 3; k++ {
				img.Pix[i+k] = uint8((int(data[i+k])*a + 127) / 255)
			}
		}
		return c.cvHandle(&cvImage{img: img})
	})
	// cvDecode(bytes, type): a bitmap of an encoded image, or null.
	def("cvDecode", func(call *js.Call) js.Value {
		dec := decodeImage(bytesOf(call.Arg(0)), toStr(call.Arg(1)))
		if dec == nil {
			return js.Null
		}
		b := dec.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 {
			return js.Null
		}
		img := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(img, img.Bounds(), dec, b.Min, draw.Src)
		return c.cvHandle(&cvImage{img: img})
	})
	// cvImagePixels(bitmap) and cvImageFromPixels(bytes, w, h) move a
	// bitmap's premultiplied pixels between realms.
	def("cvImagePixels", func(call *js.Call) js.Value {
		im, _ := cvHost(call.Arg(0)).(*cvImage)
		if im == nil || im.img == nil {
			return js.Null
		}
		return vm.NewArrayBuffer(append([]byte(nil), im.img.Pix...)).Value()
	})
	def("cvImageFromPixels", func(call *js.Call) js.Value {
		data := bytesOf(call.Arg(0))
		w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2)))
		if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(data) < w*h*4 {
			return js.Null
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		copy(img.Pix, data)
		return c.cvHandle(&cvImage{img: img})
	})
}

func flipRows(img *image.RGBA) {
	h := img.Bounds().Dy()
	for y := 0; y < h/2; y++ {
		a := img.Pix[y*img.Stride : y*img.Stride+img.Stride]
		b := img.Pix[(h-1-y)*img.Stride : (h-1-y)*img.Stride+img.Stride]
		for i := range a {
			a[i], b[i] = b[i], a[i]
		}
	}
}
