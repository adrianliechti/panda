package browser

// HTML element interfaces: attribute reflection and element-specific
// behavior that complements the base definitions in js_html.go/forms.go.

import (
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// htmlState is per-document state of HTML elements that isn't stored in
// the tree.
type htmlState struct {
	outputOverride map[*html.Node]string // <output> default value override
	hasOverride    map[*html.Node]bool
	selInit        map[*html.Node]bool // selects whose selectedness was set up
	optDirty       map[*html.Node]bool // option dirtiness
	selectedOpts   map[*goja.Object]goja.Value
	fieldsetLists  map[*goja.Object]goja.Value
	formControls   map[*goja.Object]*formControlsDyn
	datalistOpts   map[*goja.Object]goja.Value
	resetting      map[*html.Node]bool
	cleanValue     map[*html.Node]bool // input value carried over a type change, not dirty
	selDir         map[*html.Node]string
	selChange      map[*html.Node]bool // selectionchange event scheduled
	files          map[*html.Node]goja.Value
	sameObj        map[*html.Node]map[string]goja.Value
	dialogFocus    map[*html.Node]*html.Node // previously focused element of open dialogs
	img            map[*html.Node]*imgState  // image requests (html_image.go)
	media          map[*html.Node]*mediaState
	timeRanges     map[*goja.Object][]float64
}

func (c *Context) hstate() *htmlState {
	if c.hs == nil {
		c.hs = &htmlState{
			outputOverride: map[*html.Node]string{},
			hasOverride:    map[*html.Node]bool{},
			selInit:        map[*html.Node]bool{},
			optDirty:       map[*html.Node]bool{},
			selectedOpts:   map[*goja.Object]goja.Value{},
			fieldsetLists:  map[*goja.Object]goja.Value{},
			formControls:   map[*goja.Object]*formControlsDyn{},
			datalistOpts:   map[*goja.Object]goja.Value{},
			resetting:      map[*html.Node]bool{},
			cleanValue:     map[*html.Node]bool{},
			selDir:         map[*html.Node]string{},
			selChange:      map[*html.Node]bool{},
			files:          map[*html.Node]goja.Value{},
			sameObj:        map[*html.Node]map[string]goja.Value{},
			dialogFocus:    map[*html.Node]*html.Node{},
		}
	}
	return c.hs
}

// resetOutput implements the output element's reset algorithm.
func (c *Context) resetOutput(n *html.Node) {
	hs := c.hstate()
	if hs.hasOverride[n] {
		v := hs.outputOverride[n]
		delete(hs.hasOverride, n)
		delete(hs.outputOverride, n)
		c.setTextContent(n, v)
	}
}

// legacyFactory defines a legacy factory function (new Image(), new
// Option(), new Audio()) creating elements with the given prototype.
func (c *Context) legacyFactory(name string, proto *goja.Object, build func(call goja.ConstructorCall) *html.Node) {
	vm := c.vm
	create := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return c.wrap(build(goja.ConstructorCall{Arguments: call.Arguments}))
	})
	// A script function, so that calling it without new can be detected.
	mk, err := vm.RunString(`(function (make, msg) {
		return function ` + name + `(...args) {
			if (new.target === undefined) throw new TypeError(msg);
			return make(...args);
		};
	})`)
	if err != nil {
		panic(err)
	}
	fn, _ := goja.AssertFunction(mk)
	v, err := fn(goja.Undefined(), create, vm.ToValue("Failed to construct '"+name+"': Please use the 'new' operator, this DOM object constructor cannot be called as a function."))
	if err != nil {
		panic(err)
	}
	ctor := v.(*goja.Object)
	_ = ctor.DefineDataProperty("prototype", proto, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)
	_ = c.window.DefineDataProperty(name, ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

// installHTMLElementsExtra completes the HTML element interfaces. It runs
// after installMiscElements and installFormElements, so its definitions
// take precedence.
func (c *Context) installHTMLElementsExtra(sub func(string) *class) {
	vm := c.vm
	c.installFormCollections()
	c.installHTMLTables(sub)
	c.installHTMLMedia(sub("HTMLMediaElement"), sub("HTMLAudioElement"), sub("HTMLVideoElement"))

	c.installHyperlinkUtils(sub("HTMLAnchorElement"))
	c.installHyperlinkUtils(sub("HTMLAreaElement"))
	a := sub("HTMLAnchorElement")
	c.reflectStrings(a, "target", "download", "ping", "rel", "hreflang", "type", "name", "charset", "coords", "rev", "shape")
	c.reflectReferrerPolicy(a)
	area := sub("HTMLAreaElement")
	c.reflectStrings(area, "alt", "coords", "shape", "target", "download", "ping", "rel")
	c.reflectReferrerPolicy(area)
	c.reflectBool(area, "noHref", "nohref")
	area.getter("relList", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "rel") })

	// Reflected URLs.
	for _, p := range []struct{ cl, prop, attr string }{
		{"HTMLImageElement", "src", "src"}, {"HTMLScriptElement", "src", "src"}, {"HTMLLinkElement", "href", "href"},
		{"HTMLIFrameElement", "src", "src"}, {"HTMLEmbedElement", "src", "src"}, {"HTMLObjectElement", "data", "data"},
		{"HTMLSourceElement", "src", "src"}, {"HTMLTrackElement", "src", "src"}, {"HTMLQuoteElement", "cite", "cite"},
		{"HTMLModElement", "cite", "cite"}, {"HTMLInputElement", "src", "src"}, {"HTMLInputElement", "formAction", "formaction"},
		{"HTMLButtonElement", "formAction", "formaction"}, {"HTMLFrameElement", "src", "src"},
		{"HTMLFrameElement", "longDesc", "longdesc"}, {"HTMLIFrameElement", "longDesc", "longdesc"},
		{"HTMLImageElement", "longDesc", "longdesc"}, {"HTMLObjectElement", "codeBase", "codebase"},
	} {
		c.reflectURL(sub(p.cl), p.prop, p.attr)
	}
	for _, name := range []string{"HTMLInputElement", "HTMLButtonElement"} {
		cl := sub(name)
		cl.accessor("formAction", func(this goja.Value) goja.Value {
			n := c.thisElement(this)
			if v, ok := getAttr(n, "formaction"); ok && v != "" {
				return vm.ToValue(c.reflectedURL(n, "formaction"))
			}
			return vm.ToValue(c.url.String())
		}, func(this goja.Value, v goja.Value) { c.setAttribute(c.thisElement(this), "formaction", v.String()) })
		c.reflectEnumerated(cl, "formEnctype", "formenctype", formEnctypes, "", "application/x-www-form-urlencoded")
		c.reflectEnumerated(cl, "formMethod", "formmethod", []string{"get", "post", "dialog"}, "", "get")
	}

	// <option>
	opt := sub("HTMLOptionElement")
	c.legacyFactory("Option", opt.proto, func(call goja.ConstructorCall) *html.Node {
		n := c.createHTMLElement("option")
		if t := call.Argument(0); !goja.IsUndefined(t) && t.String() != "" {
			n.AppendChild(newText(t.String()))
		}
		if v := call.Argument(1); !goja.IsUndefined(v) {
			setAttrRaw(n, "value", v.String())
		}
		if call.Argument(2).ToBoolean() {
			setAttrRaw(n, "selected", "")
		}
		c.selectedState[n] = call.Argument(3).ToBoolean()
		return n
	})
	opt.getter("index", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if s := c.selectOf(n); s != nil {
			for i, o := range c.selectOptions(s) {
				if o == n {
					return vm.ToValue(i)
				}
			}
		}
		return vm.ToValue(0)
	})
	dl := sub("HTMLDataListElement")
	dl.getter("options", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		o := this.(*goja.Object)
		hs := c.hstate()
		if v := hs.datalistOpts[o]; v != nil {
			return v
		}
		v := c.liveCollection(func() []*html.Node {
			return findAll(n, func(x *html.Node) bool { return x != n && isTag(x, "option") })
		})
		hs.datalistOpts[o] = v
		return v
	})

	// <base>
	sub("HTMLBaseElement").accessor("href", func(this goja.Value) goja.Value {
		v := attr(c.thisElement(this), "href")
		fb, err := whatwgParse(c.fallbackBaseURL().String(), nil)
		if err == nil {
			if u, err := whatwgParse(v, fb); err == nil {
				return vm.ToValue(u.String())
			}
		}
		return vm.ToValue(v)
	}, func(this goja.Value, v goja.Value) { c.setAttribute(c.thisElement(this), "href", v.String()) })

	// <img>
	img := sub("HTMLImageElement")
	c.reflectCrossOrigin(img)
	c.reflectReferrerPolicy(img)
	c.reflectEnumerated(img, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	c.reflectEnumerated(img, "decoding", "decoding", []string{"sync", "async", "auto"}, "auto", "auto")
	c.reflectEnumerated(img, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	c.reflectStrings(img, "name", "align", "border", "lowsrc")
	c.reflectULong(img, "hspace", "hspace", 0, false)
	c.reflectULong(img, "vspace", "vspace", 0, false)
	c.legacyFactory("Image", img.proto, func(call goja.ConstructorCall) *html.Node {
		n := c.createHTMLElement("img")
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			setAttrRaw(n, "width", strconv.FormatUint(uint64(toUint32(call.Arguments[0])), 10))
		}
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) {
			setAttrRaw(n, "height", strconv.FormatUint(uint64(toUint32(call.Arguments[1])), 10))
		}
		return n
	})

	// <link>
	link := sub("HTMLLinkElement")
	c.reflectCrossOrigin(link)
	c.reflectReferrerPolicy(link)
	c.reflectStrings(link, "rel", "as", "media", "type", "hreflang", "integrity", "imageSrcset", "imageSizes", "charset", "rev", "target")
	c.reflectEnumerated(link, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	link.getter("sizes", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "sizes") })
	link.getter("blocking", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "blocking") })

	// <script>
	script := sub("HTMLScriptElement")
	c.reflectCrossOrigin(script)
	c.reflectReferrerPolicy(script)
	c.reflectEnumerated(script, "fetchPriority", "fetchpriority", []string{"high", "low", "auto"}, "auto", "auto")
	script.getter("blocking", func(this goja.Value) goja.Value { return c.tokenList(c.thisElement(this), "blocking") })

	// <embed>
	embed := sub("HTMLEmbedElement")
	c.reflectStrings(embed, "type", "width", "height", "name", "align")
	embed.method("getSVGDocument", func(call goja.FunctionCall) goja.Value { return goja.Null() })

	// <object>
	obj := sub("HTMLObjectElement")
	c.reflectStrings(obj, "type", "name", "useMap", "width", "height", "align", "archive", "code", "standby", "codeType")
	c.reflectStringLegacyNull(obj, "border", "border")
	c.reflectULong(obj, "hspace", "hspace", 0, false)
	c.reflectULong(obj, "vspace", "vspace", 0, false)
	c.reflectBool(obj, "declare", "declare")
	obj.method("getSVGDocument", func(call goja.FunctionCall) goja.Value { return goja.Null() })

	// <param>
	param := sub("HTMLParamElement")
	c.reflectStrings(param, "name", "value", "type", "valueType")

	// <font>
	font := sub("HTMLFontElement")
	c.reflectStringLegacyNull(font, "color", "color")
	c.reflectStrings(font, "face", "size")

	// <frame>
	frame := sub("HTMLFrameElement")
	c.reflectStrings(frame, "name", "scrolling", "frameBorder")
	c.reflectBool(frame, "noResize", "noresize")
	c.reflectStringLegacyNull(frame, "marginHeight", "marginheight")
	c.reflectStringLegacyNull(frame, "marginWidth", "marginwidth")
	iframe := sub("HTMLIFrameElement")
	c.reflectStrings(iframe, "srcdoc", "name", "width", "height", "allow", "align", "scrolling", "frameBorder")
	c.reflectStringLegacyNull(iframe, "marginHeight", "marginheight")
	c.reflectStringLegacyNull(iframe, "marginWidth", "marginwidth")
	c.reflectReferrerPolicy(iframe)
	c.reflectEnumerated(iframe, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	frameset := sub("HTMLFrameSetElement")
	c.reflectStrings(frameset, "cols", "rows")
	c.defineHandlerProps(frameset.proto, windowEventHandlers) // Window-reflecting (js_events.go)

	// <marquee>
	mq := sub("HTMLMarqueeElement")
	c.reflectStrings(mq, "behavior", "bgColor", "direction", "height", "width")
	c.reflectULong(mq, "hspace", "hspace", 0, false)
	c.reflectULong(mq, "vspace", "vspace", 0, false)
	c.reflectULong(mq, "scrollAmount", "scrollamount", 6, false)
	c.reflectULong(mq, "scrollDelay", "scrolldelay", 85, false)
	c.reflectBool(mq, "trueSpeed", "truespeed")
	c.reflectLong(mq, "loop", "loop", -1)
	mq.method("start", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	mq.method("stop", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })

	// <source>
	source := sub("HTMLSourceElement")
	c.reflectStrings(source, "srcset", "sizes", "media", "type")
	c.reflectULong(source, "width", "width", 0, false)
	c.reflectULong(source, "height", "height", 0, false)

	// <track>
	track := sub("HTMLTrackElement")
	c.reflectEnumerated(track, "kind", "kind", []string{"subtitles", "captions", "descriptions", "chapters", "metadata"}, "subtitles", "metadata")
	c.reflectStrings(track, "srclang", "label")
	c.reflectBool(track, "default", "default")
	for i, k := range []string{"NONE", "LOADING", "LOADED", "ERROR"} {
		track.constant(k, i)
	}
	track.getter("readyState", func(this goja.Value) goja.Value { return vm.ToValue(0) })

	// <output>
	out := sub("HTMLOutputElement")
	out.accessor("value", func(this goja.Value) goja.Value { return vm.ToValue(textContent(c.thisElement(this))) },
		func(this goja.Value, v goja.Value) {
			n := c.thisElement(this)
			hs := c.hstate()
			if !hs.hasOverride[n] {
				hs.outputOverride[n] = textContent(n)
				hs.hasOverride[n] = true
			}
			c.setTextContent(n, v.String())
		})
	out.accessor("defaultValue", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if hs := c.hstate(); hs.hasOverride[n] {
			return vm.ToValue(hs.outputOverride[n])
		}
		return vm.ToValue(textContent(n))
	}, func(this goja.Value, v goja.Value) {
		n := c.thisElement(this)
		if hs := c.hstate(); hs.hasOverride[n] {
			hs.outputOverride[n] = v.String()
			return
		}
		c.setTextContent(n, v.String())
	})

	// <meter> and <progress>
	meter := sub("HTMLMeterElement")
	meterVal := func(n *html.Node, which string) float64 {
		num := func(name string, def float64) float64 {
			if f, ok := parseHTMLFloat(attr(n, name)); ok {
				return f
			}
			return def
		}
		mn := num("min", 0)
		mx := num("max", 1)
		if mx < mn {
			mx = mn
		}
		clamp := func(v float64) float64 { return max(mn, min(mx, v)) }
		switch which {
		case "min":
			return mn
		case "max":
			return mx
		case "value":
			return clamp(num("value", 0))
		case "low":
			return clamp(num("low", mn))
		case "high":
			low := clamp(num("low", mn))
			return max(low, clamp(num("high", mx)))
		case "optimum":
			return clamp(num("optimum", (mn+mx)/2))
		}
		return 0
	}
	for _, p := range []string{"value", "min", "max", "low", "high", "optimum"} {
		p := p
		meter.accessor(p, func(this goja.Value) goja.Value { return vm.ToValue(meterVal(c.thisElement(this), p)) },
			func(this goja.Value, v goja.Value) {
				c.setAttribute(c.thisElement(this), p, formatNumber(c.finiteDouble(v)))
			})
	}
	progress := sub("HTMLProgressElement")
	progMax := func(n *html.Node) float64 {
		if f, ok := parseHTMLFloat(attr(n, "max")); ok && f > 0 {
			return f
		}
		return 1
	}
	progVal := func(n *html.Node) float64 {
		f, ok := parseHTMLFloat(attr(n, "value"))
		if !ok || f < 0 {
			return 0
		}
		return min(f, progMax(n))
	}
	progress.accessor("value", func(this goja.Value) goja.Value { return vm.ToValue(progVal(c.thisElement(this))) },
		func(this goja.Value, v goja.Value) {
			c.setAttribute(c.thisElement(this), "value", formatNumber(c.finiteDouble(v)))
		})
	progress.accessor("max", func(this goja.Value) goja.Value { return vm.ToValue(progMax(c.thisElement(this))) },
		func(this goja.Value, v goja.Value) {
			if f := c.finiteDouble(v); f > 0 {
				c.setAttribute(c.thisElement(this), "max", formatNumber(f))
			}
		})
	progress.getter("position", func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if !hasAttr(n, "value") {
			return vm.ToValue(-1)
		}
		return vm.ToValue(progVal(n) / progMax(n))
	})
	for _, cl := range []*class{meter, progress, out} {
		cl.getter("labels", func(this goja.Value) goja.Value { return c.staticNodeList(c.labelsFor(c.thisElement(this))) })
	}

	// Tables
	td := sub("HTMLTableCellElement")
	c.reflectULongRange(td, "colSpan", "colspan", 1, false, 1, 1000)
	c.reflectULongRange(td, "rowSpan", "rowspan", 1, false, 0, 65534)
	c.reflectStrings(td, "headers", "abbr", "axis", "height", "width", "align", "ch", "chOff", "vAlign")
	c.reflectEnumerated(td, "scope", "scope", []string{"row", "col", "rowgroup", "colgroup"}, "", "")
	c.reflectBool(td, "noWrap", "nowrap")
	c.reflectStringLegacyNull(td, "bgColor", "bgcolor")
	col := sub("HTMLTableColElement")
	c.reflectULongRange(col, "span", "span", 1, false, 1, 1000)
	c.reflectStrings(col, "align", "ch", "chOff", "vAlign", "width")
	table := sub("HTMLTableElement")
	c.reflectStrings(table, "align", "border", "frame", "rules", "summary", "width")
	c.reflectStringLegacyNull(table, "bgColor", "bgcolor")
	c.reflectStringLegacyNull(table, "cellPadding", "cellpadding")
	c.reflectStringLegacyNull(table, "cellSpacing", "cellspacing")
	for _, name := range []string{"HTMLTableSectionElement", "HTMLTableRowElement"} {
		c.reflectStrings(sub(name), "align", "ch", "chOff", "vAlign")
	}
	c.reflectStringLegacyNull(sub("HTMLTableRowElement"), "bgColor", "bgcolor")
	c.reflectString(sub("HTMLTableCaptionElement"), "align", "align")

	// Misc legacy reflections.
	for _, p := range []struct{ cl, props string }{
		{"HTMLBRElement", "clear"}, {"HTMLHRElement", "align color size width"}, {"HTMLLegendElement", "align"},
		{"HTMLPreElement", ""}, {"HTMLDListElement", ""}, {"HTMLUListElement", "type"}, {"HTMLLIElement", "type"},
		{"HTMLHeadingElement", "align"}, {"HTMLDivElement", "align"}, {"HTMLParagraphElement", "align"},
		{"HTMLBodyElement", "text link vLink aLink background"}, {"HTMLMenuElement", ""}, {"HTMLDirectoryElement", ""},
		{"HTMLMapElement", "name"}, {"HTMLHtmlElement", "version"}, {"HTMLHeadElement", ""},
	} {
		if p.props != "" {
			c.reflectStrings(sub(p.cl), strings.Fields(p.props)...)
		}
	}
	c.reflectBool(sub("HTMLHRElement"), "noShade", "noshade")
	c.reflectLong(sub("HTMLPreElement"), "width", "width", 0)
	for _, name := range []string{"HTMLDListElement", "HTMLUListElement", "HTMLMenuElement", "HTMLDirectoryElement", "HTMLOListElement"} {
		c.reflectBool(sub(name), "compact", "compact")
	}
	body := sub("HTMLBodyElement")
	for _, p := range []string{"text", "link", "vLink", "aLink", "bgColor"} {
		c.reflectStringLegacyNull(body, p, strings.ToLower(p))
	}
}

