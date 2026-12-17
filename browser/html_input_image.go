package browser

import (
	"bytes"
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"panda/js"
)

// The image of an input element in the Image Button state (type=image):
// requested like an img's (html_image.go), with its load and error events,
// sized for layout by its natural dimensions, and reported by the width and
// height IDL attributes.

func isImageInput(n *html.Node) bool { return isTag(n, "input") && inputType(n) == "image" }

// updateInputImage starts the image request of input n after its type or
// src changed or it was connected, or drops it when n left the Image Button
// state.
func (c *Context) updateInputImage(n *html.Node) {
	hs := c.hstate()
	if !isImageInput(n) {
		if st := hs.img[n]; st != nil {
			c.imgSupersede(st)
			delete(hs.img, n)
		}
		return
	}
	if c.isConnected(n) {
		c.updateImage(n, true)
	}
}

var svgViewBoxAttr = regexp.MustCompile(`(?i)\sviewBox\s*=\s*["']([^"']*)["']`)

// inputImageSize is the size of an image button's image, by the default
// sizing algorithm with a default object size of 300x150 for an SVG
// without both natural dimensions; ok is false while there is no image.
func (c *Context) inputImageSize(n *html.Node) (w, h float64, ok bool) {
	st := c.hstate().img[n]
	if st == nil || st.pending || st.broken {
		return 0, 0, false
	}
	w, h = float64(st.natW), float64(st.natH)
	head := st.encoded
	if len(head) > 4096 {
		head = head[:4096]
	}
	i := bytes.Index(head, []byte("<svg"))
	if i < 0 {
		return w, h, w > 0 && h > 0
	}
	tag := head[i:]
	if j := bytes.IndexByte(tag, '>'); j >= 0 {
		tag = tag[:j]
	}
	var hasW, hasH bool
	for _, m := range svgSizeAttr.FindAllSubmatch(tag, -1) {
		if strings.EqualFold(string(m[1]), "width") {
			hasW = true
		} else {
			hasH = true
		}
	}
	ratio := 0.0
	if m := svgViewBoxAttr.FindSubmatch(tag); m != nil {
		if f := strings.Fields(strings.ReplaceAll(string(m[1]), ",", " ")); len(f) == 4 {
			vw, _ := strconv.ParseFloat(f[2], 64)
			vh, _ := strconv.ParseFloat(f[3], 64)
			if vw > 0 && vh > 0 {
				ratio = vw / vh
			}
		}
	}
	switch {
	case hasW && hasH:
	case hasW && ratio > 0:
		h = w / ratio
	case hasH && ratio > 0:
		w = h * ratio
	case hasW:
		h = 150
	case hasH:
		w = 300
	case ratio > 0:
		// contain the ratio in the default object size
		if 300/ratio <= 150 {
			w, h = 300, 300/ratio
		} else {
			w, h = 150*ratio, 150
		}
	default:
		w, h = 300, 150
	}
	return w, h, true
}

// installInputImageSize defines HTMLInputElement width and height: for an
// image button, its rendered content size, else the attribute's value,
// else its image's size; 0 in other states.
func (c *Context) installInputImageSize(input *class) {
	for _, name := range []string{"width", "height"} {
		input.accessor(name, func(this js.Value) (js.Value, error) {
			n := c.thisElement(this)
			if !isImageInput(n) {
				return js.Int(0), nil
			}
			if b := c.lyBox(n); b != nil && c.isRendered(n) {
				r := b.ContentBox()
				if name == "width" {
					return js.Int(int64(r.W)), nil
				}
				return js.Int(int64(r.H)), nil
			}
			if v, ok := parseHTMLNonNegInt(attr(n, name)); ok && v <= math.MaxInt32 {
				return js.Int(v), nil
			}
			if w, h, ok := c.inputImageSize(n); ok {
				if name == "width" {
					return js.Int(int64(w)), nil
				}
				return js.Int(int64(h)), nil
			}
			return js.Int(0), nil
		}, func(this js.Value, v js.Value) error {
			u := toUint32(v)
			if u > math.MaxInt32 {
				u = 0
			}
			c.setAttribute(c.thisElement(this), name, strconv.FormatUint(uint64(u), 10))
			return nil
		})
	}
}
