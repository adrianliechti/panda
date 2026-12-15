package browser

// Glue between the CSS engine and the DOM: element and document accessors,
// mutation hooks, checkVisibility and natives for cssom.js.

import (
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// cssInstallElementSheets defines HTMLLinkElement.sheet, HTMLStyleElement.sheet
// and HTMLStyleElement.disabled.
func (c *Context) cssInstallElementSheets(link, style *class) {
	vm := c.vm
	link.getter("sheet", func(this goja.Value) goja.Value {
		s := c.cssLinkSheet(c.thisElement(this))
		if s == nil {
			return goja.Null()
		}
		return c.cssSheetObject(s)
	})
	// [PutForwards=value] DOMTokenList
	style.accessor("blocking", func(this goja.Value) goja.Value {
		return c.tokenList(c.thisElement(this), "blocking")
	}, func(this goja.Value, v goja.Value) {
		c.setAttribute(c.thisElement(this), "blocking", v.String())
	})
	style.getter("sheet", func(this goja.Value) goja.Value {
		s := c.cssStyleSheetFor(c.thisElement(this))
		if s == nil {
			return goja.Null()
		}
		return c.cssSheetObject(s)
	})
	style.accessor("disabled", func(this goja.Value) goja.Value {
		s := c.cssStyleSheetFor(c.thisElement(this))
		return vm.ToValue(s != nil && s.disabled)
	}, func(this goja.Value, v goja.Value) {
		s := c.cssStyleSheetFor(c.thisElement(this))
		if s != nil && s.disabled != v.ToBoolean() {
			s.disabled = v.ToBoolean()
			c.cssChanged()
		}
	})
}

// cssInstallRootSheets defines styleSheets and adoptedStyleSheets on
// Document or ShadowRoot.
func (c *Context) cssInstallRootSheets(cl *class) {
	cl.getter("styleSheets", func(this goja.Value) goja.Value {
		return c.cssStyleSheets(c.thisNode(this))
	})
	cl.accessor("adoptedStyleSheets", func(this goja.Value) goja.Value {
		return c.cssAdoptedArray(c.thisNode(this))
	}, func(this goja.Value, v goja.Value) {
		c.cssSetAdopted(c.thisNode(this), v)
	})
}

func (c *Context) cssAdoptedArray(root *html.Node) *goja.Object {
	st := c.cssState()
	if a := st.adoptedArr[root]; a != nil {
		return a
	}
	a := c.vm.NewArray()
	st.adoptedArr[root] = a
	return a
}

// cssSetAdopted implements the adoptedStyleSheets setter.
func (c *Context) cssSetAdopted(root *html.Node, v goja.Value) {
	vm := c.vm
	if isNullish(v) {
		c.throwType("Failed to set the 'adoptedStyleSheets' property: The provided value cannot be converted to a sequence.")
	}
	o, ok := v.(*goja.Object)
	if !ok {
		c.throwType("Failed to set the 'adoptedStyleSheets' property: The provided value cannot be converted to a sequence.")
	}
	from, _ := goja.AssertFunction(vm.Get("Array").(*goja.Object).Get("from"))
	lst, err := from(goja.Undefined(), o)
	if err != nil {
		panic(err)
	}
	arr := lst.(*goja.Object)
	n := int(arr.Get("length").ToInteger())
	var sheets []*cssSheet
	for i := 0; i < n; i++ {
		item := arr.Get(itoa(i))
		s := c.cssSheetOf(item)
		if s == nil {
			if o, ok := item.(*goja.Object); ok {
				if t := o.GetSymbol(goja.SymToStringTag); (t != nil && t.String() == "CSSStyleSheet") || c.foreignBrand(o) == "CSSStyleSheet" {
					// another realm's sheet
					sheets = append(sheets, &cssSheet{})
					continue
				}
			}
			c.throwType("Failed to set the 'adoptedStyleSheets' property: Failed to convert value to 'CSSStyleSheet'.")
		}
		sheets = append(sheets, s)
	}
	target := c.cssAdoptedArray(root)
	_ = target.Set("length", 0)
	defer c.cssChanged()
	doc := c.ownerDocument(root)
	if root.Type == html.DocumentNode && c.shadowHosts[root] == nil {
		doc = root
	}
	for i, s := range sheets {
		if !s.constructed {
			c.throwDOM("NotAllowedError", "Can't adopt non-constructed stylesheets.")
		}
		if s.constructorDoc != doc && !(s.constructorDoc == c.doc && doc == c.doc) {
			c.throwDOM("NotAllowedError", "Sharing constructed stylesheets in multiple documents is not allowed")
		}
		_ = target.Set(itoa(i), s.obj)
	}
}

func itoa(i int) string {
	if i >= 0 && i < 10 {
		return string(rune('0' + i))
	}
	var b [20]byte
	p := len(b)
	neg := i < 0
	if neg {
		i = -i
	}
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		b[p] = '-'
	}
	return string(b[p:])
}

