package browser

import (
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ---------------------------------------------------------------------------
// Wrapping

func (c *Context) wrap(n *html.Node) goja.Value {
	if n == nil {
		return goja.Null()
	}
	if o := c.wrappers[n]; o != nil {
		return o
	}
	if n.Type == html.DocumentNode && n != c.doc {
		if d := c.docContext(n); d != nil { // another realm's document (membrane.go)
			return c.importValue(d, d.wrap(n))
		}
	}
	if h := c.nodeHome(n); h != nil { // a node of another realm in c's tree (membrane.go)
		return c.importValue(h, h.wrap(n))
	}
	o := c.classFor(n).instance()
	c.wrappers[n] = o
	c.nodes[o] = n
	if n.Type == html.ElementNode && n.Namespace == "" && (n.Data == "form" || n.Data == "select") {
		c.formWrapped(o) // named and indexed properties (html_forms.go)
	} else if c.isDocument(n) {
		c.docWrapped(o, n) // named properties (doc_named.go)
	}
	return o
}

// Wrap returns the JavaScript object for a node (event loop only).
func (c *Context) Wrap(n *html.Node) goja.Value { return c.wrap(n) }

// NodeOf returns the node behind a JavaScript value, or nil.
func (c *Context) NodeOf(v goja.Value) *html.Node { return c.nodeArg(v) }

func (c *Context) nodeArg(v goja.Value) *html.Node {
	if o, ok := v.(*goja.Object); ok {
		return c.nodes[o]
	}
	return nil
}

func (c *Context) thisNode(v goja.Value) *html.Node {
	n := c.nodeArg(v)
	if n == nil {
		c.throwType("Illegal invocation")
	}
	return n
}

func (c *Context) thisElement(v goja.Value) *html.Node {
	n := c.thisNode(v)
	if n.Type != html.ElementNode {
		c.throwType("Illegal invocation")
	}
	return n
}

func (c *Context) nodeParam(call goja.FunctionCall, i int, method, iface string) *html.Node {
	n := c.nodeArg(call.Argument(i))
	if n == nil && c.fr != nil {
		if src, fn := c.foreignNode(call.Argument(i)); fn != nil { // another realm's node (membrane.go)
			c.noteForeignNode(src, fn)
			n = fn
		}
	}
	if n == nil {
		c.throwType("Failed to execute '%s' on '%s': parameter %d is not of type 'Node'.", method, iface, i+1)
	}
	return n
}

func (c *Context) classFor(n *html.Node) *class {
	switch n.Type {
	case html.DocumentNode:
		if c.fragments[n] {
			if c.shadowHosts[n] != nil {
				return c.classes["ShadowRoot"]
			}
			return c.classes["DocumentFragment"]
		}
		if c.plainDocs[n] {
			return c.classes["Document"]
		}
		if c.xmlDocs[n] {
			return c.classes["XMLDocument"]
		}
		if n == c.doc || !c.plainDocs[n] {
			return c.classes["HTMLDocument"]
		}
		return c.classes["Document"]
	case html.TextNode:
		if c.cdata[n] {
			return c.classes["CDATASection"]
		}
		return c.classes["Text"]
	case html.CommentNode:
		return c.classes["Comment"]
	case html.DoctypeNode:
		return c.classes["DocumentType"]
	case html.RawNode:
		return c.classes["ProcessingInstruction"]
	case html.ElementNode:
		switch n.Namespace {
		case "":
			if c.ce.unknown[n] {
				return c.classes["HTMLUnknownElement"]
			}
			if name, ok := htmlTagClass[n.Data]; ok {
				return c.classes[name]
			}
			if strings.Contains(n.Data, "-") || knownHTMLElements[n.Data] {
				return c.classes["HTMLElement"]
			}
			return c.classes["HTMLUnknownElement"]
		case "math":
			if cl := c.classes["MathMLElement"]; cl != nil {
				return cl
			}
		case "svg":
			local := elementLocalName(n) // XML may give SVG elements a prefix
			if local == "svg" {
				return c.classes["SVGSVGElement"]
			}
			if cl := c.classes[svgTagClass[local]]; cl != nil {
				return cl
			}
			return c.classes["SVGElement"]
		}
		return c.classes["Element"]
	}
	return c.classes["Node"]
}

func nodeName(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		return tagName(n)
	case html.TextNode:
		return "#text"
	case html.CommentNode:
		return "#comment"
	case html.DocumentNode:
		return "#document"
	case html.DoctypeNode:
		return n.Data
	}
	return ""
}

func (c *Context) nodeType(n *html.Node) int {
	switch n.Type {
	case html.ElementNode:
		return 1
	case html.TextNode:
		if c.cdata[n] {
			return 4
		}
		return 3
	case html.RawNode:
		return 7
	case html.CommentNode:
		return 8
	case html.DocumentNode:
		if c.fragments[n] {
			return 11
		}
		return 9
	case html.DoctypeNode:
		return 10
	}
	return 0
}

// ownerDocument returns the document node a node belongs to.
func (c *Context) ownerDocument(n *html.Node) *html.Node {
	for a := n; a != nil; a = a.Parent {
		if d := c.nodeDocs[a]; d != nil {
			return d
		}
		if a.Parent == nil {
			if a.Type == html.DocumentNode && !c.fragments[a] {
				return a
			}
			if host := c.shadowHosts[a]; host != nil {
				return c.ownerDocument(host)
			}
		}
	}
	return c.doc
}

// ---------------------------------------------------------------------------
// Collections

type listObject struct {
	c       *Context
	compute func() []*html.Node
	live    bool
	version int
	cache   []*html.Node
	named   bool
}

func (l *listObject) items() []*html.Node {
	if !l.live {
		if l.cache == nil {
			l.cache = l.compute()
		}
		return l.cache
	}
	if l.cache == nil || l.version != l.c.mutationVersion {
		l.cache = l.compute()
		l.version = l.c.mutationVersion
	}
	return l.cache
}

func (l *listObject) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil {
		items := l.items()
		if i >= 0 && i < len(items) {
			return l.c.wrap(items[i])
		}
		return nil
	}
	if key == "length" {
		return l.c.vm.ToValue(len(l.items()))
	}
	if l.named && key != "" {
		for _, n := range l.items() {
			if n.Type == html.ElementNode && (attr(n, "id") == key || attr(n, "name") == key) {
				return l.c.wrap(n)
			}
		}
	}
	return nil
}

func (l *listObject) Set(key string, val goja.Value) bool { return false }
func (l *listObject) Has(key string) bool                 { return l.Get(key) != nil }
func (l *listObject) Delete(key string) bool              { return false }
func (l *listObject) Keys() []string {
	n := len(l.items())
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) newList(class string, live, named bool, compute func() []*html.Node) goja.Value {
	l := &listObject{c: c, compute: compute, live: live, named: named, version: -1}
	o := c.vm.NewDynamicObject(l)
	_ = o.SetPrototype(c.classes[class].proto)
	c.lists[o] = l
	return o
}

func (c *Context) staticNodeList(nodes []*html.Node) goja.Value {
	if nodes == nil {
		nodes = []*html.Node{}
	}
	return c.newList("NodeList", false, false, func() []*html.Node { return nodes })
}

func (c *Context) liveCollection(compute func() []*html.Node) goja.Value {
	return c.newList("HTMLCollection", true, true, compute)
}

// nodeList and htmlCollection (used by older call sites) build static lists.
func (c *Context) listItems(v goja.Value) []*html.Node {
	if o, ok := v.(*goja.Object); ok {
		if l := c.lists[o]; l != nil {
			return l.items()
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Selectors

// selectorFor compiles a selector list (selector.go), throwing a
// SyntaxError for an invalid one.
func (c *Context) selectorFor(sel, method string) *selectorList {
	l, err := compileSelector(sel)
	if err != nil {
		c.throwDOM("SyntaxError", "Failed to execute '"+method+"': '"+sel+"' is not a valid selector.")
	}
	return l
}

// querySelectorAll returns root's descendants matching sel (root is the
// scoping root for :scope).
func (c *Context) querySelectorAll(root *html.Node, sel string, first bool) []*html.Node {
	method := "querySelectorAll"
	if first {
		method = "querySelector"
	}
	l := c.selectorFor(sel, method)
	return c.newSelMatcher(root, root).queryAll(l, root, first)
}

// matches implements Element.matches (n is the scoping root).
func (c *Context) matches(n *html.Node, sel string) bool {
	l := c.selectorFor(sel, "matches")
	return c.newSelMatcher(n, n).matchList(l, n)
}

// QuerySelector is the Go-side equivalent of root.querySelector(sel).
func (c *Context) QuerySelector(root *html.Node, sel string) (n *html.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = toError(r)
		}
	}()
	if root == nil {
		root = c.doc
	}
	res := c.querySelectorAll(root, sel, true)
	if len(res) == 0 {
		return nil, nil
	}
	return res[0], nil
}

// QuerySelectorAll is the Go-side equivalent of root.querySelectorAll(sel).
func (c *Context) QuerySelectorAll(root *html.Node, sel string) (nodes []*html.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = toError(r)
		}
	}()
	if root == nil {
		root = c.doc
	}
	return c.querySelectorAll(root, sel, false), nil
}

func getElementsByTagName(root *html.Node, name string) func() []*html.Node {
	lname := strings.ToLower(name)
	return func() []*html.Node {
		return findAll(root, func(n *html.Node) bool {
			if name == "*" {
				return true
			}
			if n.Namespace == "" {
				return n.Data == lname
			}
			return n.Data == name
		})
	}
}

func getElementsByClassName(root *html.Node, names string) func() []*html.Node {
	want := strings.Fields(names)
	return func() []*html.Node {
		if len(want) == 0 {
			return nil
		}
		return findAll(root, func(n *html.Node) bool {
			for _, w := range want {
				if !hasClass(n, w) {
					return false
				}
			}
			return true
		})
	}
}

// ---------------------------------------------------------------------------
// Node arguments for append/prepend/before/after...

func (c *Context) nodesFromArgs(args []goja.Value) *html.Node {
	if len(args) == 1 {
		if n := c.nodeArg(args[0]); n != nil {
			return n
		}
	}
	frag := c.newFragment()
	for _, a := range args {
		n := c.nodeArg(a)
		if n == nil {
			n = newText(a.String())
		}
		if c.isFragment(n) {
			for _, ch := range childNodes(n) {
				c.rangesOnRemove(ch) // live ranges (range.go)
				n.RemoveChild(ch)
				frag.AppendChild(ch)
			}
			continue
		}
		c.validateInsert(frag, n, nil) // e.g. a doctype can't go in a fragment
		if n.Parent != nil {
			c.removeNode(n)
		}
		frag.AppendChild(n)
	}
	return frag
}

