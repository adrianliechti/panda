package main

import "image"

// Pixel helpers for views that keep a copy of the frames in their own
// format: 4 bytes a pixel, rows of stride bytes.

// shiftPixels moves the pixels of a w×h image by d; the pixels uncovered
// keep what they had.
func shiftPixels(pix []byte, stride, w, h int, d image.Point) {
	if d == (image.Point{}) || abs(d.X) >= w || abs(d.Y) >= h {
		return
	}
	// the columns that stay in view, in the source and destination rows
	sx, dx, n := 0, d.X, w-abs(d.X)
	if d.X < 0 {
		sx, dx = -d.X, 0
	}
	row := func(y int) []byte { return pix[y*stride : y*stride+4*w] }
	if d.Y <= 0 {
		for y := 0; y < h+d.Y; y++ {
			copy(row(y)[4*dx:4*(dx+n)], row(y - d.Y)[4*sx:4*(sx+n)])
		}
	} else {
		for y := h - 1; y >= d.Y; y-- {
			copy(row(y)[4*dx:4*(dx+n)], row(y - d.Y)[4*sx:4*(sx+n)])
		}
	}
}

// copyBGRX copies the area r of img into pix, a copy of the same size as
// BGRX pixels (blue, green, red, unused), rows of stride bytes.
func copyBGRX(pix []byte, stride int, img *image.RGBA, r image.Rectangle) {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	n := 4 * r.Dx()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		src := img.Pix[img.PixOffset(r.Min.X, y):][:n]
		dst := pix[(y-img.Rect.Min.Y)*stride+4*(r.Min.X-img.Rect.Min.X):][:n]
		for i := 0; i+3 < len(src); i += 4 {
			// (the pixels are opaque: the page paints over white)
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 0xff
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
