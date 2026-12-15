package browser

import (
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Shadow DOM: attaching shadow roots (DOM §4.2.2.2), declarative shadow
// roots (HTML §4.12.3), serialization with shadow roots and slots.

type shadowInfo struct {
	delegatesFocus bool
	clonable       bool
	serializable   bool
	declarative    bool
	manualSlots    bool
	// availableToInternals: attached while the host was a custom element
	// (or declaratively), so ElementInternals.shadowRoot reveals it.
	availableToInternals bool
}

type shadowInit struct {
	mode                                                string
	delegatesFocus, clonable, serializable, manualSlots bool
	declarative                                         bool
}

var validShadowHosts = map[string]bool{"article": true, "aside": true, "blockquote": true, "body": true, "div": true,
	"footer": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true, "main": true,
	"nav": true, "p": true, "section": true, "span": true}

func (c *Context) shadowOf(root *html.Node) *shadowInfo {
	if c.shadowInfos == nil {
		c.shadowInfos = map[*html.Node]*shadowInfo{}
	}
	si := c.shadowInfos[root]
	if si == nil {
		si = &shadowInfo{}
		c.shadowInfos[root] = si
	}
	return si
}

// attachShadowRoot implements "attach a shadow root". It returns the error
// message of the NotSupportedError to throw, if any.
func (c *Context) attachShadowRoot(host *html.Node, init shadowInit) (*html.Node, string) {
	if host.Type != html.ElementNode || host.Namespace != "" {
		return nil, "This element does not support attachShadow"
	}
	_, hasIs := c.ce.isValues[host]
	if !validShadowHosts[host.Data] && !validCustomElementName(host.Data) {
		return nil, "This element does not support attachShadow"
	}
	if validCustomElementName(host.Data) || hasIs {
		if def := c.lookupCustomDef(c.ownerDocument(host), host.Namespace, host.Data, c.ce.isValues[host]); def != nil && def.disableShadow {
			return nil, "attachShadow() is disabled by disabledFeatures static field."
		}
	}
	if cur := c.shadowRoots[host]; cur != nil {
		si := c.shadowOf(cur)
		if !si.declarative || c.shadowModes[cur] != init.mode {
			return nil, "Shadow root cannot be created on a host which already hosts a shadow tree."
		}
		c.replaceChildren(cur, nil)
		si.declarative = false
		return cur, ""
	}
	root := c.newFragment()
	c.shadowRoots[host] = root
	c.shadowHosts[root] = host
	c.shadowModes[root] = init.mode
	si := c.shadowOf(root)
	si.delegatesFocus = init.delegatesFocus
	si.clonable = init.clonable
	si.serializable = init.serializable
	si.manualSlots = init.manualSlots
	si.declarative = init.declarative
	if s := c.customState[host]; s == "precustomized" || s == "custom" || init.declarative {
		si.availableToInternals = true
	}
	return root, ""
}

// attachDeclarativeShadows turns <template shadowrootmode> children into
// their parent's shadow root, throughout the subtree of n (including
// template contents and the new shadow roots). Top-level templates of n
// attach to host (n itself when it is an element).
func (c *Context) attachDeclarativeShadows(n, host *html.Node) {
	if host == nil && n.Type == html.ElementNode {
		host = n
	}
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if isTag(ch, "template") && host != nil && c.shadowRoots[host] == nil {
			mode := strings.ToLower(attr(ch, "shadowrootmode"))
			if mode == "open" || mode == "closed" {
				root, msg := c.attachShadowRoot(host, shadowInit{mode: mode,
					delegatesFocus: hasAttr(ch, "shadowrootdelegatesfocus"),
					clonable:       hasAttr(ch, "shadowrootclonable"),
					serializable:   hasAttr(ch, "shadowrootserializable"),
					declarative:    true})
				if msg == "" {
					src := ch
					if content := c.templateContent[ch]; content != nil {
						src = content
					}
					for x := src.FirstChild; x != nil; {
						nx := x.NextSibling
						src.RemoveChild(x)
						root.AppendChild(x)
						x = nx
					}
					n.RemoveChild(ch)
					c.attachDeclarativeShadows(root, nil)
					ch = next
					continue
				}
			}
		}
		if isTag(ch, "template") {
			if content := c.templateContent[ch]; content != nil {
				c.attachDeclarativeShadows(content, nil)
			}
		}
		if ch.Type == html.ElementNode {
			c.attachDeclarativeShadows(ch, nil)
		}
		ch = next
	}
}