var nameStartRe = regexp.MustCompile(`^[A-Za-z_:\x{C0}-\x{D6}\x{D8}-\x{F6}\x{F8}-\x{2FF}\x{370}-\x{37D}\x{37F}-\x{1FFF}\x{200C}-\x{200D}\x{2070}-\x{218F}\x{2C00}-\x{2FEF}\x{3001}-\x{D7FF}\x{F900}-\x{FDCF}\x{FDF0}-\x{FFFD}][A-Za-z0-9_:.\-\x{B7}\x{C0}-\x{D6}\x{D8}-\x{F6}\x{F8}-\x{37D}\x{37F}-\x{1FFF}\x{200C}-\x{200D}\x{203F}-\x{2040}\x{2070}-\x{218F}\x{2C00}-\x{2FEF}\x{3001}-\x{D7FF}\x{F900}-\x{FDCF}\x{FDF0}-\x{FFFD}]*$`)

// validateAttrName checks a "valid attribute local name".
func (c *Context) validateAttrName(name string) {
	if name == "" || strings.ContainsAny(name, "\t\n\f\r /=>\x00") {
		c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
	}
}

// validateElementName checks a "valid element local name".
func (c *Context) validateElementName(name string) {
	ok := name != ""
	if ok {
		r0 := []rune(name)[0]
		if r0 < 0x80 && (r0|0x20 >= 'a' && r0|0x20 <= 'z') {
			ok = !strings.ContainsAny(name, "\t\n\f\r />\x00")
		} else if r0 == ':' || r0 == '_' || r0 >= 0x80 {
			for _, r := range name {
				if !(r >= 0x80 || r == '-' || r == '.' || r == ':' || r == '_' || r >= '0' && r <= '9' || r|0x20 >= 'a' && r|0x20 <= 'z') {
					ok = false
					break
				}
			}
		} else {
			ok = false
		}
	}
	if !ok {
		c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
	}
}

func (c *Context) validateName(name string) {
	if !nameStartRe.MatchString(name) {
		c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
	}
}

// ---------------------------------------------------------------------------
// Installation

type attrKey struct {
	n    *html.Node
	name string
}

