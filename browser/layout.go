package browser

import (
	"math"
	"strings"

	"golang.org/x/net/html"
	"panda/js"
)

// There is no CSS layout. To let automation clients use coordinates (CDP's
// DOM.getContentQuads followed by Input.dispatchMouseEvent), every rendered
// element gets a distinct cellSize x cellSize box laid out in a grid the size
// of the viewport; hit testing maps a point back to its element. <html> and
// <body> span the whole viewport. Cells are larger than 1x1 because clients
// such as Puppeteer discard quads with an area <= 1 as not clickable.

type rect struct{ x, y, w, h float64 }

const cellSize = 4

type layoutState struct {
	version int
	shadows int // shadow roots (attaching one changes the flat tree)
	index   map[*html.Node]int
	order   []*html.Node
}

func (c *Context) layout() *layoutState {
	if c.layoutCache != nil && c.layoutCache.version == c.mutationVersion && c.layoutCache.shadows == len(c.shadowRoots) {
		return c.layoutCache
	}
	st := c.cssValidateCache() // once for the walk
	size := 64
	if st.layoutSize > size {
		size = st.layoutSize + st.layoutSize/8 // (no growth while walking)
	}
	ls := &layoutState{version: c.mutationVersion, shadows: len(c.shadowRoots), index: make(map[*html.Node]int, size),
		order: make([]*html.Node, 0, size)}
	// The walk follows the flat tree: a shadow host's shadow tree instead
	// of its children, which are rendered where their slots are; a slot's
	// children are fallback content, rendered when nothing is assigned.
	var walk func(n *html.Node)
	visit := func(ch *html.Node) {
		// the walk only reaches connected elements of rendered parents
		if ch.Type != html.ElementNode || !c.renderedSelfIn(ch, true, st) {
			return
		}
		if !isTag(ch, "html", "body") {
			ls.index[ch] = len(ls.order)
			ls.order = append(ls.order, ch)
		}
		walk(ch)
	}
	walk = func(n *html.Node) {
		if root := c.shadowRoots[n]; root != nil {
			for ch := root.FirstChild; ch != nil; ch = ch.NextSibling {
				visit(ch)
			}
			return
		}
		if isSlot(n) && c.shadowHosts[rootOf(n)] != nil {
			if assigned := c.slottables(n); len(assigned) > 0 {
				for _, a := range assigned {
					visit(a)
				}
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			visit(ch)
		}
	}
	walk(c.doc)
	c.layoutCache = ls
	st.layoutSize = len(ls.order)
	return ls
}

func (c *Context) viewport() (float64, float64) {
	if w, h, ok := c.frameViewport(); ok { // child frames: the container's size (frames.go)
		return w, h
	}
	o := c.page.b.opts
	w, h := o.ViewportWidth, o.ViewportHeight
	if c.page.viewportW > 0 {
		w, h = c.page.viewportW, c.page.viewportH
	}
	return float64(w), float64(h)
}

// boxSize returns the size of n's box. Unlike its position, it doesn't need
// the layout of the whole document: every rendered element is a cell, and
// <html> and <body> span the viewport.
func (c *Context) boxSize(n *html.Node) (w, h float64) {
	if n == nil || !c.isRendered(n) {
		return 0, 0
	}
	if isTag(n, "html", "body") {
		return c.viewport()
	}
	return cellSize, cellSize
}

func (c *Context) box(n *html.Node) rect {
	if n == nil || !c.isRendered(n) {
		return rect{}
	}
	vw, vh := c.viewport()
	if isTag(n, "html", "body") {
		return rect{0, 0, vw, vh}
	}
	i, ok := c.layout().index[n]
	if !ok {
		return rect{}
	}
	cols := int(vw) / cellSize
	if cols < 1 {
		cols = 1
	}
	return rect{x: float64(i%cols) * cellSize, y: float64(i/cols) * cellSize, w: cellSize, h: cellSize}
}

// Box returns the synthetic bounding box of n: x, y, width, height.
func (c *Context) Box(n *html.Node) (x, y, w, h float64) {
	b := c.box(n)
	return b.x, b.y, b.w, b.h
}

func (c *Context) hitTest(x, y float64) *html.Node {
	vw, vh := c.viewport()
	if x < 0 || y < 0 || x >= vw || y >= vh || math.IsNaN(x) || math.IsNaN(y) {
		return nil
	}
	ls := c.layout()
	cols := int(vw) / cellSize
	if cols < 1 {
		cols = 1
	}
	col := int(math.Floor(x)) / cellSize
	if col >= cols {
		col = cols - 1
	}
	i := (int(math.Floor(y))/cellSize)*cols + col
	if i >= 0 && i < len(ls.order) {
		return ls.order[i]
	}
	if b := docBody(c.doc); b != nil {
		return b
	}
	return documentElement(c.doc)
}

// HitTest returns the element at a point of the synthetic layout.
func (c *Context) HitTest(x, y float64) *html.Node { return c.hitTest(x, y) }

// isRendered reports whether n and all its ancestors produce boxes.
func (c *Context) isRendered(n *html.Node) bool {
	if !c.isConnected(n) {
		return false
	}
	st := c.cssValidateCache() // once for the ancestors
	// up the flat tree
	for p := n; p != nil; {
		if p.Type == html.ElementNode && !c.renderedSelfIn(p, true, st) {
			return false
		}
		par := p.Parent
		switch {
		case par == nil:
			p = c.shadowHosts[p] // a shadow root: its host
		case par.Type == html.ElementNode && c.shadowRoots[par] != nil:
			// a shadow host's child: rendered where its slot is, if any
			if p = c.assignedSlot(p); p == nil {
				return false
			}
		case isSlot(par) && c.shadowHosts[rootOf(par)] != nil && len(c.slottables(par)) > 0:
			return false // the fallback content of a slot that has assigned nodes
		default:
			p = par
		}
	}
	return true
}

// IsVisible reports whether an element is rendered.
func (c *Context) IsVisible(n *html.Node) bool { return n.Type == html.ElementNode && c.isRendered(n) }

func (c *Context) isRenderedSelf(n *html.Node) bool {
	return c.renderedSelf(n, n.Type == html.ElementNode && c.isConnected(n))
}

// renderedSelf is isRenderedSelf for a node whose connectedness is known.
func (c *Context) renderedSelf(n *html.Node, connected bool) bool {
	return c.renderedSelfIn(n, connected, nil)
}

// renderedSelfIn is renderedSelf with a style cache the caller validated
// (nil: validate it).
func (c *Context) renderedSelfIn(n *html.Node, connected bool, st *cssState) bool {
	if n.Type != html.ElementNode {
		return true
	}
	if n.Namespace == "" {
		if n.Data == "noscript" {
			return false // scripting is enabled, whatever its display
		}
		// A connected element's display comes from the cascade, whose UA
		// sheet hides these (hiddenByAttr, css_cascade.go).
		if !connected {
			if nonRenderedTags[n.Data] {
				return false
			}
			switch n.Data {
			case "input":
				if strings.EqualFold(attr(n, "type"), "hidden") {
					return false
				}
			case "dialog":
				if !hasAttr(n, "open") {
					return false
				}
			}
		}
		if p := n.Parent; p != nil && isTag(p, "details") && !hasAttr(p, "open") {
			if !isTag(n, "summary") || firstChildTag(p, "summary") != n {
				return false
			}
		}
	}
	return !c.hiddenBy(n, connected, st)
}

func firstChildTag(n *html.Node, tag string) *html.Node {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if isTag(ch, tag) {
			return ch
		}
	}
	return nil
}