// cssAdoptedSheets reads a root's adopted sheets.
func (c *Context) cssAdoptedSheets(root *html.Node) []*cssSheet {
	st := c.cssState()
	a := st.adoptedArr[root]
	if a == nil {
		return nil
	}
	n := int(a.Get("length").ToInteger())
	var out []*cssSheet
	for i := 0; i < n; i++ {
		if s := c.cssSheetOf(a.Get(itoa(i))); s != nil && s.constructed {
			out = append(out, s)
		}
	}
	return out
}

// cssCheckVisibility implements Element.checkVisibility(options).
func (c *Context) cssCheckVisibility(n *html.Node, opts goja.Value) bool {
	if n == nil || !c.isRendered(n) {
		return false
	}
	if c.cssDisplay(n) == "contents" {
		return false
	}
	flag := func(names ...string) bool {
		o, ok := opts.(*goja.Object)
		if !ok {
			return false
		}
		for _, name := range names {
			if v := o.Get(name); v != nil && v.ToBoolean() {
				return true
			}
		}
		return false
	}
	// content-visibility: hidden ancestors skip their contents
	if c.cssInSkippedContents(n) {
		return false
	}
	if flag("contentVisibilityAuto") {
		for p := c.cssInheritParent(n); p != nil; p = c.cssInheritParent(p) {
			if c.cssProp(p, "content-visibility") == "auto" {
				return false
			}
		}
	}
	if flag("opacityProperty", "checkOpacity") {
		for p := n; p != nil; p = c.cssInheritParent(p) {
			if c.cssProp(p, "opacity") == "0" {
				return false
			}
		}
	}
	if flag("visibilityProperty", "checkVisibilityCSS") {
		if v := c.cssProp(n, "visibility"); v != "visible" {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Mutation hooks

// cssInserted runs when n was connected: <style> elements fire load and
// stylesheet links start loading.
func (c *Context) cssInserted(n *html.Node) {
	if !c.cssState().animRules {
		// a <style> (or its text) that declares animations
		style := n
		if n.Type == html.TextNode {
			style = n.Parent
		}
		if style != nil && isTag(style, "style") && strings.Contains(cssChildText(style), "animation") {
			c.cssState().animRules = true
		}
	}
	c.cssAnimSchedule()
	visit := func(e *html.Node) {
		if e.Type != html.ElementNode || e.Namespace != "" {
			return
		}
		switch e.Data {
		case "style":
			if cssStyleTypeOK(e) {
				c.cssQueueEvent(e, "load", nil)
			}
		case "link":
			c.cssLinkInserted(e)
		}
	}
	// shadow trees too (a declarative shadow root comes with its host)
	var walk func(r *html.Node)
	walk = func(r *html.Node) {
		for d := r.FirstChild; d != nil; d = d.NextSibling {
			if d.Type != html.ElementNode {
				continue
			}
			visit(d)
			walk(d)
			if sr := c.shadowRoots[d]; sr != nil {
				walk(sr)
			}
		}
	}
	visit(n)
	walk(n)
	if sr := c.shadowRoots[n]; sr != nil {
		walk(sr)
	}
}

// cssAttrChanged runs after an attribute of n changed.
func (c *Context) cssAttrChanged(n *html.Node, name string) {
	if name == "style" && strings.Contains(strings.ToLower(attr(n, "style")), "animation") {
		c.cssState().animRules = true
	}
	c.cssAnimSchedule()
	if n.Type != html.ElementNode || n.Namespace != "" {
		return
	}
	switch n.Data {
	case "link":
		switch name {
		case "href", "rel", "media", "type", "disabled", "crossorigin":
			if c.isConnected(n) {
				c.cssLinkUpdate(n)
			}
		}
	}
}

// cssQueueEvent fires a simple event at an element as a task; check, when
// set, must still hold when the task runs.
func (c *Context) cssQueueEvent(n *html.Node, typ string, check func() bool) {
	p := c.page
	if p == nil {
		return
	}
	p.requestStarted()
	p.post(func() {
		defer p.requestFinished()
		if c.disposed {
			return
		}
		if check != nil && !check() {
			return
		}
		c.dispatchSimple(c.wrap(n), typ, false, false)
		c.microtaskCheckpoint()
	})
}

// ---------------------------------------------------------------------------
// Natives for cssom.js

func (c *Context) cssNatives() *goja.Object {
	vm := c.vm
	p := vm.NewObject()
	_ = p.Set("supports", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) >= 2 {
			name := argString(call, 0)
			value := argString(call, 1)
			if !strings.HasPrefix(name, "--") {
				name = strings.ToLower(name)
				if !cssKnownProperty(name) {
					return vm.ToValue(false)
				}
			}
			return vm.ToValue(cssSupportsDecl(name, cssTrimWS(cssParseComponents(value))))
		}
		text := argString(call, 0)
		if r, ok := cssParseSupports(cssParseComponents(text)); ok {
			return vm.ToValue(r)
		}
		if r, ok := cssParseSupports(cssParseComponents("(" + text + ")")); ok {
			return vm.ToValue(r)
		}
		return vm.ToValue(false)
	})
	_ = p.Set("mediaMatches", func(call goja.FunctionCall) goja.Value {
		if c.disposed { // a document that is gone has no viewport
			return vm.ToValue(false)
		}
		return vm.ToValue(c.cssMediaMatches(cssParseMediaListText(argString(call, 0))))
	})
	_ = p.Set("mediaText", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(cssParseMediaListText(argString(call, 0)).text())
	})
	_ = p.Set("computed", func(call goja.FunctionCall) goja.Value {
		n := c.nodeArg(call.Argument(0))
		if n == nil {
			if v, ok := c.forwardGlobalCall(call, "getComputedStyle"); ok { // another realm's element (membrane.go)
				return v
			}
		}
		if n == nil || n.Type != html.ElementNode {
			c.throwType("Failed to execute 'getComputedStyle' on 'Window': parameter 1 is not of type 'Element'.")
		}
		pseudo := ""
		if v := call.Argument(1); !isNullish(v) {
			pseudo = strings.ToLower(strings.TrimSpace(v.String()))
			pseudo = strings.TrimPrefix(strings.TrimPrefix(pseudo, ":"), ":")
			switch pseudo {
			case "before", "after", "marker", "placeholder", "first-line", "first-letter", "selection", "backdrop", "file-selector-button":
			case "":
			default:
				pseudo = "invalid"
			}
		}
		return c.cssComputedStyle(n, pseudo)
	})
	_ = p.Set("registerProperty", func(call goja.FunctionCall) goja.Value {
		o, ok := call.Argument(0).(*goja.Object)
		if !ok {
			c.throwType("Failed to execute 'registerProperty' on 'CSS': parameter 1 is not of type 'PropertyDefinition'.")
		}
		name := o.Get("name")
		if name == nil || goja.IsUndefined(name) {
			c.throwType("Failed to execute 'registerProperty' on 'CSS': required member name is undefined.")
		}
		inh := o.Get("inherits")
		if inh == nil || goja.IsUndefined(inh) {
			c.throwType("Failed to execute 'registerProperty' on 'CSS': required member inherits is undefined.")
		}
		nm := name.String()
		if !strings.HasPrefix(nm, "--") {
			c.throwDOM("SyntaxError", "The name provided is not a valid custom property name.")
		}
		st := c.cssState()
		if st.registered == nil {
			st.registered = map[string]*cssRegProp{}
		}
		if st.registered[nm] != nil {
			c.throwDOM("InvalidModificationError", "The name provided has already been registered.")
		}
		rp := &cssRegProp{syntax: "*", inherits: inh.ToBoolean()}
		if s := o.Get("syntax"); s != nil && !goja.IsUndefined(s) {
			rp.syntax = s.String()
		}
		if iv := o.Get("initialValue"); iv != nil && !goja.IsUndefined(iv) {
			rp.initial, rp.hasInitial = strings.TrimSpace(iv.String()), true
		} else if rp.syntax != "*" {
			c.throwDOM("SyntaxError", "An initial value must be provided if the syntax is not '*'")
		}
		st.registered[nm] = rp
		c.cssChanged()
		return goja.Undefined()
	})
	return p
}