func (c *Context) installDOMClasses() {
	vm := c.vm
	et := c.classes["EventTarget"]

	// Collections
	nl := c.defineClass("NodeList", nil, nil)
	nl.method("item", func(call goja.FunctionCall) goja.Value {
		items := c.listItems(call.This)
		i := int(call.Argument(0).ToInteger())
		if i < 0 || i >= len(items) {
			return goja.Null()
		}
		return c.wrap(items[i])
	})
	hc := c.defineClass("HTMLCollection", nil, nil)
	hc.method("item", nl.proto.Get("item").Export().(func(goja.FunctionCall) goja.Value))
	hc.method("namedItem", func(call goja.FunctionCall) goja.Value {
		name := argString(call, 0)
		for _, n := range c.listItems(call.This) {
			if attr(n, "id") == name || attr(n, "name") == name {
				return c.wrap(n)
			}
		}
		return goja.Null()
	})
	c.defineClass("HTMLAllCollection", hc, nil)
	c.defineClass("HTMLFormControlsCollection", hc, nil)
	opts := c.defineClass("HTMLOptionsCollection", hc, nil)
	_ = opts
	c.defineClass("RadioNodeList", nl, nil)

	// Node
	node := c.defineClass("Node", et, nil)
	for i, name := range []string{"ELEMENT_NODE", "ATTRIBUTE_NODE", "TEXT_NODE", "CDATA_SECTION_NODE", "ENTITY_REFERENCE_NODE",
		"ENTITY_NODE", "PROCESSING_INSTRUCTION_NODE", "COMMENT_NODE", "DOCUMENT_NODE", "DOCUMENT_TYPE_NODE",
		"DOCUMENT_FRAGMENT_NODE", "NOTATION_NODE"} {
		node.constant(name, i+1)
	}
	for i, name := range []string{"DOCUMENT_POSITION_DISCONNECTED", "DOCUMENT_POSITION_PRECEDING", "DOCUMENT_POSITION_FOLLOWING",
		"DOCUMENT_POSITION_CONTAINS", "DOCUMENT_POSITION_CONTAINED_BY", "DOCUMENT_POSITION_IMPLEMENTATION_SPECIFIC"} {
		node.constant(name, 1<<i)
	}
	node.getter("nodeType", func(this goja.Value) goja.Value { return vm.ToValue(c.nodeType(c.thisNode(this))) })
	node.getter("nodeName", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		switch c.nodeType(n) {
		case 11:
			return vm.ToValue("#document-fragment")
		case 4:
			return vm.ToValue("#cdata-section")
		case 7:
			return vm.ToValue(c.piTarget[n])
		}
		if n.Type == html.ElementNode && n.Namespace == "" && !c.isHTMLDoc(n) {
			return vm.ToValue(n.Data) // HTML elements in XML documents keep their case
		}
		return vm.ToValue(nodeName(n))
	})
	node.accessor("nodeValue", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			return vm.ToValue(n.Data)
		}
		return goja.Null()
	}, func(this goja.Value, v goja.Value) {
		n := c.thisNode(this)
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			s := ""
			if !goja.IsNull(v) {
				s = v.String()
			}
			c.setData(n, s)
		}
	})
	node.accessor("textContent", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		if c.isDocument(n) || n.Type == html.DoctypeNode {
			return goja.Null()
		}
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			return vm.ToValue(n.Data)
		}
		return vm.ToValue(textContent(n))
	}, func(this goja.Value, v goja.Value) {
		n := c.thisNode(this)
		s := ""
		if !isNullish(v) {
			s = v.String()
		}
		c.setTextContent(n, s)
	})
	node.getter("parentNode", func(this goja.Value) goja.Value { return c.wrap(c.thisNode(this).Parent) })
	node.getter("parentElement", func(this goja.Value) goja.Value {
		p := c.thisNode(this).Parent
		if p != nil && p.Type == html.ElementNode {
			return c.wrap(p)
		}
		return goja.Null()
	})
	node.getter("childNodes", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		o := this.(*goja.Object)
		if v := c.childLists[o]; v != nil {
			return v
		}
		v := c.newList("NodeList", true, false, func() []*html.Node { return childNodes(n) })
		c.childLists[o] = v
		return v
	})
	node.getter("firstChild", func(this goja.Value) goja.Value { return c.wrap(c.thisNode(this).FirstChild) })
	node.getter("lastChild", func(this goja.Value) goja.Value { return c.wrap(c.thisNode(this).LastChild) })
	node.getter("previousSibling", func(this goja.Value) goja.Value { return c.wrap(c.thisNode(this).PrevSibling) })
	node.getter("nextSibling", func(this goja.Value) goja.Value { return c.wrap(c.thisNode(this).NextSibling) })
	node.getter("ownerDocument", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		if c.isDocument(n) {
			return goja.Null()
		}
		return c.wrap(c.ownerDocument(n))
	})
	node.getter("baseURI", func(this goja.Value) goja.Value { return vm.ToValue(c.baseURL().String()) })
	node.method("hasChildNodes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.thisNode(call.This).FirstChild != nil)
	})
	node.method("getRootNode", func(call goja.FunctionCall) goja.Value {
		n := rootOf(c.thisNode(call.This))
		if o, ok := call.Argument(0).(*goja.Object); ok {
			if v := o.Get("composed"); v != nil && v.ToBoolean() {
				for c.shadowHosts[n] != nil {
					n = rootOf(c.shadowHosts[n])
				}
			}
		}
		return c.wrap(n)
	})
	node.method("appendChild", func(call goja.FunctionCall) goja.Value {
		parent := c.thisNode(call.This)
		child := c.nodeParam(call, 0, "appendChild", "Node")
		c.insertBefore(parent, child, nil)
		return call.Argument(0)
	})
	node.method("insertBefore", func(call goja.FunctionCall) goja.Value {
		parent := c.thisNode(call.This)
		child := c.nodeParam(call, 0, "insertBefore", "Node")
		ref := c.nodeArg(call.Argument(1))
		if ref == nil && !isNullish(call.Argument(1)) {
			c.throwType("Failed to execute 'insertBefore' on 'Node': parameter 2 is not of type 'Node'.")
		}
		c.insertBefore(parent, child, ref)
		return call.Argument(0)
	})
	node.method("removeChild", func(call goja.FunctionCall) goja.Value {
		parent := c.thisNode(call.This)
		child := c.nodeParam(call, 0, "removeChild", "Node")
		if child.Parent != parent {
			c.throwDOM("NotFoundError", "Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node.")
		}
		c.removeNode(child)
		return call.Argument(0)
	})
	node.method("replaceChild", func(call goja.FunctionCall) goja.Value {
		parent := c.thisNode(call.This)
		newChild := c.nodeParam(call, 0, "replaceChild", "Node")
		old := c.nodeParam(call, 1, "replaceChild", "Node")
		if old.Parent != parent {
			c.throwDOM("NotFoundError", "Failed to execute 'replaceChild' on 'Node': The node to be replaced is not a child of this node.")
		}
		c.validateReplace(parent, newChild, old)
		if newChild == old {
			return call.Argument(1)
		}
		c.replaceChild(parent, newChild, old)
		return call.Argument(1)
	})
	node.method("cloneNode", func(call goja.FunctionCall) goja.Value {
		n := c.thisNode(call.This)
		return c.wrap(c.clone(n, call.Argument(0).ToBoolean()))
	})
	node.method("compareDocumentPosition", func(call goja.FunctionCall) goja.Value {
		a := c.thisNode(call.This)
		b := c.nodeParam(call, 0, "compareDocumentPosition", "Node")
		switch documentPosition(a, b) {
		case 0:
			return vm.ToValue(0)
		case 2:
			return vm.ToValue(1 | 32 | 4)
		case -1: // a precedes b
			if containsNode(a, b) {
				return vm.ToValue(16 | 4)
			}
			return vm.ToValue(4)
		default:
			if containsNode(b, a) {
				return vm.ToValue(8 | 2)
			}
			return vm.ToValue(2)
		}
	})
	node.method("normalize", func(call goja.FunctionCall) goja.Value {
		c.normalize(c.thisNode(call.This))
		return goja.Undefined()
	})
	c.installNodeExtras(node)

	// Shared mixins
	parentNode := []*class{}
	childNode := []*class{}

	elem := c.defineClass("Element", node, nil)
	cdata := c.defineClass("CharacterData", node, nil)
	text := c.defineClass("Text", cdata, func(call goja.ConstructorCall) *goja.Object {
		s := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			s = call.Arguments[0].String()
		}
		n := newText(s)
		c.wrappers[n] = call.This
		c.nodes[call.This] = n
		return nil
	})
	c.defineClass("CDATASection", text, nil)
	comment := c.defineClass("Comment", cdata, func(call goja.ConstructorCall) *goja.Object {
		s := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			s = call.Arguments[0].String()
		}
		n := &html.Node{Type: html.CommentNode, Data: s}
		c.wrappers[n] = call.This
		c.nodes[call.This] = n
		return nil
	})
	_ = comment
	pi := c.defineClass("ProcessingInstruction", cdata, nil)
	pi.getter("target", func(this goja.Value) goja.Value { return vm.ToValue(c.piTarget[c.thisNode(this)]) })
	doctype := c.defineClass("DocumentType", node, nil)
	document := c.defineClass("Document", node, func(call goja.ConstructorCall) *goja.Object {
		d := &html.Node{Type: html.DocumentNode}
		c.plainDocs[d] = true
		c.xmlDocs[d] = true // an XML document, but not an XMLDocument
		c.wrappers[d] = call.This
		c.nodes[call.This] = d
		return nil
	})
	htmlDocument := c.defineClass("HTMLDocument", document, nil)
	_ = htmlDocument
	c.defineClass("XMLDocument", document, nil)
	frag := c.defineClass("DocumentFragment", node, func(call goja.ConstructorCall) *goja.Object {
		f := c.newFragment()
		c.wrappers[f] = call.This
		c.nodes[call.This] = f
		return nil
	})
	shadow := c.defineClass("ShadowRoot", frag, nil)
	parentNode = append(parentNode, elem, document, frag)
	childNode = append(childNode, elem, cdata, doctype)

	// DocumentType
	doctype.getter("name", func(this goja.Value) goja.Value { return vm.ToValue(c.thisNode(this).Data) })
	doctype.getter("publicId", func(this goja.Value) goja.Value {
		for _, a := range c.thisNode(this).Attr {
			if a.Key == "public" {
				return vm.ToValue(a.Val)
			}
		}
		return vm.ToValue("")
	})
	doctype.getter("systemId", func(this goja.Value) goja.Value {
		for _, a := range c.thisNode(this).Attr {
			if a.Key == "system" {
				return vm.ToValue(a.Val)
			}
		}
		return vm.ToValue("")
	})

	// CharacterData
	cdata.accessor("data", func(this goja.Value) goja.Value { return vm.ToValue(c.thisNode(this).Data) },
		func(this goja.Value, v goja.Value) {
			s := ""
			if !goja.IsNull(v) {
				s = v.String()
			}
			c.setData(c.thisNode(this), s)
		})
	cdata.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(utf16Len(c.thisNode(this).Data)) })
	cdata.method("appendData", func(call goja.FunctionCall) goja.Value {
		n := c.thisNode(call.This)
		c.replaceData(n, utf16Len(n.Data), 0, argString(call, 0)) // range.go
		return goja.Undefined()
	})
	cdata.method("substringData", func(call goja.FunctionCall) goja.Value {
		n := c.thisNode(call.This)
		u := toUTF16(n.Data)
		off, cnt := int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger())
		if off < 0 || off > len(u) {
			c.throwDOM("IndexSizeError", "The offset is greater than the node's length.")
		}
		end := off + cnt
		if end > len(u) || cnt < 0 {
			end = len(u)
		}
		return vm.ToValue(fromUTF16(u[off:end]))
	})
	editData := func(n *html.Node, off, cnt int, repl string) {
		u := toUTF16(n.Data)
		if off < 0 || off > len(u) {
			c.throwDOM("IndexSizeError", "The offset is greater than the node's length.")
		}
		end := off + cnt
		if end > len(u) || cnt < 0 {
			end = len(u)
		}
		c.replaceData(n, off, end-off, repl) // range.go
	}
	cdata.method("insertData", func(call goja.FunctionCall) goja.Value {
		editData(c.thisNode(call.This), int(call.Argument(0).ToInteger()), 0, argString(call, 1))
		return goja.Undefined()
	})
	cdata.method("deleteData", func(call goja.FunctionCall) goja.Value {
		editData(c.thisNode(call.This), int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger()), "")
		return goja.Undefined()
	})
	cdata.method("replaceData", func(call goja.FunctionCall) goja.Value {
		editData(c.thisNode(call.This), int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger()), argString(call, 2))
		return goja.Undefined()
	})
	text.method("splitText", func(call goja.FunctionCall) goja.Value {
		return c.wrap(c.splitText(c.thisNode(call.This), int(toUint32(call.Argument(0))))) // range.go
	})
	text.getter("wholeText", func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		start := n
		for start.PrevSibling != nil && start.PrevSibling.Type == html.TextNode {
			start = start.PrevSibling
		}
		var sb strings.Builder
		for t := start; t != nil && t.Type == html.TextNode; t = t.NextSibling {
			sb.WriteString(t.Data)
		}
		return vm.ToValue(sb.String())
	})

	// NonDocumentTypeChildNode
	for _, cl := range []*class{elem, cdata} {
		cl.getter("previousElementSibling", func(this goja.Value) goja.Value {
			for s := c.thisNode(this).PrevSibling; s != nil; s = s.PrevSibling {
				if s.Type == html.ElementNode {
					return c.wrap(s)
				}
			}
			return goja.Null()
		})
		cl.getter("nextElementSibling", func(this goja.Value) goja.Value {
			for s := c.thisNode(this).NextSibling; s != nil; s = s.NextSibling {
				if s.Type == html.ElementNode {
					return c.wrap(s)
				}
			}
			return goja.Null()
		})
	}

	// ChildNode
	for _, cl := range childNode {
		cl.method("remove", func(call goja.FunctionCall) goja.Value {
			c.removeNode(c.thisNode(call.This))
			return goja.Undefined()
		})
		cl.method("before", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			parent := n.Parent
			if parent == nil {
				return goja.Undefined()
			}
			// viable previous sibling not in args
			argSet := c.argNodeSet(call.Arguments)
			prev := n.PrevSibling
			for prev != nil && argSet[prev] {
				prev = prev.PrevSibling
			}
			ins := c.nodesFromArgs(call.Arguments)
			var ref *html.Node
			if prev == nil {
				ref = parent.FirstChild
			} else {
				ref = prev.NextSibling
			}
			c.insertBefore(parent, ins, ref)
			return goja.Undefined()
		})
		cl.method("after", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			parent := n.Parent
			if parent == nil {
				return goja.Undefined()
			}
			argSet := c.argNodeSet(call.Arguments)
			next := n.NextSibling
			for next != nil && argSet[next] {
				next = next.NextSibling
			}
			c.insertBefore(parent, c.nodesFromArgs(call.Arguments), next)
			return goja.Undefined()
		})
		cl.method("replaceWith", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			parent := n.Parent
			if parent == nil {
				return goja.Undefined()
			}
			argSet := c.argNodeSet(call.Arguments)
			next := n.NextSibling
			for next != nil && argSet[next] {
				next = next.NextSibling
			}
			ins := c.nodesFromArgs(call.Arguments)
			if n.Parent == parent {
				c.validateReplace(parent, ins, n)
				c.replaceChild(parent, ins, n) // one combined record
			} else {
				c.validateInsert(parent, ins, next)
				c.insertBefore(parent, ins, next)
			}
			return goja.Undefined()
		})
	}

	// ParentNode
	for _, cl := range parentNode {
		cl.getter("children", func(this goja.Value) goja.Value {
			n := c.thisNode(this)
			o := this.(*goja.Object)
			if v := c.childrenLists[o]; v != nil {
				return v
			}
			v := c.liveCollection(func() []*html.Node { return elementChildren(n) })
			c.childrenLists[o] = v
			return v
		})
		cl.getter("childElementCount", func(this goja.Value) goja.Value {
			return vm.ToValue(len(elementChildren(c.thisNode(this))))
		})
		cl.getter("firstElementChild", func(this goja.Value) goja.Value {
			for ch := c.thisNode(this).FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode {
					return c.wrap(ch)
				}
			}
			return goja.Null()
		})
		cl.getter("lastElementChild", func(this goja.Value) goja.Value {
			for ch := c.thisNode(this).LastChild; ch != nil; ch = ch.PrevSibling {
				if ch.Type == html.ElementNode {
					return c.wrap(ch)
				}
			}
			return goja.Null()
		})
		cl.method("append", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			c.insertBefore(n, c.nodesFromArgs(call.Arguments), nil)
			return goja.Undefined()
		})
		cl.method("prepend", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			c.insertBefore(n, c.nodesFromArgs(call.Arguments), n.FirstChild)
			return goja.Undefined()
		})
		cl.method("moveBefore", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			if len(call.Arguments) < 2 {
				c.throwType("Failed to execute 'moveBefore' on 'Node': 2 arguments required, but only %d present.", len(call.Arguments))
			}
			node := c.nodeArg(call.Argument(0))
			if node == nil {
				c.throwType("Failed to execute 'moveBefore' on 'Node': parameter 1 is not of type 'Node'.")
			}
			child := c.optNodeParam(call, 1, "moveBefore", "Node")
			c.moveBefore(n, node, child)
			return goja.Undefined()
		})
		cl.method("replaceChildren", func(call goja.FunctionCall) goja.Value {
			n := c.thisNode(call.This)
			ins := c.nodesFromArgs(call.Arguments)
			c.validateReplaceAll(n, ins)
			c.replaceChildren(n, []*html.Node{ins})
			return goja.Undefined()
		})
		cl.method("querySelector", func(call goja.FunctionCall) goja.Value {
			res := c.querySelectorAll(c.thisNode(call.This), argString(call, 0), true)
			if len(res) == 0 {
				return goja.Null()
			}
			return c.wrap(res[0])
		})
		cl.method("querySelectorAll", func(call goja.FunctionCall) goja.Value {
			return c.staticNodeList(c.querySelectorAll(c.thisNode(call.This), argString(call, 0), false))
		})
		c.selSetLength(cl.proto, "querySelector", 1)
		c.selSetLength(cl.proto, "querySelectorAll", 1)
		cl.method("getElementsByTagName", func(call goja.FunctionCall) goja.Value {
			return c.liveCollection(getElementsByTagName(c.thisNode(call.This), argString(call, 0)))
		})
		cl.method("getElementsByTagNameNS", func(call goja.FunctionCall) goja.Value {
			nsArg0 := call.Argument(0)
			anyNS := !isNullish(nsArg0) && nsArg0.String() == "*"
			ns := "\x00none" // null or "" is the null namespace
			if !isNullish(nsArg0) && nsArg0.String() != "" {
				ns = nsFromURI(nsArg0.String())
			}
			local := argString(call, 1)
			root := c.thisNode(call.This)
			return c.liveCollection(func() []*html.Node {
				return findAll(root, func(n *html.Node) bool {
					return (anyNS || n.Namespace == ns) && (local == "*" || elementLocalName(n) == local)
				})
			})
		})
		cl.method("getElementsByClassName", func(call goja.FunctionCall) goja.Value {
			return c.liveCollection(getElementsByClassName(c.thisNode(call.This), argString(call, 0)))
		})
	}
	for _, cl := range []*class{document, frag} {
		cl.method("getElementById", func(call goja.FunctionCall) goja.Value {
			id := argString(call, 0)
			if id == "" {
				return goja.Null()
			}
			return c.wrap(findFirst(c.thisNode(call.This), func(n *html.Node) bool { return attr(n, "id") == id }))
		})
	}

	c.installElement(elem)
	c.installDocument(document)
	c.installShadowRoot(shadow)
	c.installShadowDOM(elem, shadow)
	c.installARIA(elem)
	c.installAttr(node)
	c.installXPath()  // js_xpath.go
	c.installRanges() // range.go, selection.go
}

