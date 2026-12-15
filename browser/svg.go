package browser

// SVG element interfaces. The classes are defined here so that wrappers
// get the right prototype; their members (typed attribute reflection,
// geometry, lists) are implemented in svg.js.

import (
	_ "embed"
	"strconv"

	"github.com/dop251/goja"
)

//go:embed svg.js
var svgSource string

func (c *Context) installSVGClasses(svg, gfx *class) {
	vm := c.vm
	svg.accessor("tabIndex", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if v, ok := parseHTMLInt(attr(n, "tabindex")); ok {
			return vm.ToValue(v)
		}
		return vm.ToValue(defaultTabIndex(n))
	}, func(this goja.Value, v goja.Value) {
		c.setAttribute(c.thisElement(this), "tabindex", strconv.FormatInt(int64(toInt32(v)), 10))
	})
	c.reflectBool(svg, "autofocus", "autofocus")
	svg.accessor("nonce", func(this goja.Value) goja.Value { return vm.ToValue(attr(c.thisElement(this), "nonce")) },
		func(this goja.Value, v goja.Value) { c.setAttribute(c.thisElement(this), "nonce", v.String()) })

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
		"SVGClipPathElement", "SVGMaskElement", "SVGMarkerElement", "SVGPatternElement", "SVGStopElement"} {
		def(name, svg)
	}
}