func (c *Context) parseShadowInit(v goja.Value) shadowInit {
	o, ok := v.(*goja.Object)
	if !ok {
		c.throwType("Failed to execute 'attachShadow' on 'Element': parameter 1 is not of type 'ShadowRootInit'.")
	}
	var init shadowInit
	m := o.Get("mode")
	if m == nil || goja.IsUndefined(m) {
		c.throwType("Failed to execute 'attachShadow' on 'Element': Failed to read the 'mode' property from 'ShadowRootInit': Required member is undefined.")
	}
	init.mode = m.String()
	if init.mode != "open" && init.mode != "closed" {
		c.throwType("Failed to execute 'attachShadow' on 'Element': Failed to read the 'mode' property from 'ShadowRootInit': The provided value '%s' is not a valid enum value of type ShadowRootMode.", init.mode)
	}
	b := func(k string) bool { v := o.Get(k); return v != nil && v.ToBoolean() }
	init.delegatesFocus = b("delegatesFocus")
	init.clonable = b("clonable")
	init.serializable = b("serializable")
	if sa := o.Get("slotAssignment"); sa != nil && !goja.IsUndefined(sa) {
		switch sa.String() {
		case "manual":
			init.manualSlots = true
		case "named":
		default:
			c.throwType("Failed to execute 'attachShadow' on 'Element': The provided value '%s' is not a valid enum value of type SlotAssignmentMode.", sa.String())
		}
	}
	return init
}

func (c *Context) installShadowDOM(elem, shadow *class) {
	vm := c.vm
	elem.method("attachShadow", func(call goja.FunctionCall) goja.Value {
		n := c.thisElement(call.This)
		init := c.parseShadowInit(call.Argument(0))
		root, msg := c.attachShadowRoot(n, init)
		if msg != "" {
			c.throwDOM("NotSupportedError", "Failed to execute 'attachShadow' on 'Element': "+msg)
		}
		return c.wrap(root)
	})
	elem.getter("shadowRoot", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if r := c.shadowRoots[n]; r != nil && c.shadowModes[r] == "open" {
			return c.wrap(r)
		}
		return goja.Null()
	})
	assignedSlot := func(this goja.Value) goja.Value {
		n := c.thisNode(this)
		s := c.assignedSlot(n)
		if s == nil {
			return goja.Null()
		}
		// Only slots in open shadow roots are revealed.
		if r := rootOf(s); c.shadowModes[r] != "open" {
			return goja.Null()
		}
		return c.wrap(s)
	}
	elem.getter("assignedSlot", assignedSlot)
	if text := c.classes["Text"]; text != nil {
		text.getter("assignedSlot", assignedSlot) // Slottable
	}

	c.defineHandlerProps(shadow.proto, []string{"slotchange"})
	shadow.getter("host", func(this goja.Value) goja.Value { return c.wrap(c.shadowHosts[c.thisNode(this)]) })
	shadow.getter("mode", func(this goja.Value) goja.Value { return vm.ToValue(c.shadowModes[c.thisNode(this)]) })
	shadow.getter("delegatesFocus", func(this goja.Value) goja.Value {
		return vm.ToValue(c.shadowOf(c.thisNode(this)).delegatesFocus)
	})
	shadow.getter("clonable", func(this goja.Value) goja.Value { return vm.ToValue(c.shadowOf(c.thisNode(this)).clonable) })
	shadow.getter("serializable", func(this goja.Value) goja.Value {
		return vm.ToValue(c.shadowOf(c.thisNode(this)).serializable)
	})
	shadow.getter("slotAssignment", func(this goja.Value) goja.Value {
		if c.shadowOf(c.thisNode(this)).manualSlots {
			return vm.ToValue("manual")
		}
		return vm.ToValue("named")
	})
	shadow.method("getHTML", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.getHTML(c.thisNode(call.This), call.Argument(0)))
	})
}