func (c *Context) argNodeSet(args []goja.Value) map[*html.Node]bool {
	m := map[*html.Node]bool{}
	for _, a := range args {
		if n := c.nodeArg(a); n != nil {
			m[n] = true
		}
	}
	return m
}

func (c *Context) clone(n *html.Node, deep bool) *html.Node {
	return c.cloneInto(n, deep, nil)
}

// cloneInto clones n into document doc (nil: n's node document). Custom
// element upgrades are reactions: they run once the whole clone is built.
func (c *Context) cloneInto(n *html.Node, deep bool, doc *html.Node) *html.Node {
	if c.shadowHosts[n] != nil {
		c.throwDOM("NotSupportedError", "ShadowRoot nodes are not clonable.")
	}
	cl := c.cloneNodeTree(n, deep)
	if doc == nil {
		doc = c.ownerDocument(n)
	}
	if doc != c.doc && !c.isDocument(n) {
		c.nodeDocs[cl] = doc
	}
	var created []*html.Node
	if cl.Type == html.ElementNode {
		created = append(created, cl)
	}
	walkDescendants(cl, func(d *html.Node) bool {
		if d.Type == html.ElementNode {
			created = append(created, d)
		}
		return true
	})
	c.elementsCreatedAsync(created)
	return cl
}

func (c *Context) cloneNodeTree(n *html.Node, deep bool) *html.Node {
	cl := &html.Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace}
	if len(n.Attr) > 0 {
		cl.Attr = append([]html.Attribute(nil), n.Attr...)
	}
	if c.fragments[n] {
		c.fragments[cl] = true
	}
	if c.cdata[n] {
		c.cdata[cl] = true
	}
	if n.Type == html.ElementNode && c.shadowRoots[n] != nil {
		c.cloneShadow(n, cl)
	}
	if t, ok := c.piTarget[n]; ok {
		c.piTarget[cl] = t
	}
	if v, ok := c.values[n]; ok && isTag(n, "input", "textarea") {
		c.values[cl] = v
	}
	if v, ok := c.checkedState[n]; ok {
		c.checkedState[cl] = v
	}
	if c.startedScripts[n] {
		c.startedScripts[cl] = true
	}
	if isTag(n, "template") {
		frag := c.newTemplateContent(n)
		if src := c.templateContent[n]; src != nil && deep {
			for ch := src.FirstChild; ch != nil; ch = ch.NextSibling {
				frag.AppendChild(c.cloneNodeTree(ch, true))
			}
		}
		c.templateContent[cl] = frag
	}
	if is, ok := c.ce.isValues[n]; ok {
		c.ce.isValues[cl] = is
	}
	if deep {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			cl.AppendChild(c.cloneNodeTree(ch, true))
		}
	}
	return cl
}

func (c *Context) equalNodes(a, b *html.Node) bool {
	if a.Type != b.Type || a.Data != b.Data || a.Namespace != b.Namespace || len(a.Attr) != len(b.Attr) {
		return false
	}
	for _, x := range a.Attr {
		v, ok := getAttr(b, x.Key)
		if !ok || v != x.Val {
			return false
		}
	}
	ca, cb := a.FirstChild, b.FirstChild
	for ca != nil && cb != nil {
		if !c.equalNodes(ca, cb) {
			return false
		}
		ca, cb = ca.NextSibling, cb.NextSibling
	}
	return ca == nil && cb == nil
}

func (c *Context) normalize(n *html.Node) {
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if ch.Type == html.TextNode && !c.cdata[ch] { // exclusive Text nodes only
			if ch.Data == "" {
				c.removeNode(ch)
				ch = next
				continue
			}
			for next != nil && next.Type == html.TextNode && !c.cdata[next] {
				after := next.NextSibling
				l := utf16Len(ch.Data)
				c.replaceData(ch, l, 0, next.Data) // range.go
				c.rangesOnMerge(ch, next, l)
				c.removeNode(next)
				next = after
			}
		} else if ch.Type == html.ElementNode {
			c.normalize(ch)
		}
		ch = next
	}
}

func (c *Context) setTextContent(n *html.Node, s string) {
	switch n.Type {
	case html.TextNode, html.CommentNode, html.RawNode:
		c.setData(n, s)
	case html.ElementNode, html.DocumentNode:
		if c.isDocument(n) {
			return
		}
		var nodes []*html.Node
		if s != "" {
			nodes = []*html.Node{newText(s)}
		}
		c.replaceChildren(n, nodes)
	}
}

// ---------------------------------------------------------------------------
// Element

func (c *Context) attrName(n *html.Node, name string) string {
	if n.Namespace == "" && c.isHTMLDoc(n) {
		return strings.ToLower(name)
	}
	return name
}

func (c *Context) isHTMLDoc(n *html.Node) bool { return !c.xmlDocs[c.ownerDocument(n)] }

