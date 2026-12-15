package browser

// The Selection API: each document with a browsing context has one
// selection, holding at most one live range (range.go) and a direction.

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"weak"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

type selectionState struct {
	obj      *goja.Object
	rangeObj *goja.Object
	r        *liveRange
	dir      int // 0 directionless, 1 forwards, -1 backwards
	firing   bool
}

func (c *Context) docSelection() *selectionState {
	rs := c.rangeReg()
	if rs.sel == nil {
		rs.sel = &selectionState{}
	}
	return rs.sel
}

func (s *selectionState) anchor() boundary {
	if s.dir < 0 {
		return s.r.end
	}
	return s.r.start
}

func (s *selectionState) focus() boundary {
	if s.dir < 0 {
		return s.r.start
	}
	return s.r.end
}

// setSelection makes r the selection's range (obj its Range object, nil
// for a new one), or empties the selection when r is nil.
func (c *Context) setSelection(r *liveRange, obj *goja.Object, dir int) {
	s := c.docSelection()
	if r != nil && obj == nil {
		obj = c.newRangeObject(r)
	}
	s.r, s.rangeObj, s.dir = r, obj, dir
}

// selectionChanged fires selectionchange at the document.
func (c *Context) selectionChanged() {
	s := c.docSelection()
	if s.firing || c.vm == nil {
		return
	}
	s.firing = true
	defer func() { s.firing = false }()
	c.dispatchSimple(c.wrap(c.doc), "selectionchange", false, false)
}

// collapseSelection collapses the selection to (n, off).
func (c *Context) collapseSelection(n *html.Node, off int) {
	p := boundary{n, off}
	c.setSelection(&liveRange{start: p, end: p}, nil, 0)
}

// focusCaret puts the caret at the start of editing host n as it gets
// focus, unless the selection is already in its editable content.
func (c *Context) focusCaret(n *html.Node) {
	if c.ranges == nil || n.Type != html.ElementNode || isTag(n, "input", "textarea") || !c.selEditable(n) {
		return
	}
	editableParent := func(x *html.Node) bool {
		if x.Type != html.ElementNode {
			x = x.Parent
		}
		return x != nil && x.Type == html.ElementNode && c.selEditable(x)
	}
	if s := c.docSelection(); s.r != nil {
		a := s.anchor().node
		if containsNode(n, a) && editableParent(a) {
			return
		}
	}
	var first *html.Node
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		for ch := x.FirstChild; ch != nil && first == nil; ch = ch.NextSibling {
			switch ch.Type {
			case html.TextNode:
				if strings.Trim(ch.Data, " \t\n\r\f") != "" && editableParent(ch) {
					first = ch
				}
			case html.ElementNode:
				if c.selEditable(ch) && !nonRenderedTags[ch.Data] {
					walk(ch)
				}
			}
		}
	}
	walk(n)
	if first != nil {
		c.collapseSelection(first, 0)
	} else {
		c.collapseSelection(n, 0)
	}
}

// selectionContains implements containsNode, measuring a node by its place
// in its parent.
func (c *Context) selectionContains(s *selectionState, n *html.Node, partial bool) bool {
	if s.r == nil || rootOf(n) != rootOf(s.r.start.node) {
		return false
	}
	r := s.r
	first, last := boundary{n, 0}, boundary{n, nodeLength(n)}
	if p := n.Parent; p != nil {
		i := nodeIndex(n)
		first, last = boundary{p, i}, boundary{p, i + 1}
	}
	if !partial {
		return cmpBoundary(r.start, first) <= 0 && cmpBoundary(r.end, last) >= 0
	}
	return cmpBoundary(r.start, last) <= 0 && cmpBoundary(r.end, first) >= 0
}

// selectionText is the selection's stringification: the text of its range
// that is rendered and selectable (not in inert or non-rendered elements).
func (c *Context) selectionText(r *liveRange) string {
	return rangeText(r, func(t *html.Node) bool {
		for x := t.Parent; x != nil; x = x.Parent {
			if x.Type == html.ElementNode && x.Namespace == "" && (nonRenderedTags[x.Data] || hasAttr(x, "inert")) {
				return false
			}
		}
		p := t.Parent
		return p == nil || p.Type != html.ElementNode || !c.isConnected(t) || c.isRendered(p)
	})
}