// getHTML implements Element/ShadowRoot getHTML(options).
func (c *Context) getHTML(n *html.Node, opts goja.Value) string {
	serializable := false
	include := map[*html.Node]bool{}
	if o, ok := opts.(*goja.Object); ok {
		if v := o.Get("serializableShadowRoots"); v != nil {
			serializable = v.ToBoolean()
		}
		if v, ok := o.Get("shadowRoots").(*goja.Object); ok {
			if arr, ok := v.Export().([]any); ok {
				for i := range arr {
					if r := c.nodeArg(v.Get(itoaPos(i))); r != nil {
						include[r] = true
					}
				}
			}
		}
	}
	prev := c.serialShadows
	c.serialShadows = func(host *html.Node) *html.Node {
		r := c.shadowRoots[host]
		if r == nil {
			return nil
		}
		if (serializable && c.shadowOf(r).serializable) || include[r] {
			return r
		}
		return nil
	}
	defer func() { c.serialShadows = prev }()
	var sb strings.Builder
	if n.Type == html.ElementNode {
		c.serializeShadow(&sb, n)
	}
	c.serializeChildren(&sb, n)
	return sb.String()
}

func itoaPos(i int) string { // strconv-free index formatting
	var b [20]byte
	p := len(b)
	for {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
		if i == 0 {
			break
		}
	}
	return string(b[p:])
}

// serializeShadow writes host's shadow root as a declarative template when
// getHTML asked for it.
func (c *Context) serializeShadow(sb *strings.Builder, host *html.Node) {
	if c.serialShadows == nil {
		return
	}
	r := c.serialShadows(host)
	if r == nil {
		return
	}
	si := c.shadowOf(r)
	sb.WriteString(`<template shadowrootmode="`)
	sb.WriteString(c.shadowModes[r])
	sb.WriteByte('"')
	if si.delegatesFocus {
		sb.WriteString(` shadowrootdelegatesfocus=""`)
	}
	if si.serializable {
		sb.WriteString(` shadowrootserializable=""`)
	}
	if si.clonable {
		sb.WriteString(` shadowrootclonable=""`)
	}
	sb.WriteByte('>')
	c.serializeChildren(sb, r)
	sb.WriteString("</template>")
}

// cloneShadow clones a clonable shadow root of host onto the copy.
func (c *Context) cloneShadow(host, copy *html.Node) {
	r := c.shadowRoots[host]
	if r == nil || !c.shadowOf(r).clonable {
		return
	}
	si := c.shadowOf(r)
	nr, msg := c.attachShadowRoot(copy, shadowInit{mode: c.shadowModes[r], delegatesFocus: si.delegatesFocus,
		clonable: true, serializable: si.serializable, manualSlots: si.manualSlots, declarative: si.declarative})
	if msg != "" {
		return
	}
	for ch := r.FirstChild; ch != nil; ch = ch.NextSibling {
		nr.AppendChild(c.cloneNodeTree(ch, true))
	}
}

// ---------------------------------------------------------------------------
// Slots

// slotName returns the name a slottable is assigned by.
func slottableName(n *html.Node) string {
	if n.Type == html.ElementNode {
		return attr(n, "slot")
	}
	return ""
}

func isSlot(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == "slot"
}