func (c *Context) hiddenByAttr(n *html.Node) bool {
	return c.hiddenBy(n, c.isConnected(n), nil)
}

func (c *Context) hiddenBy(n *html.Node, connected bool, st *cssState) bool {
	if connected {
		if st != nil {
			return c.cssDisplayIn(st, n) == "none" // the cascade (css_computed.go)
		}
		return c.cssDisplayConnected(n) == "none"
	}
	if hasAttr(n, "hidden") {
		// The hidden attribute can be overridden by an inline display.
		for _, p := range parseStyle(attr(n, "style")) {
			if p.name == "display" && p.value != "none" {
				return false
			}
		}
		return true
	}
	if s, ok := getAttr(n, "style"); ok && s != "" {
		for _, p := range parseStyle(s) {
			if p.name == "display" && strings.HasPrefix(p.value, "none") {
				return true
			}
		}
	}
	return false
}

func (c *Context) domRect(b rect) js.Value {
	ctor, ok := asObj(jsGet(c.window, "DOMRect"))
	if ok {
		v, err := jsConstruct(ctor.Value(), js.Number(b.x), js.Number(b.y), js.Number(b.w), js.Number(b.h))
		if err == nil {
			return v.Value()
		}
	}
	o := c.realm.NewObject()
	for k, v := range map[string]float64{"x": b.x, "y": b.y, "width": b.w, "height": b.h, "top": b.y, "left": b.x, "right": b.x + b.w, "bottom": b.y + b.h} {
		_ = o.Set(k, js.Number(v))
	}
	return o.Value()
}