// ---------------------------------------------------------------------------
// modify()

// caretText reports whether t is a text node a caret can be in: rendered,
// with more than collapsible white space unless space is set.
func (c *Context) caretText(t *html.Node, space bool) bool {
	if t.Type != html.TextNode {
		return false
	}
	pre := false
	for p := t.Parent; p != nil; p = p.Parent {
		if p.Type != html.ElementNode {
			continue
		}
		if p.Namespace == "" && (nonRenderedTags[p.Data] || p.Data == "textarea" || p.Data == "select") {
			return false
		}
		if p.Namespace == "" && p.Data == "pre" {
			pre = true
		}
	}
	if !pre && !space && strings.Trim(t.Data, " \t\n\r\f") == "" {
		return false
	}
	if p := t.Parent; p != nil && p.Type == html.ElementNode && c.isConnected(t) && !c.isRendered(p) {
		return false
	}
	return true
}

// textAfter returns the first caret text node after boundary point p, or
// else the first white space one.
func (c *Context) textAfter(p boundary) *html.Node {
	if t := c.textAfterSpace(p, false); t != nil {
		return t
	}
	return c.textAfterSpace(p, true)
}

func (c *Context) textAfterSpace(p boundary, space bool) *html.Node {
	var n *html.Node
	if isCharData(p.node) || p.node.Type == html.DoctypeNode {
		n = nextSkip(p.node)
	} else if n = childAt(p.node, p.off); n == nil {
		n = nextSkip(p.node)
	}
	for ; n != nil; n = nextInTree(n) {
		if c.caretText(n, space) {
			return n
		}
	}
	return nil
}

// textBefore returns the last caret text node before boundary point p, or
// else the last white space one.
func (c *Context) textBefore(p boundary) *html.Node {
	if t := c.textBeforeSpace(p, false); t != nil {
		return t
	}
	return c.textBeforeSpace(p, true)
}

func (c *Context) textBeforeSpace(p boundary, space bool) *html.Node {
	var n *html.Node
	if !isCharData(p.node) && p.off > 0 {
		if n = childAt(p.node, p.off-1); n != nil {
			for n.LastChild != nil {
				n = n.LastChild
			}
		}
	} else {
		n = prevInTree(p.node)
	}
	for ; n != nil; n = prevInTree(n) {
		if c.caretText(n, space) {
			return n
		}
	}
	return nil
}

// blockOf returns the nearest block-level inclusive ancestor of n.
func (c *Context) blockOf(n *html.Node) *html.Node {
	for x := n; x != nil; x = x.Parent {
		if x.Type != html.ElementNode {
			if x.Parent == nil {
				return x
			}
			continue
		}
		if d := c.cssDisplay(x); d != "" {
			if d != "contents" && d != "none" && !strings.HasPrefix(d, "inline") {
				return x
			}
			continue
		}
		if x.Namespace == "" && blockElements[x.Data] {
			return x
		}
	}
	return nil
}

func (c *Context) pointBlock(p boundary) *html.Node {
	if p.node.Type == html.ElementNode {
		return c.blockOf(p.node)
	}
	return c.blockOf(p.node.Parent)
}

// unitAt returns the character at code unit i of u and its length.
func unitAt(u []uint16, i int) (rune, int) {
	if utf16.IsSurrogate(rune(u[i])) && i+1 < len(u) {
		if r := utf16.DecodeRune(rune(u[i]), rune(u[i+1])); r != unicode.ReplacementChar {
			return r, 2
		}
	}
	return rune(u[i]), 1
}