// assignedSlot implements "find a slot" for slottable n.
func (c *Context) assignedSlot(n *html.Node) *html.Node {
	if n == nil || (n.Type != html.ElementNode && n.Type != html.TextNode) || n.Parent == nil {
		return nil
	}
	root := c.shadowRoots[n.Parent]
	if root == nil {
		return nil
	}
	if c.shadowOf(root).manualSlots {
		var found *html.Node
		walkDescendants(root, func(s *html.Node) bool {
			if found == nil && isSlot(s) {
				for _, m := range c.manualAssigned[s] {
					if m == n {
						found = s
					}
				}
			}
			return found == nil
		})
		return found
	}
	name := slottableName(n)
	return findFirst(root, func(s *html.Node) bool { return isSlot(s) && attr(s, "name") == name })
}

// slottables implements "find slottables" for slot s.
func (c *Context) slottables(s *html.Node) []*html.Node {
	root := rootOf(s)
	host := c.shadowHosts[root]
	if host == nil {
		return nil
	}
	var out []*html.Node
	if c.shadowOf(root).manualSlots {
		for _, m := range c.manualAssigned[s] {
			if m.Parent == host && c.assignedSlot(m) == s {
				out = append(out, m)
			}
		}
		return out
	}
	for ch := host.FirstChild; ch != nil; ch = ch.NextSibling {
		if (ch.Type == html.ElementNode || ch.Type == html.TextNode) && c.assignedSlot(ch) == s {
			out = append(out, ch)
		}
	}
	return out
}

// flattenedSlottables implements "find flattened slottables".
func (c *Context) flattenedSlottables(s *html.Node) []*html.Node {
	var out []*html.Node
	list := c.slottables(s)
	if len(list) == 0 {
		for ch := s.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode || ch.Type == html.TextNode {
				list = append(list, ch)
			}
		}
	}
	for _, n := range list {
		if isSlot(n) && c.shadowHosts[rootOf(n)] != nil {
			out = append(out, c.flattenedSlottables(n)...)
		} else {
			out = append(out, n)
		}
	}
	return out
}

func (c *Context) installSlots(slot *class) {
	vm := c.vm
	assigned := func(call goja.FunctionCall, elementsOnly bool) goja.Value {
		s := c.thisElement(call.This)
		flatten := false
		if o, ok := call.Argument(0).(*goja.Object); ok {
			if v := o.Get("flatten"); v != nil {
				flatten = v.ToBoolean()
			}
		}
		var list []*html.Node
		if flatten {
			list = c.flattenedSlottables(s)
		} else {
			list = c.slottables(s)
		}
		var out []any
		for _, n := range list {
			if elementsOnly && n.Type != html.ElementNode {
				continue
			}
			out = append(out, c.wrap(n))
		}
		return vm.NewArray(out...)
	}
	slot.method("assignedNodes", func(call goja.FunctionCall) goja.Value { return assigned(call, false) })
	slot.method("assignedElements", func(call goja.FunctionCall) goja.Value { return assigned(call, true) })
	slot.method("assign", func(call goja.FunctionCall) goja.Value {
		s := c.thisElement(call.This)
		if c.manualAssigned == nil {
			c.manualAssigned = map[*html.Node][]*html.Node{}
		}
		var nodes []*html.Node
		seen := map[*html.Node]bool{}
		for _, a := range call.Arguments {
			n := c.nodeArg(a)
			if n == nil || (n.Type != html.ElementNode && n.Type != html.TextNode) {
				c.throwType("Failed to execute 'assign' on 'HTMLSlotElement': The provided value is not of type '(Element or Text)'.")
			}
			if seen[n] {
				continue
			}
			seen[n] = true
			// A node is manually assigned to at most one slot.
			for other, list := range c.manualAssigned {
				if other == s {
					continue
				}
				for i, m := range list {
					if m == n {
						c.manualAssigned[other] = append(list[:i:i], list[i+1:]...)
						break
					}
				}
			}
			nodes = append(nodes, n)
		}
		c.manualAssigned[s] = nodes
		c.mutationVersion++
		if root := rootOf(s); c.shadowHosts[root] != nil {
			c.refreshSlots(root)
		}
		return goja.Undefined()
	})
}
