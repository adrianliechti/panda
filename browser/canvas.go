package browser

import (
	"fmt"
	"math"
	"strings"

	"github.com/dop251/goja"
)

// canvasColor parses a CSS color for the 2D context (fillStyle, strokeStyle,
// gradient stops) and returns the HTML serialization of the color: #rrggbb
// when opaque, rgba(...) otherwise. currentcolor resolves to black.
func canvasColor(s string) (string, bool) {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return "", false
	}
	c, kw, ok := cssParseColor(&vals[0])
	if !ok {
		return "", false
	}
	switch kw {
	case "currentcolor":
		return "#000000", true
	case "opaque": // a color space we can't convert: keep it as written
		return strings.TrimSpace(s), true
	}
	if c.a >= 1 {
		byte := func(v float64) int { return int(math.Max(0, math.Min(255, math.Round(v)))) }
		return fmt.Sprintf("#%02x%02x%02x", byte(c.r), byte(c.g), byte(c.b)), true
	}
	return c.String(), true
}

// installCanvasNatives adds the helpers canvas.js needs.
func (c *Context) installCanvasNatives(n *goja.Object) {
	_ = n.Set("canvasColor", func(call goja.FunctionCall) goja.Value {
		s, ok := canvasColor(call.Argument(0).String())
		if !ok {
			return goja.Null()
		}
		return c.vm.ToValue(s)
	})
}
