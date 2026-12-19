package browser

// SVG element interfaces. The classes are defined here so that wrappers
// get the right prototype; their members (typed attribute reflection,
// geometry, lists) are implemented in svg.js.

import (
	_ "embed"
	"strconv"

	"github.com/adrianliechti/scout/js"
)

//go:embed svg.js
var svgSource string

func (c *Context) installSVGClasses(svg, gfx *class) {
	svg.accessor("tabIndex", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := parseHTMLInt(attr(n, "tabindex")); ok {
			return js.Int(v), nil
		}
		return js.Int(int64(defaultTabIndex(n))), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "tabindex", strconv.FormatInt(int64(toInt32(v)), 10))
		return nil
	})
	c.reflectBool(svg, "autofocus", "autofocus")
	svg.accessor("nonce", func(this js.Value) (js.Value, error) { return js.Str(attr(c.thisElement(this), "nonce")), nil },
		func(this js.Value, v js.Value) error {
			c.setAttribute(c.thisElement(this), "nonce", toStr(v))
			return nil
		})

	def := func(name string, parent *class) *class { return c.defineClass(name, parent, nil) }
	geom := def("SVGGeometryElement", gfx)
	for _, name := range []string{"SVGRectElement", "SVGCircleElement", "SVGEllipseElement", "SVGLineElement",
		"SVGPolylineElement", "SVGPolygonElement", "SVGPathElement"} {
		def(name, geom)
	}
	for _, name := range []string{"SVGGElement", "SVGDefsElement", "SVGUseElement", "SVGImageElement", "SVGAElement",
		"SVGSwitchElement", "SVGSymbolElement", "SVGForeignObjectElement"} {
		def(name, gfx)
	}
	text := def("SVGTextContentElement", gfx)
	pos := def("SVGTextPositioningElement", text)
	def("SVGTextElement", pos)
	def("SVGTSpanElement", pos)
	def("SVGTextPathElement", text)
	grad := def("SVGGradientElement", svg)
	def("SVGLinearGradientElement", grad)
	def("SVGRadialGradientElement", grad)
	for _, name := range []string{"SVGTitleElement", "SVGDescElement", "SVGMetadataElement", "SVGViewElement",
		"SVGClipPathElement", "SVGMaskElement", "SVGMarkerElement", "SVGPatternElement", "SVGStopElement", "SVGScriptElement"} {
		def(name, svg)
	}
}
