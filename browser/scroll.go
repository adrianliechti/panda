package browser

import (
	"math"
	"time"

	"github.com/dop251/goja"
)

// Window scrolling (CSSOM View "scroll", "scrollTo", "scrollBy", scrollX/Y)
// and its events. Without a real layout the viewport can scroll anywhere
// from 0 on. A scroll that moves the viewport queues a scroll event (one per
// frame, whatever the number of moves) and a scrollend event once a frame
// passed without moving it ("run the scroll steps").

type scrollState struct {
	x, y          float64
	pendingScroll bool // the viewport moved since the last frame
	pendingEnd    bool // a scrollend is due once the viewport stops moving
	frameQueued   bool
}

// scrollState returns c's viewport scroll state.
func (c *Context) scrollState() *scrollState {
	p := c.page
	if p.scrolls == nil {
		p.scrolls = map[*Context]*scrollState{}
	}
	s := p.scrolls[c]
	if s == nil {
		for k := range p.scrolls {
			if k.disposed {
				delete(p.scrolls, k)
			}
		}
		s = &scrollState{}
		p.scrolls[c] = s
	}
	return s
}

// windowScroll returns the viewport's scroll position.
func (c *Context) windowScroll() (float64, float64) {
	if p := c.page; p.scrolls != nil {
		if s := p.scrolls[c]; s != nil {
			return s.x, s.y
		}
	}
	return 0, 0
}

// scrollViewportTo moves the viewport to (x, y).
func (c *Context) scrollViewportTo(x, y float64) {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || v < 0 {
			return 0
		}
		if math.IsInf(v, 1) {
			return math.MaxFloat32
		}
		return v
	}
	x, y = clamp(x), clamp(y)
	s := c.scrollState()
	if x == s.x && y == s.y {
		return // no movement, no event
	}
	s.x, s.y = x, y
	s.pendingScroll, s.pendingEnd = true, true
	c.queueScrollFrame()
}

func (c *Context) queueScrollFrame() {
	s := c.scrollState()
	if s.frameQueued || c.disposed || c.vm == nil {
		return
	}
	s.frameQueued = true
	c.addTimer(c.vm.ToValue(func(goja.FunctionCall) goja.Value {
		c.runScrollSteps()
		return goja.Undefined()
	}), 16*time.Millisecond, false, nil)
}

// runScrollSteps fires the frame's scroll event at the document (it
// bubbles to the window), then scrollend when no scroll handler moved the
// viewport again.
func (c *Context) runScrollSteps() {
	s := c.scrollState()
	s.frameQueued = false
	if c.disposed {
		return
	}
	if s.pendingScroll {
		s.pendingScroll = false
		c.dispatchSimple(c.wrap(c.doc), "scroll", true, false)
	}
	if s.pendingEnd && !s.pendingScroll {
		s.pendingEnd = false
		c.dispatchSimple(c.wrap(c.doc), "scrollend", true, false)
	}
	if s.pendingScroll || s.pendingEnd {
		c.queueScrollFrame()
	}
}

// installWindowScroll defines scroll, scrollTo, scrollBy and the scroll
// position attributes on the window.
func (c *Context) installWindowScroll(w *goja.Object, replaceable func(name string, get func() goja.Value)) {
	vm := c.vm
	finite := func(v goja.Value) float64 {
		f := v.ToFloat()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	// target reads scroll(x, y) or scroll({left, top}) relative to (bx, by).
	target := func(call goja.FunctionCall, name string, bx, by float64, rel bool) (float64, float64, bool) {
		x, y := c.windowScroll()
		if len(call.Arguments) >= 2 {
			dx, dy := finite(call.Arguments[0]), finite(call.Arguments[1])
			if rel {
				return x + dx, y + dy, true
			}
			return dx, dy, true
		}
		opt := call.Argument(0)
		if isNullish(opt) {
			return x, y, len(call.Arguments) > 0 || rel
		}
		o, ok := opt.(*goja.Object)
		if !ok {
			c.throwType("Failed to execute '" + name + "' on 'Window': The provided value is not of type 'ScrollToOptions'.")
		}
		if b := o.Get("behavior"); b != nil && !goja.IsUndefined(b) {
			switch b.String() {
			case "auto", "instant", "smooth":
			default:
				c.throwType("Failed to execute '" + name + "' on 'Window': Failed to read the 'behavior' property from 'ScrollOptions': The provided value '" + b.String() + "' is not a valid enum value of type ScrollBehavior.")
			}
		}
		nx, ny := bx, by
		if rel {
			nx, ny = x, y
		}
		if v := o.Get("left"); v != nil && !goja.IsUndefined(v) {
			if rel {
				nx = x + finite(v)
			} else {
				nx = finite(v)
			}
		}
		if v := o.Get("top"); v != nil && !goja.IsUndefined(v) {
			if rel {
				ny = y + finite(v)
			} else {
				ny = finite(v)
			}
		}
		return nx, ny, true
	}
	scrollTo := func(name string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			x, y := c.windowScroll()
			if nx, ny, ok := target(call, name, x, y, false); ok {
				c.scrollViewportTo(nx, ny)
			}
			return goja.Undefined()
		}
	}
	_ = w.Set("scroll", scrollTo("scroll"))
	_ = w.Set("scrollTo", scrollTo("scrollTo"))
	_ = w.Set("scrollBy", func(call goja.FunctionCall) goja.Value {
		x, y := c.windowScroll()
		if nx, ny, ok := target(call, "scrollBy", x, y, true); ok {
			c.scrollViewportTo(nx, ny)
		}
		return goja.Undefined()
	})
	for _, name := range []string{"scroll", "scrollTo", "scrollBy"} {
		if f, ok := w.Get(name).(*goja.Object); ok {
			_ = f.DefineDataProperty("name", vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
		}
	}
	for _, name := range []string{"scrollX", "pageXOffset"} {
		replaceable(name, func() goja.Value { x, _ := c.windowScroll(); return vm.ToValue(x) })
	}
	for _, name := range []string{"scrollY", "pageYOffset"} {
		replaceable(name, func() goja.Value { _, y := c.windowScroll(); return vm.ToValue(y) })
	}
}