func (c *Context) installElement(elem *class) {
	vm := c.vm
	elem.getter("namespaceURI", func(this goja.Value) goja.Value {
		if ns := elementNamespace(c.thisElement(this)); ns != "" {
			return vm.ToValue(ns)
		}
		return goja.Null()
	})
	elem.getter("prefix", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if i := strings.IndexByte(n.Data, ':'); i > 0 && n.Namespace != "" {
			return vm.ToValue(n.Data[:i])
		}
		return goja.Null()
	})
	elem.getter("localName", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if i := strings.IndexByte(n.Data, ':'); i > 0 && n.Namespace != "" {
			return vm.ToValue(n.Data[i+1:])
		}
		return vm.ToValue(n.Data)
	})
	elem.getter("tagName", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if n.Namespace == "" && c.isHTMLDoc(n) {
			return vm.ToValue(strings.ToUpper(n.Data))
		}
		return vm.ToValue(n.Data)
	})
	c.reflectString(elem, "id", "id")
	c.reflectString(elem, "className", "class")
	c.reflectString(elem, "slot", "slot")
	elem.getter("classList", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "class") })
	elem.getter("part", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "part") })
	elem.accessor("innerHTML", func(this goja.Value) goja.Value {
		return vm.ToValue(c.InnerHTML(c.thisElement(this)))
	}, func(this goja.Value, v goja.Value) {
		c.setInnerHTML(c.thisElement(this), htmlString(v))
	})
	elem.accessor("outerHTML", func(this goja.Value) goja.Value {
		return vm.ToValue(c.OuterHTML(c.thisElement(this)))
	}, func(this goja.Value, v goja.Value) {
		n := c.thisElement(this)
		parent := n.Parent
		if parent == nil {
			return
		}
		if c.isDocument(parent) {
			c.throwDOM("NoModificationAllowedError", "Failed to set the 'outerHTML' property on 'Element': This element's parent is of type '#document'.")
		}
		ctxNode := parent
		if c.isFragment(parent) {
			ctxNode = newElement("body", "")
		}
		nodes := c.parseFragment(htmlString(v), ctxNode)
		f := c.newFragment()
		for _, x := range nodes {
			f.AppendChild(x)
		}
		next := n.NextSibling
		c.removeNode(n)
		c.insertBefore(parent, f, next)
	})
	elem.method("getHTML", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.getHTML(c.thisElement(call.This), call.Argument(0)))
	})
	elem.method("setHTMLUnsafe", func(call goja.FunctionCall) goja.Value {
		c.dsdParse = true
		defer func() { c.dsdParse = false }()
		c.setInnerHTML(c.thisElement(call.This), argString(call, 0))
		return goja.Undefined()
	})
	elem.method("insertAdjacentHTML", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		pos := strings.ToLower(argString(call, 0))
		markup := argString(call, 1)
		var ctxNode *html.Node
		switch pos {
		case "beforebegin", "afterend":
			if n.Parent == nil || c.isDocument(n.Parent) {
				c.throwDOM("NoModificationAllowedError", "The element has no parent.")
			}
			ctxNode = n.Parent
			if c.isFragment(ctxNode) || (isTag(ctxNode, "html") && c.isHTMLDoc(ctxNode)) {
				ctxNode = newElement("body", "")
			}
		case "afterbegin", "beforeend":
			ctxNode = n
			if isTag(n, "html") && c.isHTMLDoc(n) {
				ctxNode = newElement("body", "")
			}
		default:
			c.throwDOM("SyntaxError", "The value provided ('"+pos+"') is not one of 'beforeBegin', 'afterBegin', 'beforeEnd', or 'afterEnd'.")
		}
		f := c.newFragment()
		for _, x := range c.parseFragment(markup, ctxNode) {
			f.AppendChild(x)
		}
		c.insertAdjacent(n, pos, f)
		return goja.Undefined()
	})
	elem.method("insertAdjacentElement", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		other := c.nodeArg(call.Argument(1))
		if other == nil || other.Type != html.ElementNode {
			c.throwType("Failed to execute 'insertAdjacentElement' on 'Element': parameter 2 is not of type 'Element'.")
		}
		if c.insertAdjacent(n, strings.ToLower(argString(call, 0)), other) {
			return call.Argument(1)
		}
		return goja.Null()
	})
	elem.method("insertAdjacentText", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		c.insertAdjacent(n, strings.ToLower(argString(call, 0)), newText(argString(call, 1)))
		return goja.Undefined()
	})

	// Attributes
	elem.method("getAttribute", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		v, ok := getAttrQName(n, c.attrName(n, argString(call, 0)))
		return c.strOrNull(v, ok)
	})
	elem.method("getAttributeNS", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return vm.ToValue(a.Val)
			}
		}
		return goja.Null()
	})
	elem.method("setAttribute", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		name := argString(call, 0)
		c.validateAttrName(name)
		c.setAttribute(n, c.attrName(n, name), argString(call, 1))
		return goja.Undefined()
	})
	elem.method("setAttributeNS", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		ns := nsAttr(call.Argument(0))
		qname := argString(call, 1)
		c.validateName(qname)
		local := qname
		if i := strings.IndexByte(qname, ':'); i >= 0 {
			local = qname[i+1:]
		}
		val := argString(call, 2)
		if ns == "" {
			c.setAttribute(n, local, val)
			return goja.Undefined()
		}
		for i, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				n.Attr[i].Val = val
				c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local})
				return goja.Undefined()
			}
		}
		key := local
		if ns != "xlink" && ns != "xml" && ns != "xmlns" {
			key = qname // other namespaces keep the prefix in Key (attrLocalName)
		}
		n.Attr = append(n.Attr, html.Attribute{Namespace: ns, Key: key, Val: val})
		c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local})
		return goja.Undefined()
	})
	elem.method("removeAttribute", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		c.removeAttribute(n, c.attrName(n, argString(call, 0)))
		return goja.Undefined()
	})
	elem.method("removeAttributeNS", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		if ns == "" {
			c.removeAttribute(n, local)
			return goja.Undefined()
		}
		for i, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				qn := qualifiedAttrName(a)
				n.Attr = append(n.Attr[:i:i], n.Attr[i+1:]...)
				if o := c.attrNodes[attrKey{n, qn}]; o != nil {
					c.detachAttr(n, qn, o, a.Val)
				}
				old := a.Val
				c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local, oldValue: &old})
				break
			}
		}
		return goja.Undefined()
	})
	elem.method("hasAttribute", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		_, ok := getAttrQName(n, c.attrName(n, argString(call, 0)))
		return vm.ToValue(ok)
	})
	elem.method("hasAttributeNS", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return vm.ToValue(true)
			}
		}
		return vm.ToValue(false)
	})
	elem.method("hasAttributes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(len(c.thisElement(call.This).Attr) > 0)
	})
	elem.method("getAttributeNames", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		names := make([]any, 0, len(n.Attr))
		for _, a := range n.Attr {
			names = append(names, qualifiedAttrName(a))
		}
		return vm.NewArray(names...)
	})
	elem.method("toggleAttribute", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		name := argString(call, 0)
		c.validateAttrName(name)
		name = c.attrName(n, name)
		has := hasAttr(n, name)
		force := call.Argument(1)
		if !goja.IsUndefined(force) {
			if force.ToBoolean() {
				if !has {
					c.setAttribute(n, name, "")
				}
				return vm.ToValue(true)
			}
			c.removeAttribute(n, name)
			return vm.ToValue(false)
		}
		if has {
			c.removeAttribute(n, name)
			return vm.ToValue(false)
		}
		c.setAttribute(n, name, "")
		return vm.ToValue(true)
	})
	elem.getter("attributes", func(this goja.Value) goja.Value { return c.namedNodeMap(c.thisElement(this)) })
	elem.method("getAttributeNode", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		name := c.attrName(n, argString(call, 0))
		if !hasAttr(n, name) {
			return goja.Null()
		}
		return c.attrNode(n, name)
	})
	elem.method("getAttributeNodeNS", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return c.attrNode(n, qualifiedAttrName(a))
			}
		}
		return goja.Null()
	})
	setNode := func(call goja.FunctionCall) goja.Value {
		return c.setAttrNode(c.thisElement(call.This), call.Argument(0))
	}
	elem.method("setAttributeNode", setNode)
	elem.method("setAttributeNodeNS", setNode)
	elem.method("removeAttributeNode", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		a, _ := call.Argument(0).(*goja.Object)
		if _, ok := c.attrNamesOf[a]; a == nil || !ok {
			c.throwType("Failed to execute 'removeAttributeNode' on 'Element': parameter 1 is not of type 'Attr'.")
		}
		name := c.attrNamesOf[a]
		if !hasAttr(n, name) || c.attrOwners[a] != n {
			c.throwDOM("NotFoundError", "The attribute was not found.")
		}
		c.attrNode(n, name)
		val := attr(n, name)
		c.removeAttribute(n, name)
		c.detachAttr(n, name, a, val)
		return a
	})

	matchesFn := func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.matches(c.thisElement(call.This), argString(call, 0)))
	}
	elem.method("matches", matchesFn)
	elem.method("webkitMatchesSelector", matchesFn)
	c.selSetLength(elem.proto, "matches", 1)
	c.selSetLength(elem.proto, "webkitMatchesSelector", 1)
	_ = elem.proto.Set("msMatchesSelector", elem.proto.Get("matches"))
	elem.method("closest", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		sel := argString(call, 0)
		l := c.selectorFor(sel, "closest")
		m := c.newSelMatcher(n, n)
		for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
			if m.matchList(l, p) {
				return c.wrap(p)
			}
		}
		return goja.Null()
	})
	c.selSetLength(elem.proto, "closest", 1)

	// Geometry (synthetic, see layout.go)
	elem.method("getBoundingClientRect", func(call goja.FunctionCall) goja.Value {
		return c.domRect(c.box(c.thisElement(call.This)))
	})
	elem.method("getClientRects", func(call goja.FunctionCall) goja.Value {
		b := c.box(c.thisElement(call.This))
		if b.w == 0 && b.h == 0 {
			return vm.NewArray()
		}
		return vm.NewArray(c.domRect(b))
	})
	elem.method("checkVisibility", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.cssCheckVisibility(c.thisElement(call.This), call.Argument(0)))
	})
	for _, name := range []string{"clientTop", "clientLeft", "scrollTop", "scrollLeft"} {
		elem.accessor(name, func(this goja.Value) goja.Value { return vm.ToValue(0) }, func(goja.Value, goja.Value) {})
	}
	elem.getter("clientWidth", func(this goja.Value) goja.Value { w, _ := c.boxSize(c.thisElement(this)); return vm.ToValue(w) })
	elem.getter("clientHeight", func(this goja.Value) goja.Value { _, h := c.boxSize(c.thisElement(this)); return vm.ToValue(h) })
	elem.getter("scrollWidth", func(this goja.Value) goja.Value { w, _ := c.boxSize(c.thisElement(this)); return vm.ToValue(w) })
	elem.getter("scrollHeight", func(this goja.Value) goja.Value { _, h := c.boxSize(c.thisElement(this)); return vm.ToValue(h) })
	noop := func(call goja.FunctionCall) goja.Value { return goja.Undefined() }
	for _, name := range []string{"scrollIntoView", "scrollIntoViewIfNeeded", "scroll", "scrollTo", "scrollBy"} {
		elem.method(name, noop)
	}
	c.installPointerCapture(elem) // events_ui.go
	elem.method("getAnimations", func(call goja.FunctionCall) goja.Value { return vm.NewArray() })
	elem.method("requestFullscreen", func(call goja.FunctionCall) goja.Value { return c.resolvedPromise(goja.Undefined()) })
	elem.method("requestPointerLock", func(call goja.FunctionCall) goja.Value { return c.resolvedPromise(goja.Undefined()) })

	// Shadow DOM: shadow.go
}

func (c *Context) installShadowRoot(shadow *class) {
	vm := c.vm
	shadow.accessor("innerHTML", func(this goja.Value) goja.Value {
		return vm.ToValue(c.InnerHTML(c.thisNode(this)))
	}, func(this goja.Value, v goja.Value) {
		c.setInnerHTML(c.thisNode(this), htmlString(v))
	})
	shadow.getter("activeElement", func(this goja.Value) goja.Value {
		r := c.thisNode(this)
		if c.focused != nil && containsNode(r, c.focused) {
			return c.wrap(c.focused)
		}
		return goja.Null()
	})
	c.cssInstallRootSheets(shadow) // styleSheets, adoptedStyleSheets (css_hooks.go)
}

func htmlString(v goja.Value) string {
	if goja.IsNull(v) {
		return ""
	}
	return v.String()
}

func nsAttr(v goja.Value) string {
	if isNullish(v) {
		return ""
	}
	switch v.String() {
	case "http://www.w3.org/1999/xlink":
		return "xlink"
	case "http://www.w3.org/XML/1998/namespace":
		return "xml"
	case "http://www.w3.org/2000/xmlns/":
		return "xmlns"
	case "":
		return ""
	}
	return v.String()
}

func qualifiedAttrName(a html.Attribute) string {
	switch a.Namespace {
	case "xlink", "xml", "xmlns":
		if a.Namespace == "xmlns" && a.Key == "xmlns" {
			return "xmlns"
		}
		return a.Namespace + ":" + a.Key
	}
	return a.Key
}

func (c *Context) setInnerHTML(n *html.Node, markup string) {
	target := n
	if isTag(n, "template") {
		if f := c.templateContent[n]; f != nil {
			target = f
		}
	}
	ctxNode := n
	if n.Type != html.ElementNode {
		ctxNode = newElement("body", "")
	}
	nodes := c.parseFragment(markup, ctxNode)
	c.replaceChildren(target, nodes)
}

func (c *Context) insertAdjacent(n *html.Node, pos string, node *html.Node) bool {
	switch pos {
	case "beforebegin":
		if n.Parent == nil {
			return false
		}
		c.insertBefore(n.Parent, node, n)
	case "afterbegin":
		c.insertBefore(n, node, n.FirstChild)
	case "beforeend":
		c.insertBefore(n, node, nil)
	case "afterend":
		if n.Parent == nil {
			return false
		}
		c.insertBefore(n.Parent, node, n.NextSibling)
	default:
		c.throwDOM("SyntaxError", "The value provided ('"+pos+"') is not one of 'beforeBegin', 'afterBegin', 'beforeEnd', or 'afterEnd'.")
	}
	return true
}

// ---------------------------------------------------------------------------
// Attr and NamedNodeMap

