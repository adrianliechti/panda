// Package avif decodes a subset of AVIF still pictures in pure Go.
//
// It supports single-tile, reduced-header 8-bit AV1 intra frames. Unsupported
// coding tools and derived items are errors so callers can use a fallback.
// See https://aomediacodec.github.io/av1-avif/ and
// https://aomediacodec.github.io/av1-spec/av1-spec.pdf.
package avif

import (
	"image"
	"image/color"
)

// All bitstream reads fail through one of these two errors. Let programming
// errors propagate, including array bounds errors.
func catch(err *error) {
	if v := recover(); v != nil {
		switch v {
		case invalid:
			*err = invalid
		case unsupported:
			*err = unsupported
		default:
			panic(v)
		}
	}
}

// DecodeConfig reads the primary image dimensions without decoding pixels.
func DecodeConfig(data []byte) (cfg image.Config, err error) {
	defer catch(&err)
	file := parse(data)
	w, h := file.main.width, file.main.height
	if file.main.rotation&1 != 0 {
		w, h = h, w
	}
	return image.Config{ColorModel: color.NRGBAModel, Width: w, Height: h}, nil
}

// Decode returns the primary still image, including its optional alpha plane.
func Decode(data []byte) (img image.Image, err error) {
	defer catch(&err)
	file := parse(data)
	f := file.main.decode()
	var alpha *plane
	if file.alpha != nil {
		a := file.alpha.decode()
		if !a.mono || a.width != f.width || a.height != f.height {
			panic(invalid)
		}
		alpha = &a.planes[0]
	}
	return f.render(file.main, alpha), nil
}

// A still picture consists of a sequence header and a key frame, either as
// one OBU_FRAME or a header followed by an OBU_TILE_GROUP.
func (it *item) decode() *frame {
	f := &frame{width: it.width, height: it.height}
	var haveSeq, haveHeader, done bool
	for _, stream := range []cursor{it.config, it.payload} {
		for len(stream) != 0 {
			header := stream.uint(1)
			if header&0x81 != 0 {
				panic(invalid)
			}
			if header&4 != 0 {
				stream.take(1)
			}
			size := uint64(len(stream))
			if header&2 != 0 {
				size = 0
				for shift := 0; ; shift += 7 {
					if shift >= 56 {
						panic(invalid)
					}
					b := stream.uint(1)
					size |= (b & 127) << shift
					if b < 128 {
						break
					}
				}
			}
			if size > uint64(len(stream)) {
				panic(invalid)
			}
			r := reader{data: stream.take(int(size))}
			switch header >> 3 {
			case 1:
				if haveSeq || haveHeader {
					panic(unsupported)
				}
				f.sequence(&r)
				haveSeq = true
			case 3, 6:
				if !haveSeq || haveHeader {
					panic(invalid)
				}
				f.frameHeader(&r)
				haveHeader = true
				if header>>3 == 6 {
					if r.read((-r.pos)&7) != 0 {
						panic(invalid)
					}
					f.tile(r.data[r.pos/8:])
					done = true
				}
			case 4:
				if !haveHeader || done {
					panic(unsupported)
				}
				f.tile(r.data)
				done = true
			case 2, 5, 15: // temporal delimiter, metadata, padding
			default:
				panic(unsupported)
			}
		}
	}
	if !done {
		panic(invalid)
	}
	return f
}

func (f *frame) render(it *item, alpha *plane) *image.NRGBA {
	w, h := f.width, f.height
	if it.rotation&1 != 0 {
		w, h = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if it.nclx {
		f.matrix, f.full = it.matrix, it.full
	}
	// CICP matrix coefficients, using fixed point for the inner loop.
	kr, kb := 0.299, 0.114
	switch f.matrix {
	case 0:
		if f.sub != 0 {
			panic(invalid)
		}
	case 1:
		kr, kb = 0.2126, 0.0722
	case 2, 5, 6:
	case 9:
		kr, kb = 0.2627, 0.0593
	default:
		panic(unsupported)
	}
	y0, ys, cs := 0, 65536, 65536.0
	if !f.full {
		y0, ys, cs = 16, 76309, 65536.0*255/224
	}
	rv, bu := int(2*(1-kr)*cs+0.5), int(2*(1-kb)*cs+0.5)
	gu, gv := int(2*kb*(1-kb)/(1-kr-kb)*cs+0.5), int(2*kr*(1-kr)/(1-kr-kb)*cs+0.5)
	for y := range f.height {
		for x := range f.width {
			l := int(f.planes[0].pix[y*f.planes[0].stride+x])
			u, v := 0, 0
			if !f.mono {
				i := (y>>f.sub)*f.planes[1].stride + (x >> f.sub)
				u, v = int(f.planes[1].pix[i])-128, int(f.planes[2].pix[i])-128
			}
			yy := (l-y0)*ys + 32768
			r, g, b := clip((yy+rv*v)>>16), clip((yy-gu*u-gv*v)>>16), clip((yy+bu*u)>>16)
			if !f.mono && f.matrix == 0 {
				r, g, b = byte(v+128), byte(l), byte(u+128)
			}
			a := byte(255)
			if alpha != nil {
				a = alpha.pix[y*alpha.stride+x]
			}
			i, j := x, y
			switch it.rotation {
			case 1:
				i, j = y, h-1-x
			case 2:
				i, j = w-1-x, h-1-y
			case 3:
				i, j = w-1-y, x
			}
			if it.mirror == 1 {
				i = w - 1 - i
			} else if it.mirror == 2 {
				j = h - 1 - j
			}
			off := j*dst.Stride + 4*i
			dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = r, g, b, a
		}
	}
	return dst
}