var formEnctypes = []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"}

// createHTMLElement creates an HTML element owned by the document.
func (c *Context) createHTMLElement(tag string) *html.Node {
	return newElement(tag, "")
}

// ---------------------------------------------------------------------------
// HTMLHyperlinkElementUtils (<a>, <area>)

func (c *Context) installHyperlinkUtils(cl *class) {
	vm := c.vm
	hrefURL := func(n *html.Node) *wURL {
		v, ok := getAttr(n, "href")
		if !ok {
			return nil
		}
		return c.parseURLW(v)
	}
	href := func(this goja.Value) goja.Value {
		n := c.thisElement(this)
		if u := hrefURL(n); u != nil {
			return vm.ToValue(u.String())
		}
		return vm.ToValue(attr(n, "href"))
	}
	cl.accessor("href", href, func(this goja.Value, v goja.Value) { c.setAttribute(c.thisElement(this), "href", v.String()) })
	cl.method("toString", func(call goja.FunctionCall) goja.Value { return href(call.This) })
	cl.getter("origin", func(this goja.Value) goja.Value {
		if u := hrefURL(c.thisElement(this)); u != nil {
			return vm.ToValue(u.origin())
		}
		return vm.ToValue("")
	})
	part := func(u *wURL, name string) string {
		switch name {
		case "protocol":
			return u.scheme + ":"
		case "username":
			return u.username
		case "password":
			return u.password
		case "host":
			return u.hostPort()
		case "hostname":
			if u.hasHost {
				return u.host
			}
			return ""
		case "port":
			if u.port >= 0 {
				return strconv.Itoa(u.port)
			}
			return ""
		case "pathname":
			return u.pathString()
		case "search":
			if u.hasQuery && u.query != "" {
				return "?" + u.query
			}
			return ""
		case "hash":
			if u.hasFrag && u.frag != "" {
				return "#" + u.frag
			}
		}
		return ""
	}
	for _, name := range []string{"protocol", "username", "password", "host", "hostname", "port", "pathname", "search", "hash"} {
		name := name
		cl.accessor(name, func(this goja.Value) goja.Value {
			u := hrefURL(c.thisElement(this))
			if u == nil {
				if name == "protocol" {
					return vm.ToValue(":")
				}
				return vm.ToValue("")
			}
			return vm.ToValue(part(u, name))
		}, func(this goja.Value, v goja.Value) {
			n := c.thisElement(this)
			u := hrefURL(n)
			if u == nil {
				return
			}
			switch name {
			case "username", "password", "port":
				if u.cannotHaveCredentials() {
					return
				}
			case "host", "hostname", "pathname":
				if u.opaque {
					return
				}
			}
			u.set(name, v.String(), false)
			c.setAttribute(n, "href", u.String())
		})
	}
}

// defaultTabIndex is the tabIndex of an element without a valid tabindex
// attribute.
func defaultTabIndex(n *html.Node) int {
	switch n.Namespace {
	case "":
		switch n.Data {
		case "a", "area", "button", "frame", "iframe", "input", "object", "select", "textarea":
			return 0
		case "summary":
			if p := n.Parent; p != nil && isTag(p, "details") && firstChildTag(p, "summary") == n {
				return 0
			}
		}
	case "svg":
		if n.Data == "a" {
			return 0
		}
	}
	return -1
}