func (c *Context) installAttr(node *class) {
	vm := c.vm
	attrCls := c.defineClass("Attr", node, nil)
	owner := func(this goja.Value) (*html.Node, string) {
		o, _ := this.(*goja.Object)
		n := c.attrOwners[o]
		name := c.attrNamesOf[o]
		return n, name
	}
	attrCls.getter("name", func(this goja.Value) goja.Value { _, name := owner(this); return vm.ToValue(name) })
	attrCls.getter("localName", func(this goja.Value) goja.Value {
		o, _ := this.(*goja.Object)
		if _, _, _, local, ok := c.attrObjectParts(o); ok {
			return vm.ToValue(local)
		}
		_, name := owner(this)
		if i := strings.IndexByte(name, ':'); i >= 0 {
			return vm.ToValue(name[i+1:])
		}
		return vm.ToValue(name)
	})
	attrCls.getter("nodeName", func(this goja.Value) goja.Value { _, name := owner(this); return vm.ToValue(name) })
	attrCls.getter("nodeType", func(this goja.Value) goja.Value { return vm.ToValue(2) })
	attrCls.getter("namespaceURI", func(this goja.Value) goja.Value {
		o, _ := this.(*goja.Object)
		ns, _, _, _, _ := c.attrObjectParts(o)
		return c.strOrNull(ns, ns != "")
	})
	attrCls.getter("prefix", func(this goja.Value) goja.Value {
		o, _ := this.(*goja.Object)
		_, prefix, has, _, _ := c.attrObjectParts(o)
		return c.strOrNull(prefix, has)
	})
	attrCls.getter("specified", func(this goja.Value) goja.Value { return vm.ToValue(true) })
	attrCls.getter("ownerDocument", func(this goja.Value) goja.Value {
		o, _ := this.(*goja.Object)
		if n := c.attrOwners[o]; n != nil {
			return c.wrap(c.ownerDocument(n))
		}
		if d := c.attrDocs[o]; d != nil {
			return c.wrap(d)
		}
		return c.wrap(c.doc)
	})
	attrCls.getter("ownerElement", func(this goja.Value) goja.Value {
		n, name := owner(this)
		if n == nil || !hasAttr(n, name) {
			return goja.Null()
		}
		return c.wrap(n)
	})
	valGet := func(this goja.Value) goja.Value {
		o, _ := this.(*goja.Object)
		n, name := owner(this)
		if n != nil {
			if v, ok := getAttrQName(n, name); ok {
				return vm.ToValue(v)
			}
		}
		return vm.ToValue(c.attrValues[o])
	}
	valSet := func(this goja.Value, v goja.Value) {
		o, _ := this.(*goja.Object)
		n, name := owner(this)
		if n != nil && hasAttr(n, name) {
			c.setAttribute(n, name, v.String())
			return
		}
		if n != nil {
			for i, a := range n.Attr {
				if a.Namespace != "" && qualifiedAttrName(a) == name {
					old := a.Val
					n.Attr[i].Val = v.String()
					c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: attrLocalName(a), oldValue: &old})
					return
				}
			}
		}
		c.attrValues[o] = v.String()
	}
	attrCls.accessor("value", valGet, valSet)
	attrCls.accessor("nodeValue", valGet, valSet)
	attrCls.accessor("textContent", valGet, valSet)
	// Attr nodes are not tree nodes: cloning copies the name and value into
	// a new Attr of the same document, with no owner element.
	attrCls.method("cloneNode", func(call goja.FunctionCall) goja.Value {
		o, _ := call.This.(*goja.Object)
		if o == nil {
			c.throwType("Illegal invocation")
		}
		if _, ok := c.attrNamesOf[o]; !ok {
			c.throwType("Illegal invocation")
		}
		cl := c.classes["Attr"].instance()
		c.attrNamesOf[cl] = c.attrNamesOf[o]
		c.attrValues[cl] = valGet(o).String()
		d := c.attrDocs[o]
		if n := c.attrOwners[o]; n != nil {
			d = c.ownerDocument(n)
		}
		if d != nil && d != c.doc {
			c.attrDocs[cl] = d
		}
		return cl
	})

	nnm := c.defineClass("NamedNodeMap", nil, nil)
	nnm.method("item", func(call goja.FunctionCall) goja.Value {
		n := c.nnmOwner(call.This)
		i := int(call.Argument(0).ToInteger())
		if i < 0 || i >= len(n.Attr) {
			return goja.Null()
		}
		return c.attrNode(n, qualifiedAttrName(n.Attr[i]))
	})
	nnm.method("getNamedItem", func(call goja.FunctionCall) goja.Value {
		n := c.nnmOwner(call.This)
		name := c.attrName(n, argString(call, 0))
		if !hasAttr(n, name) {
			return goja.Null()
		}
		return c.attrNode(n, name)
	})
	nnm.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(c.nnmOwner(this).Attr)) })
	nnm.method("getNamedItemNS", func(call goja.FunctionCall) goja.Value {
		n := c.nnmOwner(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return c.attrNode(n, qualifiedAttrName(a))
			}
		}
		return goja.Null()
	})
	nnm.method("removeNamedItemNS", func(call goja.FunctionCall) goja.Value {
		n := c.nnmOwner(call.This)
		ns := nsAttr(call.Argument(0))
		local := argString(call, 1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				name := qualifiedAttrName(a)
				o := c.attrNode(n, name)
				c.removeAttribute(n, name)
				return o
			}
		}
		c.throwDOM("NotFoundError", "Failed to execute 'removeNamedItemNS' on 'NamedNodeMap': No item with name '"+local+"' was found.")
		return nil
	})
	nnm.method("removeNamedItem", func(call goja.FunctionCall) goja.Value {
		n := c.nnmOwner(call.This)
		name := c.attrName(n, argString(call, 0))
		if !hasAttr(n, name) {
			c.throwDOM("NotFoundError", "No item with name '"+name+"' was found.")
		}
		a := c.attrNode(n, name)
		val := attr(n, name)
		c.removeAttribute(n, name)
		c.detachAttr(n, name, a.(*goja.Object), val)
		return a
	})
	setNamed := func(call goja.FunctionCall) goja.Value {
		return c.setAttrNode(c.nnmOwner(call.This), call.Argument(0))
	}
	nnm.method("setNamedItem", setNamed)
	nnm.method("setNamedItemNS", setNamed)
	impl := c.defineClass("DOMImplementation", nil, nil)
	impl.method("createDocumentType", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 3 {
			c.throwType("Failed to execute 'createDocumentType' on 'DOMImplementation': 3 arguments required, but only %d present.", len(call.Arguments))
		}
		name := call.Argument(0).String()
		if strings.ContainsAny(name, " \t\n\f\r>\x00") {
			c.throwDOM("InvalidCharacterError", "Failed to execute 'createDocumentType' on 'DOMImplementation': The qualified name provided ('"+name+"') contains the invalid character.")
		}
		dt := &html.Node{Type: html.DoctypeNode, Data: name}
		dt.Attr = []html.Attribute{{Key: "public", Val: call.Argument(1).String()}, {Key: "system", Val: call.Argument(2).String()}}
		return c.wrap(dt)
	})
}

func (c *Context) nnmOwner(this goja.Value) *html.Node {
	o, _ := this.(*goja.Object)
	if n := c.nnmOwners[o]; n != nil {
		return n
	}
	c.throwType("Illegal invocation")
	return nil
}

type namedNodeMap struct {
	c *Context
	n *html.Node
}

func (m *namedNodeMap) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil {
		if i >= 0 && i < len(m.n.Attr) {
			return m.c.attrNode(m.n, qualifiedAttrName(m.n.Attr[i]))
		}
		return nil
	}
	if hasAttr(m.n, key) {
		return m.c.attrNode(m.n, key)
	}
	return nil
}
func (m *namedNodeMap) Set(string, goja.Value) bool { return false }
func (m *namedNodeMap) Has(key string) bool         { return m.Get(key) != nil }
func (m *namedNodeMap) Delete(string) bool          { return false }
func (m *namedNodeMap) Keys() []string {
	keys := make([]string, len(m.n.Attr))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) namedNodeMap(n *html.Node) goja.Value {
	if v := c.nnms[n]; v != nil {
		return v
	}
	o := c.vm.NewDynamicObject(&namedNodeMap{c: c, n: n})
	_ = o.SetPrototype(c.classes["NamedNodeMap"].proto)
	c.nnms[n] = o
	c.nnmOwners[o] = n
	return o
}

// setAttrNode implements DOM "set an attribute" with an Attr object
// (setAttributeNode, setNamedItem): it returns the Attr it replaced.
func (c *Context) setAttrNode(n *html.Node, v goja.Value) goja.Value {
	a, _ := v.(*goja.Object)
	name, ok := c.attrNamesOf[a]
	if a == nil || !ok {
		c.throwType("parameter 1 is not of type 'Attr'.")
	}
	if owner := c.attrOwners[a]; owner != nil {
		if owner != n {
			c.throwDOM("InUseAttributeError", "The node provided is an attribute node that is already an attribute of another Element; attribute nodes must be explicitly cloned.")
		}
		return a
	}
	val := c.attrValues[a]
	oldVal, had := getAttr(n, name)
	var old *goja.Object
	if had {
		old = c.attrNode(n, name).(*goja.Object)
	}
	c.setAttribute(n, name, val)
	if old != nil {
		c.detachAttr(n, name, old, oldVal) // keeps the value it had
	}
	c.attrNodes[attrKey{n, name}] = a
	c.attrOwners[a] = n
	delete(c.attrDocs, a)
	if old == nil {
		return goja.Null()
	}
	return old
}

// detachAttr turns the Attr a of n into a standalone one holding val, which
// keeps its node document.
func (c *Context) detachAttr(n *html.Node, name string, a *goja.Object, val string) {
	c.attrValues[a] = val
	c.attrNamesOf[a] = name
	if d := c.ownerDocument(n); d != c.doc {
		c.attrDocs[a] = d
	} else {
		delete(c.attrDocs, a)
	}
	if c.attrNodes[attrKey{n, name}] == a {
		delete(c.attrNodes, attrKey{n, name})
	}
	delete(c.attrOwners, a)
}

func (c *Context) attrNode(n *html.Node, name string) goja.Value {
	key := attrKey{n, name}
	if o := c.attrNodes[key]; o != nil {
		return o
	}
	o := c.classes["Attr"].instance()
	c.attrNodes[key] = o
	c.attrOwners[o] = n
	c.attrNamesOf[o] = name
	return o
}

// ---------------------------------------------------------------------------
// Document