// unitBefore returns the character ending at code unit i of u and its length.
func unitBefore(u []uint16, i int) (rune, int) {
	if i >= 2 && utf16.IsSurrogate(rune(u[i-1])) {
		if r := utf16.DecodeRune(rune(u[i-2]), rune(u[i-1])); r != unicode.ReplacementChar {
			return r, 2
		}
	}
	return rune(u[i-1]), 1
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

func (c *Context) moveChar(p boundary, fwd bool) boundary {
	if p.node.Type == html.TextNode {
		u := toUTF16(p.node.Data)
		if fwd && p.off < len(u) {
			_, l := unitAt(u, p.off)
			return boundary{p.node, p.off + l}
		}
		if !fwd && p.off > 0 {
			_, l := unitBefore(u, p.off)
			return boundary{p.node, p.off - l}
		}
	}
	same := func(t *html.Node) bool { return c.blockOf(t.Parent) == c.pointBlock(p) }
	if fwd {
		t := c.textAfter(p)
		if t == nil {
			return p
		}
		if same(t) {
			return c.moveChar(boundary{t, 0}, true)
		}
		return boundary{t, 0}
	}
	t := c.textBefore(p)
	if t == nil {
		return p
	}
	end := boundary{t, nodeLength(t)}
	if same(t) {
		return c.moveChar(end, false)
	}
	return end
}

func (c *Context) moveWord(p boundary, fwd bool) boundary {
	if fwd {
		if p.node.Type != html.TextNode || p.off >= nodeLength(p.node) {
			t := c.textAfter(p)
			if t == nil {
				return p
			}
			p = boundary{t, 0}
		}
		inWord := false
		for {
			u := toUTF16(p.node.Data)
			for p.off < len(u) {
				r, l := unitAt(u, p.off)
				if isWordRune(r) {
					inWord = true
				} else if inWord {
					return p
				}
				p.off += l
			}
			if inWord {
				return p
			}
			t := c.textAfter(p)
			if t == nil {
				return p
			}
			p = boundary{t, 0}
		}
	}
	if p.node.Type != html.TextNode || p.off == 0 {
		t := c.textBefore(p)
		if t == nil {
			return p
		}
		p = boundary{t, nodeLength(t)}
	}
	inWord := false
	for {
		u := toUTF16(p.node.Data)
		for p.off > 0 {
			r, l := unitBefore(u, p.off)
			if isWordRune(r) {
				inWord = true
			} else if inWord {
				return p
			}
			p.off -= l
		}
		if inWord {
			return p
		}
		t := c.textBefore(p)
		if t == nil {
			return p
		}
		p = boundary{t, nodeLength(t)}
	}
}

// moveBlockBoundary moves p to the start or end of the text of its block;
// next moves on to the adjacent block when p already is there.
func (c *Context) moveBlockBoundary(p boundary, fwd, next bool) boundary {
	block := c.pointBlock(p)
	in := func(t *html.Node) bool { return t != nil && c.blockOf(t.Parent) == block }
	q := p
	if fwd {
		for t := c.textAfter(q); in(t); t = c.textAfter(q) {
			q = boundary{t, nodeLength(t)}
		}
		if p.node.Type == html.TextNode && in(p.node) && q == p {
			q = boundary{p.node, nodeLength(p.node)}
		}
		if next && q == p {
			if t := c.textAfter(p); t != nil {
				return c.moveBlockBoundary(boundary{t, 0}, true, false)
			}
		}
		return q
	}
	for t := c.textBefore(q); in(t); t = c.textBefore(q) {
		q = boundary{t, 0}
	}
	if p.node.Type == html.TextNode && in(p.node) && q == p {
		q = boundary{p.node, 0}
	}
	if next && q == p {
		if t := c.textBefore(p); t != nil {
			return c.moveBlockBoundary(boundary{t, nodeLength(t)}, false, false)
		}
	}
	return q
}

func (c *Context) movePoint(p boundary, fwd bool, gran string) boundary {
	switch gran {
	case "character":
		return c.moveChar(p, fwd)
	case "word":
		return c.moveWord(p, fwd)
	case "line", "paragraph", "sentence":
		return c.moveBlockBoundary(p, fwd, true)
	case "lineboundary", "paragraphboundary", "sentenceboundary":
		return c.moveBlockBoundary(p, fwd, false)
	case "documentboundary":
		root := rootOf(p.node)
		if fwd {
			if root.LastChild == nil {
				return p
			}
			if t := c.textBefore(boundary{root, nodeLength(root)}); t != nil {
				return boundary{t, nodeLength(t)}
			}
			return p
		}
		if t := c.textAfter(boundary{root, 0}); t != nil {
			return boundary{t, 0}
		}
	}
	return p
}

// modifySelection implements Selection.modify (alter, direction,
// granularity), with forward/right and backward/left alike.
func (c *Context) modifySelection(alter, direction, gran string) {
	s := c.docSelection()
	if s.r == nil {
		return
	}
	var extend, fwd bool
	switch strings.ToLower(alter) {
	case "move":
	case "extend":
		extend = true
	default:
		return
	}
	switch strings.ToLower(direction) {
	case "forward", "right":
		fwd = true
	case "backward", "left":
	default:
		return
	}
	gran = strings.ToLower(gran)
	switch gran {
	case "character", "word", "sentence", "line", "paragraph", "lineboundary", "sentenceboundary", "paragraphboundary", "documentboundary":
	default:
		return
	}
	if !extend {
		from := s.focus()
		if !s.r.collapsed() {
			from = s.r.start
			if fwd {
				from = s.r.end
			}
			if gran == "character" {
				c.collapseSelection(from.node, from.off)
				c.selectionChanged()
				return
			}
		}
		to := c.movePoint(from, fwd, gran)
		c.collapseSelection(to.node, to.off)
		c.selectionChanged()
		return
	}
	anchor := s.anchor()
	to := c.movePoint(s.focus(), fwd, gran)
	if cmpBoundary(to, anchor) < 0 {
		c.setSelection(&liveRange{start: to, end: anchor}, nil, -1)
	} else {
		c.setSelection(&liveRange{start: anchor, end: to}, nil, 1)
	}
	c.selectionChanged()
}

// ---------------------------------------------------------------------------
// Bindings

func (c *Context) installSelection() {
	vm := c.vm
	rs := c.rangeReg()
	sel := c.defineClass("Selection", nil, nil)
	rs.selCls = sel
	get := func(this goja.Value) *selectionState {
		s := c.docSelection()
		if o, ok := this.(*goja.Object); !ok || s.obj == nil || o != s.obj {
			c.throwType("Illegal invocation")
		}
		return s
	}
	object := func() goja.Value {
		s := c.docSelection()
		if s.obj == nil {
			s.obj = sel.instance()
		}
		return s.obj
	}
	inDoc := func(n *html.Node) bool { return c.isConnected(n) }
	optNode := func(call goja.FunctionCall, i int, method string) *html.Node {
		if goja.IsNull(call.Argument(i)) {
			return nil
		}
		return c.rangeNodeArg(call, i, method, "Selection")
	}
	sel.getter("anchorNode", func(this goja.Value) goja.Value {
		if s := get(this); s.r != nil {
			return c.wrap(s.anchor().node)
		}
		return goja.Null()
	})
	sel.getter("anchorOffset", func(this goja.Value) goja.Value {
		if s := get(this); s.r != nil {
			return vm.ToValue(s.anchor().off)
		}
		return vm.ToValue(0)
	})
	sel.getter("focusNode", func(this goja.Value) goja.Value {
		if s := get(this); s.r != nil {
			return c.wrap(s.focus().node)
		}
		return goja.Null()
	})
	sel.getter("focusOffset", func(this goja.Value) goja.Value {
		if s := get(this); s.r != nil {
			return vm.ToValue(s.focus().off)
		}
		return vm.ToValue(0)
	})
	sel.getter("isCollapsed", func(this goja.Value) goja.Value {
		s := get(this)
		return vm.ToValue(s.r == nil || s.r.collapsed())
	})
	sel.getter("rangeCount", func(this goja.Value) goja.Value {
		if get(this).r != nil {
			return vm.ToValue(1)
		}
		return vm.ToValue(0)
	})
	sel.getter("type", func(this goja.Value) goja.Value {
		s := get(this)
		switch {
		case s.r == nil:
			return vm.ToValue("None")
		case s.r.collapsed():
			return vm.ToValue("Caret")
		}
		return vm.ToValue("Range")
	})
	sel.getter("direction", func(this goja.Value) goja.Value {
		s := get(this)
		switch {
		case s.r == nil || s.r.collapsed() || s.dir == 0:
			return vm.ToValue("none")
		case s.dir < 0:
			return vm.ToValue("backward")
		}
		return vm.ToValue("forward")
	})
	sel.method("getRangeAt", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		c.needArgs(call, 1, "getRangeAt", "Selection")
		i := toUint32(call.Argument(0))
		if s.r == nil || i > 0 {
			c.throwDOM("IndexSizeError", "Failed to execute 'getRangeAt' on 'Selection': "+strconv.Itoa(int(i))+" is not a valid index.")
		}
		return s.rangeObj
	})
	sel.method("addRange", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		c.needArgs(call, 1, "addRange", "Selection")
		r := c.liveRangeOf(call.Argument(0))
		if r == nil {
			c.throwType("Failed to execute 'addRange' on 'Selection': parameter 1 is not of type 'Range'.")
		}
		if rootOf(r.start.node) != c.doc || s.r != nil {
			return goja.Undefined()
		}
		c.setSelection(r, call.Argument(0).(*goja.Object), 0)
		c.selectionChanged()
		return goja.Undefined()
	})
	sel.method("removeRange", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		c.needArgs(call, 1, "removeRange", "Selection")
		r := c.liveRangeOf(call.Argument(0))
		if r == nil {
			c.throwType("Failed to execute 'removeRange' on 'Selection': parameter 1 is not of type 'Range'.")
		}
		if s.r == nil || r != s.r {
			c.throwDOM("NotFoundError", "Failed to execute 'removeRange' on 'Selection': The given range isn't in document.")
		}
		c.setSelection(nil, nil, 0)
		c.selectionChanged()
		return goja.Undefined()
	})
	removeAll := func(call goja.FunctionCall) goja.Value {
		if get(call.This).r != nil {
			c.setSelection(nil, nil, 0)
			c.selectionChanged()
		}
		return goja.Undefined()
	}
	sel.method("removeAllRanges", removeAll)
	sel.method("empty", removeAll)
	collapse := func(name string) {
		sel.method(name, func(call goja.FunctionCall) goja.Value {
			get(call.This)
			c.needArgs(call, 1, name, "Selection")
			n := optNode(call, 0, name)
			if n == nil {
				return removeAll(call)
			}
			off := int(toUint32(call.Argument(1)))
			c.checkBoundary(n, off)
			if !inDoc(n) {
				return goja.Undefined()
			}
			c.collapseSelection(n, off)
			c.selectionChanged()
			return goja.Undefined()
		})
	}
	collapse("collapse")
	collapse("setPosition")
	collapseTo := func(name string, start bool) {
		sel.method(name, func(call goja.FunctionCall) goja.Value {
			s := get(call.This)
			if s.r == nil {
				c.throwDOM("InvalidStateError", "Failed to execute '"+name+"' on 'Selection': there is no selection.")
			}
			p := s.r.end
			if start {
				p = s.r.start
			}
			c.collapseSelection(p.node, p.off)
			c.selectionChanged()
			return goja.Undefined()
		})
	}
	collapseTo("collapseToStart", true)
	collapseTo("collapseToEnd", false)
	sel.method("extend", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		c.needArgs(call, 1, "extend", "Selection")
		n := c.rangeNodeArg(call, 0, "extend", "Selection")
		off := int(toUint32(call.Argument(1)))
		if !inDoc(n) {
			return goja.Undefined()
		}
		if s.r == nil {
			c.throwDOM("InvalidStateError", "Failed to execute 'extend' on 'Selection': This Selection object doesn't have any Ranges.")
		}
		c.checkBoundary(n, off)
		anchor, focus := s.anchor(), boundary{n, off}
		switch {
		case rootOf(n) != rootOf(s.r.start.node):
			c.setSelection(&liveRange{start: focus, end: focus}, nil, 1)
		case cmpBoundary(anchor, focus) <= 0:
			c.setSelection(&liveRange{start: anchor, end: focus}, nil, 1)
		default:
			c.setSelection(&liveRange{start: focus, end: anchor}, nil, -1)
		}
		c.selectionChanged()
		return goja.Undefined()
	})
	sel.method("setBaseAndExtent", func(call goja.FunctionCall) goja.Value {
		get(call.This)
		c.needArgs(call, 4, "setBaseAndExtent", "Selection")
		an := c.rangeNodeArg(call, 0, "setBaseAndExtent", "Selection")
		ao := int(toUint32(call.Argument(1)))
		fn := c.rangeNodeArg(call, 2, "setBaseAndExtent", "Selection")
		fo := int(toUint32(call.Argument(3)))
		c.checkBoundary(an, ao)
		c.checkBoundary(fn, fo)
		if !inDoc(an) || !inDoc(fn) {
			return goja.Undefined()
		}
		anchor, focus := boundary{an, ao}, boundary{fn, fo}
		r := &liveRange{start: anchor, end: anchor}
		dir := 1
		if rootOf(an) != rootOf(fn) {
			r.start, r.end = focus, focus
		} else if cmpBoundary(focus, anchor) < 0 {
			r.start, dir = focus, -1
		} else {
			r.end = focus
		}
		c.setSelection(r, nil, dir)
		c.selectionChanged()
		return goja.Undefined()
	})
	sel.method("selectAllChildren", func(call goja.FunctionCall) goja.Value {
		get(call.This)
		c.needArgs(call, 1, "selectAllChildren", "Selection")
		n := c.rangeNodeArg(call, 0, "selectAllChildren", "Selection")
		if n.Type == html.DoctypeNode {
			c.throwDOM("InvalidNodeTypeError", "Failed to execute 'selectAllChildren' on 'Selection': The node provided is of type 'DocumentType'.")
		}
		if rootOf(n) != c.doc {
			return goja.Undefined()
		}
		children := 0
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			children++
		}
		c.setSelection(&liveRange{start: boundary{n, 0}, end: boundary{n, children}}, nil, 1)
		c.selectionChanged()
		return goja.Undefined()
	})
	sel.method("deleteFromDocument", func(call goja.FunctionCall) goja.Value {
		if s := get(call.This); s.r != nil {
			c.deleteRange(s.r)
			c.selectionChanged()
		}
		return goja.Undefined()
	})
	sel.method("containsNode", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		c.needArgs(call, 1, "containsNode", "Selection")
		n := c.rangeNodeArg(call, 0, "containsNode", "Selection")
		return vm.ToValue(c.selectionContains(s, n, call.Argument(1).ToBoolean()))
	})
	sel.method("modify", func(call goja.FunctionCall) goja.Value {
		get(call.This)
		c.modifySelection(argString(call, 0), argString(call, 1), argString(call, 2))
		return goja.Undefined()
	})
	sel.method("getComposedRanges", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		if s.r == nil {
			return vm.NewArray()
		}
		// The shadow roots whose nodes may be boundary points: an options
		// dictionary's shadowRoots, or (older form) the arguments.
		allowed := map[*html.Node]bool{}
		add := func(v goja.Value) {
			if n := c.nodeArg(v); n != nil {
				allowed[n] = true
			}
		}
		if o, ok := call.Argument(0).(*goja.Object); ok && c.nodeArg(o) == nil {
			if list, ok := o.Get("shadowRoots").(*goja.Object); ok {
				l := int(list.Get("length").ToInteger())
				for i := 0; i < l; i++ {
					add(list.Get(strconv.Itoa(i)))
				}
			}
		} else {
			for _, a := range call.Arguments {
				add(a)
			}
		}
		rescope := func(b boundary, end bool) boundary {
			for {
				root := rootOf(b.node)
				host := c.shadowHosts[root]
				if host == nil || allowed[root] || host.Parent == nil {
					return b
				}
				i := nodeIndex(host)
				if end {
					i++
				}
				b = boundary{host.Parent, i}
			}
		}
		st := rs.staticCls.instance()
		pruneRanges(rs.static, &rs.staticMax)
		rs.static[weak.Make(st)] = &liveRange{start: rescope(s.r.start, false), end: rescope(s.r.end, true)}
		return vm.NewArray(st)
	})
	sel.method("toString", func(call goja.FunctionCall) goja.Value {
		s := get(call.This)
		if s.r == nil {
			return vm.ToValue("")
		}
		return vm.ToValue(c.selectionText(s.r))
	})

	// WebIDL lengths (required argument counts) of the methods.
	for name, n := range map[string]int{"getRangeAt": 1, "addRange": 1, "removeRange": 1, "collapse": 1,
		"setPosition": 1, "extend": 1, "setBaseAndExtent": 4, "selectAllChildren": 1, "containsNode": 1} {
		c.selSetLength(sel.proto, name, n)
	}
	c.selSetLength(rs.rangeCls.proto, "createContextualFragment", 1)

	getSelection := func(call goja.FunctionCall) goja.Value { return object() }
	_ = c.window.Set("getSelection", getSelection)
	if doc := c.classes["Document"]; doc != nil {
		doc.method("getSelection", func(call goja.FunctionCall) goja.Value {
			if c.thisNode(call.This) != c.doc {
				return goja.Null()
			}
			return object()
		})
	}
}