func (c *Context) installDocument(document *class) {
	vm := c.vm
	docOf := func(this goja.Value) *html.Node {
		n := c.thisNode(this)
		if !c.isDocument(n) {
			c.throwType("Illegal invocation")
		}
		return n
	}
	document.getter("documentElement", func(this goja.Value) goja.Value { return c.wrap(documentElement(docOf(this))) })
	document.getter("head", func(this goja.Value) goja.Value { return c.wrap(docHead(docOf(this))) })
	document.accessor("body", func(this goja.Value) goja.Value { return c.wrap(docBody(docOf(this))) },
		func(this goja.Value, v goja.Value) {
			d := docOf(this)
			nb := c.nodeArg(v)
			if !isNullish(v) && (nb == nil || nb.Type != html.ElementNode || nb.Namespace != "") {
				c.throwType("Failed to set the 'body' property on 'Document': Failed to convert value to 'HTMLElement'.")
			}
			if nb == nil || !isTag(nb, "body", "frameset") {
				c.throwDOM("HierarchyRequestError", "The new body element is of type '"+nodeNameOrNull(nb)+"'. It must be either a 'BODY' or 'FRAMESET' element.")
			}
			de := documentElement(d)
			if de == nil {
				c.throwDOM("HierarchyRequestError", "No document element.")
			}
			if old := docBody(d); old != nil {
				if old == nb {
					return
				}
				next := old.NextSibling
				c.removeNode(old)
				c.insertBefore(de, nb, next)
				return
			}
			c.appendChild(de, nb)
		})
	document.accessor("title", func(this goja.Value) goja.Value {
		return vm.ToValue(c.titleOf(docOf(this)))
	}, func(this goja.Value, v goja.Value) {
		d := docOf(this)
		t := findFirst(d, func(n *html.Node) bool { return isTag(n, "title") || (n.Namespace == "svg" && n.Data == "title") })
		if t == nil {
			head := docHead(d)
			if head == nil {
				return
			}
			t = newElement("title", "")
			c.appendChild(head, t)
		}
		c.setTextContent(t, v.String())
	})
	document.getter("URL", func(this goja.Value) goja.Value { return vm.ToValue(c.docURL(docOf(this))) })
	document.getter("documentURI", func(this goja.Value) goja.Value { return vm.ToValue(c.docURL(docOf(this))) })
	document.accessor("location", func(this goja.Value) goja.Value {
		if docOf(this) == c.doc {
			return c.location
		}
		return goja.Null()
	}, func(this goja.Value, v goja.Value) {
		_ = c.location.Set("href", v)
	})
	document.accessor("domain", func(this goja.Value) goja.Value {
		if c.docDomain != "" {
			return vm.ToValue(c.docDomain)
		}
		return vm.ToValue(c.url.Hostname())
	}, func(this goja.Value, v goja.Value) {
		host := c.url.Hostname()
		if c.docDomain != "" {
			host = c.docDomain
		}
		val := strings.ToLower(v.String())
		if val == host {
			return
		}
		if val == "" || net.ParseIP(host) != nil || !strings.Contains(val, ".") || !strings.HasSuffix(host, "."+val) {
			c.throwDOM("SecurityError", "Failed to set the 'domain' property on 'Document': '"+v.String()+"' is not a suffix of '"+host+"'.")
		}
		c.docDomain = val
	})
	document.getter("prerendering", func(this goja.Value) goja.Value { return vm.ToValue(false) })
	// Obsolete color attributes reflect the body element's attributes.
	for prop, at := range map[string]string{"fgColor": "text", "linkColor": "link", "vlinkColor": "vlink", "alinkColor": "alink", "bgColor": "bgcolor"} {
		at := at
		document.accessor(prop, func(this goja.Value) goja.Value {
			if b := docBody(docOf(this)); b != nil && isTag(b, "body") {
				return vm.ToValue(attr(b, at))
			}
			return vm.ToValue("")
		}, func(this goja.Value, v goja.Value) {
			if b := docBody(docOf(this)); b != nil && isTag(b, "body") {
				c.setAttribute(b, at, htmlString(v))
			}
		})
	}
	document.getter("referrer", func(this goja.Value) goja.Value { return vm.ToValue(c.referrer) })
	document.accessor("cookie", func(this goja.Value) goja.Value { return vm.ToValue(c.getCookie()) },
		func(this goja.Value, v goja.Value) { c.setCookie(v.String()) })
	document.getter("lastModified", func(this goja.Value) goja.Value {
		return vm.ToValue(c.timeOrigin.Format("01/02/2006 15:04:05"))
	})
	document.getter("readyState", func(this goja.Value) goja.Value {
		if docOf(this) != c.doc {
			return vm.ToValue("complete")
		}
		return vm.ToValue(c.readyState)
	})
	document.getter("compatMode", func(this goja.Value) goja.Value {
		d := docOf(this)
		if c.xmlDocs[d] {
			return vm.ToValue("CSS1Compat")
		}
		for ch := d.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode {
				return vm.ToValue("CSS1Compat")
			}
		}
		return vm.ToValue("BackCompat")
	})
	for _, name := range []string{"characterSet", "charset", "inputEncoding"} {
		document.getter(name, func(this goja.Value) goja.Value { return vm.ToValue(c.documentCharset(docOf(this))) }) // encoding.go
	}
	document.getter("contentType", func(this goja.Value) goja.Value {
		if t := c.docContentTypes[docOf(this)]; t != "" {
			return vm.ToValue(t)
		}
		if c.xmlDocs[docOf(this)] {
			return vm.ToValue("application/xml")
		}
		return vm.ToValue("text/html")
	})
	document.getter("doctype", func(this goja.Value) goja.Value {
		for ch := docOf(this).FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode {
				return c.wrap(ch)
			}
		}
		return goja.Null()
	})
	document.getter("defaultView", func(this goja.Value) goja.Value {
		if docOf(this) == c.doc && !c.disposed { // a discarded document has none
			return c.window
		}
		return goja.Null()
	})
	document.getter("activeElement", func(this goja.Value) goja.Value {
		d := docOf(this)
		if c.focused != nil && rootOf(c.focused) == d {
			return c.wrap(c.focused)
		}
		// Focus inside a shadow tree is reported as the host.
		if c.focused != nil {
			for r := rootOf(c.focused); c.shadowHosts[r] != nil; r = rootOf(c.shadowHosts[r]) {
				if rootOf(c.shadowHosts[r]) == d {
					return c.wrap(c.shadowHosts[r])
				}
			}
		}
		return c.wrap(docBody(d))
	})
	document.getter("visibilityState", func(this goja.Value) goja.Value { return vm.ToValue("visible") })
	document.getter("hidden", func(this goja.Value) goja.Value { return vm.ToValue(false) })
	document.getter("fullscreenElement", func(this goja.Value) goja.Value { return goja.Null() })
	document.getter("fullscreenEnabled", func(this goja.Value) goja.Value { return vm.ToValue(false) })
	document.getter("pointerLockElement", func(this goja.Value) goja.Value { return goja.Null() })
	document.getter("scrollingElement", func(this goja.Value) goja.Value { return c.wrap(documentElement(docOf(this))) })
	document.getter("currentScript", func(this goja.Value) goja.Value {
		if c.currentScript == nil || docOf(this) != c.doc { // only the running script's document has one
			return goja.Null()
		}
		return c.wrap(c.currentScript)
	})
	document.accessor("designMode", func(this goja.Value) goja.Value { return vm.ToValue(c.designMode) },
		func(this goja.Value, v goja.Value) {
			if s := strings.ToLower(v.String()); s == "on" || s == "off" {
				c.designMode = s
			}
		})
	document.accessor("dir", func(this goja.Value) goja.Value { return vm.ToValue(attr(documentElement(docOf(this)), "dir")) },
		func(this goja.Value, v goja.Value) {
			if de := documentElement(docOf(this)); de != nil {
				c.setAttribute(de, "dir", v.String())
			}
		})
	c.cssInstallRootSheets(document) // styleSheets, adoptedStyleSheets (css_hooks.go)
	collection := func(name string, pred func(n *html.Node) bool) {
		document.getter(name, func(this goja.Value) goja.Value {
			d := docOf(this)
			key := name
			if key == "plugins" {
				key = "embeds" // the spec makes plugins return the embeds collection
			}
			if v := c.docCollections[d][key]; v != nil {
				return v
			}
			v := c.liveCollection(func() []*html.Node { return findAll(d, pred) })
			if c.docCollections[d] == nil {
				c.docCollections[d] = map[string]goja.Value{}
			}
			c.docCollections[d][key] = v
			return v
		})
	}
	collection("forms", func(n *html.Node) bool { return isTag(n, "form") })
	collection("images", func(n *html.Node) bool { return isTag(n, "img") })
	collection("links", func(n *html.Node) bool { return isTag(n, "a", "area") && hasAttr(n, "href") })
	collection("anchors", func(n *html.Node) bool { return isTag(n, "a") && hasAttr(n, "name") })
	collection("scripts", func(n *html.Node) bool { return isTag(n, "script") })
	collection("embeds", func(n *html.Node) bool { return isTag(n, "embed") })
	collection("plugins", func(n *html.Node) bool { return isTag(n, "embed") })
	collection("applets", func(n *html.Node) bool { return false })
	document.getter("all", func(this goja.Value) goja.Value {
		d := docOf(this)
		if v := c.docCollections[d]["all"]; v != nil {
			return v
		}
		v := c.newList("HTMLAllCollection", true, true, func() []*html.Node {
			return findAll(d, func(n *html.Node) bool { return n.Type == html.ElementNode })
		})
		if c.docCollections[d] == nil {
			c.docCollections[d] = map[string]goja.Value{}
		}
		c.docCollections[d]["all"] = v
		return v
	})
	document.getter("implementation", func(this goja.Value) goja.Value {
		if c.domImpl == nil {
			c.domImpl = c.classes["DOMImplementation"].instance()
		}
		return c.domImpl
	})
	document.getter("fonts", func(this goja.Value) goja.Value {
		if c.fonts == nil {
			v, _ := vm.RunString(`({ready: Promise.resolve(), status: "loaded", check(){return true}, load(){return Promise.resolve([])}, add(){}, delete(){}, has(){return false}, forEach(){}, addEventListener(){}, removeEventListener(){}, size: 0})`)
			c.fonts = v
		}
		return c.fonts
	})

	document.method("createElement", func(call goja.FunctionCall) goja.Value {
		name := argString(call, 0)
		c.validateElementName(name)
		d := docOf(call.This)
		ns := ""
		if c.xmlDocs[d] {
			ns = "\x00xml"
		}
		var n *html.Node
		if ns == "" {
			n = newElement(name, "")
		} else {
			n = &html.Node{Type: html.ElementNode, Data: name}
			if c.docContentTypes[d] != "application/xhtml+xml" {
				n.Namespace = "\x00none" // DOM: null unless an XHTML document
			}
		}
		if d != c.doc {
			c.nodeDocs[n] = d
		}
		if isTag(n, "template") {
			c.templateContent[n] = c.newTemplateContent(n)
		}
		is := ""
		if o, ok := call.Argument(1).(*goja.Object); ok {
			if v := o.Get("is"); v != nil && !goja.IsUndefined(v) {
				is = v.String()
			}
		}
		if ns != "" {
			return c.createdElement(n)
		}
		return c.wrap(c.createElementFor(d, n, is, true))
	})
	document.method("createElementNS", func(call goja.FunctionCall) goja.Value {
		ns := nsFromURI(nsArg(call.Argument(0)))
		qname := argString(call, 1)
		c.validateName(qname)
		var n *html.Node
		if ns == "" && nsArg(call.Argument(0)) == nsHTML {
			// No lowercasing: createElementNS(HTML, "DIV") is an unknown element.
			n = &html.Node{Type: html.ElementNode, Data: qname, DataAtom: atom.Lookup([]byte(qname))}
		} else if ns == "" {
			n = &html.Node{Type: html.ElementNode, Data: qname, Namespace: "\x00none"}
		} else {
			n = &html.Node{Type: html.ElementNode, Data: qname, Namespace: ns, DataAtom: atom.Lookup([]byte(qname))}
		}
		if isTag(n, "template") {
			c.templateContent[n] = c.newTemplateContent(n)
		}
		return c.createdElement(n)
	})
	document.method("createTextNode", func(call goja.FunctionCall) goja.Value {
		return c.wrap(c.createdIn(docOf(call.This), newText(argString(call, 0))))
	})
	document.method("createComment", func(call goja.FunctionCall) goja.Value {
		return c.wrap(c.createdIn(docOf(call.This), &html.Node{Type: html.CommentNode, Data: argString(call, 0)}))
	})
	document.method("createCDATASection", func(call goja.FunctionCall) goja.Value {
		if d := docOf(call.This); !c.xmlDocs[d] && !c.plainDocs[d] {
			c.throwDOM("NotSupportedError", "This operation is not supported for HTML documents.")
		}
		if strings.Contains(argString(call, 0), "]]>") {
			c.throwDOM("InvalidCharacterError", "String cannot contain ']]>' since it is used as the ending delimiter of CDATA sections.")
		}
		n := c.createdIn(docOf(call.This), newText(argString(call, 0)))
		c.cdata[n] = true
		return c.wrap(n)
	})
	document.method("createProcessingInstruction", func(call goja.FunctionCall) goja.Value {
		target := argString(call, 0)
		c.validateName(target)
		data := argString(call, 1)
		if strings.Contains(data, "?>") {
			c.throwDOM("InvalidCharacterError", "The data provided contains '?>'.")
		}
		n := c.createdIn(docOf(call.This), &html.Node{Type: html.RawNode, Data: data})
		c.piTarget[n] = target
		return c.wrap(n)
	})
	document.method("createDocumentFragment", func(call goja.FunctionCall) goja.Value {
		return c.wrap(c.createdIn(docOf(call.This), c.newFragment()))
	})
	document.method("createAttribute", func(call goja.FunctionCall) goja.Value {
		name := argString(call, 0)
		c.validateAttrName(name)
		o := c.classes["Attr"].instance()
		d := docOf(call.This)
		if c.isHTMLDoc(d) {
			name = strings.ToLower(name)
		}
		c.attrNamesOf[o] = name
		if d != c.doc {
			c.attrDocs[o] = d
		}
		return o
	})
	document.method("createEvent", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			c.throwType("Failed to execute 'createEvent' on 'Document': 1 argument required, but only 0 present.")
		}
		return c.createEvent(argString(call, 0)) // js_events.go
	})
	document.method("importNode", func(call goja.FunctionCall) goja.Value {
		n := c.anyNodeParam(call, 0, "importNode", "Document") // membrane.go
		if c.isDocument(n) {
			c.throwDOM("NotSupportedError", "The node provided is a document, which may not be imported.")
		}
		deep := call.Argument(1)
		if o, ok := deep.(*goja.Object); ok {
			deep = o.Get("deep")
		}
		return c.wrap(c.cloneInto(n, deep != nil && deep.ToBoolean(), docOf(call.This)))
	})
	document.method("adoptNode", func(call goja.FunctionCall) goja.Value {
		d := docOf(call.This)
		if a, ok := call.Argument(0).(*goja.Object); ok {
			if _, isAttr := c.attrNamesOf[a]; isAttr && c.nodes[a] == nil {
				if owner := c.attrOwners[a]; owner != nil {
					name := c.attrNamesOf[a]
					val := attr(owner, name)
					c.removeAttribute(owner, name)
					c.detachAttr(owner, name, a, val)
				}
				if d != c.doc {
					c.attrDocs[a] = d
				} else {
					delete(c.attrDocs, a)
				}
				return a
			}
		}
		if src, fn := c.foreignNode(call.Argument(0)); fn != nil { // membrane.go
			c.adoptForeignNode(src, fn, d)
			return call.Argument(0)
		}
		n := c.nodeParam(call, 0, "adoptNode", "Document")
		if c.isDocument(n) {
			c.throwDOM("NotSupportedError", "The node provided is a document, which may not be adopted.")
		}
		if c.shadowHosts[n] != nil {
			c.throwDOM("HierarchyRequestError", "The node provided is a shadow root, which may not be adopted.")
		}
		c.ceScope(func() {
			c.removeNode(n)
			c.adopt(n, d)
			if d != c.doc {
				c.nodeDocs[n] = d
			} else {
				delete(c.nodeDocs, n)
			}
		})
		return call.Argument(0)
	})
	document.method("getElementsByName", func(call goja.FunctionCall) goja.Value {
		name := argString(call, 0)
		d := docOf(call.This)
		return c.newList("NodeList", true, false, func() []*html.Node {
			return findAll(d, func(n *html.Node) bool { return n.Namespace == "" && attr(n, "name") == name })
		})
	})
	document.method("elementFromPoint", func(call goja.FunctionCall) goja.Value {
		return c.wrap(c.hitTest(call.Argument(0).ToFloat(), call.Argument(1).ToFloat()))
	})
	document.method("elementsFromPoint", func(call goja.FunctionCall) goja.Value {
		n := c.hitTest(call.Argument(0).ToFloat(), call.Argument(1).ToFloat())
		var out []goja.Value
		for ; n != nil && n.Type == html.ElementNode; n = n.Parent {
			out = append(out, c.wrap(n))
		}
		return c.array(out)
	})
	document.method("hasFocus", func(call goja.FunctionCall) goja.Value { return vm.ToValue(c.documentHasFocus(docOf(call.This))) })
	document.method("write", func(call goja.FunctionCall) goja.Value {
		var sb strings.Builder
		for _, a := range call.Arguments {
			sb.WriteString(a.String())
		}
		c.documentWrite(docOf(call.This), sb.String())
		return goja.Undefined()
	})
	document.method("writeln", func(call goja.FunctionCall) goja.Value {
		var sb strings.Builder
		for _, a := range call.Arguments {
			sb.WriteString(a.String())
		}
		sb.WriteString("\n")
		c.documentWrite(docOf(call.This), sb.String())
		return goja.Undefined()
	})
	document.method("open", func(call goja.FunctionCall) goja.Value {
		c.documentOpen(docOf(call.This))
		return call.This
	})
	document.method("close", func(call goja.FunctionCall) goja.Value {
		c.documentClose(docOf(call.This))
		return goja.Undefined()
	})
	document.method("execCommand", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	document.method("queryCommandSupported", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	document.method("queryCommandEnabled", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	document.method("queryCommandState", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	document.method("exitFullscreen", func(call goja.FunctionCall) goja.Value { return c.resolvedPromise(goja.Undefined()) })
	document.method("exitPointerLock", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	document.method("getAnimations", func(call goja.FunctionCall) goja.Value { return vm.NewArray() })
	document.method("startViewTransition", func(call goja.FunctionCall) goja.Value {
		if fn, ok := goja.AssertFunction(call.Argument(0)); ok {
			_, _ = fn(goja.Undefined())
		}
		v, _ := vm.RunString(`({finished: Promise.resolve(), ready: Promise.resolve(), updateCallbackDone: Promise.resolve(), skipTransition(){}})`)
		return v
	})
}

func nsArg(v goja.Value) string {
	if isNullish(v) {
		return ""
	}
	return v.String()
}

func nodeNameOrNull(n *html.Node) string {
	if n == nil {
		return "null"
	}
	return nodeName(n)
}

func (c *Context) titleOf(d *html.Node) string {
	de := documentElement(d)
	var t *html.Node
	if de != nil && de.Namespace == "svg" {
		t = childTag(de, "title")
	}
	if t == nil {
		t = findFirst(d, func(n *html.Node) bool { return isTag(n, "title") })
	}
	if t == nil {
		return ""
	}
	return strings.Join(strings.Fields(textContent(t)), " ")
}

func (c *Context) documentTitle() string { return c.titleOf(c.doc) }

func (c *Context) docURL(d *html.Node) string {
	if d == c.doc {
		return c.url.String()
	}
	if u, ok := c.fx().docURLs[d]; ok { // membrane.go
		return u
	}
	return "about:blank"
}

func (c *Context) createdElement(n *html.Node) goja.Value {
	if n.Namespace == "\x00xml" || n.Namespace == "\x00none" {
		n.Namespace = "\x00none"
	}
	if n.Namespace == "" {
		return c.wrap(c.createElementFor(c.ownerDocument(n), n, "", true))
	}
	return c.wrap(n)
}

// ---------------------------------------------------------------------------
// document.write / open / close

func (c *Context) documentWrite(d *html.Node, markup string) {
	if d != c.doc {
		return
	}
	c.checkDynamicMarkup("write")
	if c.scriptParser != nil {
		c.scriptParserWrite(markup) // after document.open() (docwrite.go)
		return
	}
	if c.parsing && c.parserWrite(markup) {
		return
	}
	if c.ignoreDestructiveWrites > 0 {
		return // an async or dynamic external script can't wipe the document
	}
	if c.readyState == "loading" && c.currentScript != nil && c.currentScript.Parent != nil {
		// Insert the markup right after the running script, like the parser would.
		parent := c.currentScript.Parent
		nodes := c.parseFragment(markup, parent)
		for _, n := range nodes {
			c.unmarkScripts(n)
		}
		f := c.newFragment()
		for _, n := range nodes {
			f.AppendChild(n)
		}
		ref := c.currentScript.NextSibling
		for ref != nil && c.writtenAfter[ref] {
			ref = ref.NextSibling
		}
		for _, n := range nodes {
			c.writtenAfter[n] = true
		}
		c.writeDepth++
		c.insertBefore(parent, f, ref)
		c.writeDepth--
		return
	}
	// Without an active parser, write implies open().
	c.documentOpen(d)
	if c.scriptParser != nil {
		c.scriptParserWrite(markup)
	}
}

func (c *Context) unmarkScripts(n *html.Node) {
	if isTag(n, "script") {
		delete(c.startedScripts, n)
	}
	walkDescendants(n, func(d *html.Node) bool {
		if isTag(d, "script") {
			delete(c.startedScripts, d)
		}
		return true
	})
}

// installPutForwards gives the DOMTokenList attributes their
// [PutForwards=value] setters (el.classList = "a b" sets the attribute),
// and SVGAElement its relList.
func (c *Context) installPutForwards() {
	if a := c.classes["SVGAElement"]; a != nil {
		a.getter("relList", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "rel") })
	}
	_, err := c.vm.RunString(`(() => {
  const list = [['Element', 'classList'], ['Element', 'part'], ['HTMLLinkElement', 'relList'],
    ['HTMLLinkElement', 'sizes'], ['HTMLLinkElement', 'blocking'], ['HTMLScriptElement', 'blocking'],
    ['HTMLStyleElement', 'blocking'], ['HTMLAnchorElement', 'relList'], ['HTMLAreaElement', 'relList'],
    ['HTMLFormElement', 'relList'], ['HTMLOutputElement', 'htmlFor'], ['HTMLIFrameElement', 'sandbox'],
    ['SVGAElement', 'relList']];
  for (const [name, prop] of list) {
    const C = globalThis[name];
    if (!C) continue;
    const d = Object.getOwnPropertyDescriptor(C.prototype, prop);
    if (!d || !d.get || d.set) continue;
    const set = Object.getOwnPropertyDescriptor({ set [prop](v) { this[prop].value = v; } }, prop).set;
    Object.defineProperty(C.prototype, prop, { get: d.get, set, enumerable: d.enumerable, configurable: true });
  }
})()`)
	if err != nil {
		panic(err)
	}
}
