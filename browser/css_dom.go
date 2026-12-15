package browser

// CSSOM bindings: style sheets, rules, rule lists, media lists and
// declaration blocks.

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

var cssRuleTypeNumbers = map[cssRuleKind]int{
	cssRuleStyle: 1, cssRuleImport: 3, cssRuleMedia: 4, cssRuleFontFace: 5, cssRulePage: 6, cssRuleKeyframes: 7,
	cssRuleKeyframe: 8, cssRuleMargin: 9, cssRuleNamespace: 10, cssRuleCounterStyle: 11, cssRuleSupports: 12,
	cssRuleFontFeatureValues: 14,
}

var cssRuleClassNames = map[cssRuleKind]string{
	cssRuleStyle: "CSSStyleRule", cssRuleImport: "CSSImportRule", cssRuleMedia: "CSSMediaRule",
	cssRuleFontFace: "CSSFontFaceRule", cssRulePage: "CSSPageRule", cssRuleKeyframes: "CSSKeyframesRule",
	cssRuleKeyframe: "CSSKeyframeRule", cssRuleNamespace: "CSSNamespaceRule", cssRuleSupports: "CSSSupportsRule",
	cssRuleLayerBlock: "CSSLayerBlockRule", cssRuleLayerStatement: "CSSLayerStatementRule",
	cssRuleContainer: "CSSContainerRule", cssRuleScope: "CSSScopeRule", cssRuleNestedDecls: "CSSNestedDeclarations",
	cssRuleCounterStyle: "CSSCounterStyleRule", cssRuleProperty: "CSSPropertyRule",
	cssRuleFontFeatureValues: "CSSFontFeatureValuesRule", cssRuleStartingStyle: "CSSStartingStyleRule",
	cssRuleFontPaletteValues: "CSSFontPaletteValuesRule", cssRuleViewTransition: "CSSViewTransitionRule",
	cssRulePositionTry: "CSSPositionTryRule", cssRuleMargin: "CSSMarginRule",
}

// ---------------------------------------------------------------------------
// Wrappers

func (c *Context) cssSheetObject(s *cssSheet) goja.Value {
	if s == nil {
		return goja.Null()
	}
	if s.obj != nil {
		return s.obj
	}
	o := c.classes["CSSStyleSheet"].instance()
	s.obj = o
	c.cssState().sheetObjs[o] = s
	return o
}

func (c *Context) cssSheetOf(v goja.Value) *cssSheet {
	o, _ := v.(*goja.Object)
	if o == nil {
		return nil
	}
	return c.cssState().sheetObjs[o]
}

func (c *Context) cssThisSheet(v goja.Value) *cssSheet {
	if s := c.cssSheetOf(v); s != nil {
		return s
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) cssRuleObject(r *cssRule) goja.Value {
	if r == nil {
		return goja.Null()
	}
	if r.obj != nil {
		return r.obj
	}
	name := cssRuleClassNames[r.kind]
	cl := c.classes[name]
	if cl == nil {
		cl = c.classes["CSSRule"]
	}
	var o *goja.Object
	if r.kind == cssRuleKeyframes {
		o = c.vm.NewDynamicObject(&cssKeyframesList{c: c, r: r})
		_ = o.SetPrototype(cl.proto)
	} else {
		o = cl.instance()
	}
	r.obj = o
	c.cssState().ruleObjs[o] = r
	return o
}

func (c *Context) cssThisRule(v goja.Value) *cssRule {
	o, _ := v.(*goja.Object)
	if o != nil {
		if r := c.cssState().ruleObjs[o]; r != nil {
			return r
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

// cssRuleList is a live CSSRuleList over a sheet's or a rule's children.
type cssRuleList struct {
	c     *Context
	rules func() []*cssRule
}

func (l *cssRuleList) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		rs := l.rules()
		if i >= 0 && i < len(rs) {
			return l.c.cssRuleObject(rs[i])
		}
		return nil
	}
	return nil
}
func (l *cssRuleList) Set(key string, val goja.Value) bool { return false }
func (l *cssRuleList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(l.rules())
	}
	return false
}
func (l *cssRuleList) Delete(key string) bool { return !l.Has(key) }
func (l *cssRuleList) Keys() []string {
	n := len(l.rules())
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) cssRuleListObject(holder **goja.Object, rules func() []*cssRule) *goja.Object {
	if *holder != nil {
		return *holder
	}
	l := &cssRuleList{c: c, rules: rules}
	o := c.vm.NewDynamicObject(l)
	_ = o.SetPrototype(c.classes["CSSRuleList"].proto)
	c.cssState().ruleLists[o] = l
	*holder = o
	return o
}

func (c *Context) cssSheetRules(s *cssSheet) *goja.Object {
	return c.cssRuleListObject(&s.rulesObj, func() []*cssRule { return s.rules })
}

func (c *Context) cssChildRules(r *cssRule) *goja.Object {
	return c.cssRuleListObject(&r.rulesObj, func() []*cssRule { return r.children })
}

// cssKeyframesList makes a CSSKeyframesRule indexable.
type cssKeyframesList struct {
	c *Context
	r *cssRule
}

func (k *cssKeyframesList) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		if i >= 0 && i < len(k.r.children) {
			return k.c.cssRuleObject(k.r.children[i])
		}
	}
	return nil
}
func (k *cssKeyframesList) Set(key string, val goja.Value) bool { return false }
func (k *cssKeyframesList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(k.r.children)
	}
	return false
}
func (k *cssKeyframesList) Delete(key string) bool { return !k.Has(key) }
func (k *cssKeyframesList) Keys() []string {
	keys := make([]string, len(k.r.children))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

// cssStyleSheetList is a live StyleSheetList of a document or shadow root.
type cssStyleSheetList struct {
	c    *Context
	root *html.Node
}

func (l *cssStyleSheetList) sheets() []*cssSheet { return l.c.cssOwnerSheets(l.root) }

func (l *cssStyleSheetList) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		ss := l.sheets()
		if i >= 0 && i < len(ss) {
			return l.c.cssSheetObject(ss[i])
		}
	}
	return nil
}
func (l *cssStyleSheetList) Set(key string, val goja.Value) bool { return false }
func (l *cssStyleSheetList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(l.sheets())
	}
	return false
}
func (l *cssStyleSheetList) Delete(key string) bool { return !l.Has(key) }
func (l *cssStyleSheetList) Keys() []string {
	keys := make([]string, len(l.sheets()))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

// cssStyleSheets returns the StyleSheetList of a document or shadow root.
func (c *Context) cssStyleSheets(root *html.Node) goja.Value {
	st := c.cssState()
	if o := st.listObjs[root]; o != nil {
		return o
	}
	l := &cssStyleSheetList{c: c, root: root}
	o := c.vm.NewDynamicObject(l)
	_ = o.SetPrototype(c.classes["StyleSheetList"].proto)
	st.listObjs[root] = o
	st.sheetLists[o] = l
	return o
}

// cssMediaListObj is the MediaList binding.
type cssMediaListObj struct {
	c  *Context
	ml *cssMediaList
}

func (m *cssMediaListObj) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		if i >= 0 && i < len(m.ml.queries) {
			return m.c.vm.ToValue(m.ml.queries[i].text)
		}
	}
	return nil
}
func (m *cssMediaListObj) Set(key string, val goja.Value) bool { return false }
func (m *cssMediaListObj) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(m.ml.queries)
	}
	return false
}
func (m *cssMediaListObj) Delete(key string) bool { return !m.Has(key) }
func (m *cssMediaListObj) Keys() []string {
	keys := make([]string, len(m.ml.queries))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) cssMediaObject(ml *cssMediaList) goja.Value {
	if ml == nil {
		return goja.Null()
	}
	if ml.obj != nil {
		return ml.obj
	}
	o := c.vm.NewDynamicObject(&cssMediaListObj{c: c, ml: ml})
	_ = o.SetPrototype(c.classes["MediaList"].proto)
	ml.obj = o
	c.cssState().mediaObjs[o] = ml
	return o
}

func (c *Context) cssThisMedia(v goja.Value) *cssMediaList {
	o, _ := v.(*goja.Object)
	if o != nil {
		if ml := c.cssState().mediaObjs[o]; ml != nil {
			return ml
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

// ---------------------------------------------------------------------------
// Sheet operations

// cssInsertRule inserts a rule into a sheet (parent nil) or a grouping rule.
func (c *Context) cssInsertRule(sheet *cssSheet, parent *cssRule, text string, index int, clamp bool) int {
	var list []*cssRule
	if parent != nil {
		list = parent.children
	} else {
		list = sheet.rules
	}
	if index < 0 || index > len(list) {
		if !clamp || index < 0 {
			c.throwDOM("IndexSizeError", "The index provided ("+strconv.Itoa(index)+") is larger than the maximum index ("+strconv.Itoa(len(list))+").")
		}
		index = len(list)
	}
	depth := 0
	if parent != nil {
		depth = parent.depth()
		if depth >= cssMaxNesting {
			c.throwDOM("HierarchyRequestError", "Nesting is too deep.")
		}
	}
	r, errName := cssParseOneRule(c, sheet, text, parent, depth+1)
	if errName != "" {
		c.throwDOM(errName, "Failed to parse the rule '"+text+"'.")
	}
	if parent != nil && parent.kind == cssRuleStyle && r.kind == cssRuleStyle {
		// nested style rules are relative
	}
	if parent == nil {
		// @import and @namespace ordering
		switch r.kind {
		case cssRuleImport:
			if sheet.constructed {
				c.throwDOM("SyntaxError", "Can't insert @import rules into a constructed stylesheet.")
			}
			for _, x := range list[:index] {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
		case cssRuleNamespace:
			for _, x := range list[:index] {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
			for _, x := range list {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
					c.throwDOM("InvalidStateError", "Failed to insert the rule.")
				}
			}
		default:
			for _, x := range list[index:] {
				if x.kind == cssRuleImport || x.kind == cssRuleNamespace {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
		}
	}
	r.parent = parent
	r.setSheet(sheet)
	list = append(list, nil)
	copy(list[index+1:], list[index:])
	list[index] = r
	if parent != nil {
		parent.children = list
	} else {
		sheet.rules = list
	}
	if r.kind == cssRuleImport {
		c.cssLoadImport(sheet, r)
	}
	c.cssChanged()
	return index
}

func (c *Context) cssDeleteRule(sheet *cssSheet, parent *cssRule, index int) {
	var list []*cssRule
	if parent != nil {
		list = parent.children
	} else {
		list = sheet.rules
	}
	if index < 0 || index >= len(list) {
		c.throwDOM("IndexSizeError", "The index provided ("+strconv.Itoa(index)+") is larger than the maximum index ("+strconv.Itoa(len(list)-1)+").")
	}
	r := list[index]
	if parent == nil && r.kind == cssRuleNamespace {
		for _, x := range list {
			if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
				c.throwDOM("InvalidStateError", "Failed to delete the rule.")
			}
		}
	}
	list = append(list[:index:index], list[index+1:]...)
	if parent != nil {
		parent.children = list
	} else {
		sheet.rules = list
	}
	r.parent = nil
	r.setSheet(nil)
	c.cssChanged()
}

// cssReplaceSheet parses new text into a constructed sheet (@import rules
// are dropped).
func (c *Context) cssReplaceSheet(s *cssSheet, text string) {
	rules := cssParseSheetText(c, s, text)
	out := rules[:0]
	for _, r := range rules {
		if r.kind != cssRuleImport {
			out = append(out, r)
		}
	}
	for _, r := range s.rules {
		r.setSheet(nil)
	}
	s.rules = out
	c.cssChanged()
}

// cssArgIndex converts an optional unsigned long argument.
func cssArgIndex(v goja.Value, def int) int {
	if v == nil || goja.IsUndefined(v) {
		return def
	}
	f := v.ToFloat()
	if f != f {
		return 0
	}
	u := uint32(int64(f))
	return int(u)
}

// ---------------------------------------------------------------------------
// Installation

func (c *Context) cssInstall() {
	vm := c.vm
	st := c.cssState()
	_ = st

	// MediaList
	mlc := c.defineClass("MediaList", nil, nil)
	mlc.accessor("mediaText", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisMedia(this).text())
	}, func(this goja.Value, v goja.Value) {
		ml := c.cssThisMedia(this)
		s := ""
		if !goja.IsNull(v) {
			s = v.String()
		}
		ml.setText(s)
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
	})
	mlc.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(c.cssThisMedia(this).queries)) })
	mlc.method("item", func(call goja.FunctionCall) goja.Value {
		ml := c.cssThisMedia(call.This)
		i := cssArgIndex(call.Argument(0), 0)
		if i < 0 || i >= len(ml.queries) {
			return goja.Null()
		}
		return vm.ToValue(ml.queries[i].text)
	})
	mlc.method("toString", func(call goja.FunctionCall) goja.Value { return vm.ToValue(c.cssThisMedia(call.This).text()) })
	mlc.method("appendMedium", func(call goja.FunctionCall) goja.Value {
		ml := c.cssThisMedia(call.This)
		q := cssParseMQ(cssTrimWS(cssParseComponents(argString(call, 0))))
		if q.invalid {
			return goja.Undefined()
		}
		for _, x := range ml.queries {
			if x.text == q.text {
				return goja.Undefined()
			}
		}
		ml.queries = append(ml.queries, q)
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
		return goja.Undefined()
	})
	mlc.method("deleteMedium", func(call goja.FunctionCall) goja.Value {
		ml := c.cssThisMedia(call.This)
		q := cssParseMQ(cssTrimWS(cssParseComponents(argString(call, 0))))
		found := false
		out := ml.queries[:0]
		for _, x := range ml.queries {
			if x.text == q.text {
				found = true
				continue
			}
			out = append(out, x)
		}
		ml.queries = out
		if !found {
			c.throwDOM("NotFoundError", "Failed to delete the medium.")
		}
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
		return goja.Undefined()
	})

	// StyleSheetList / CSSRuleList
	ssl := c.defineClass("StyleSheetList", nil, nil)
	sslThis := func(v goja.Value) *cssStyleSheetList {
		o, _ := v.(*goja.Object)
		if l := st.sheetLists[o]; l != nil {
			return l
		}
		c.throwType("Illegal invocation")
		return nil
	}
	ssl.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(sslThis(this).sheets())) })
	ssl.method("item", func(call goja.FunctionCall) goja.Value {
		ss := sslThis(call.This).sheets()
		i := cssArgIndex(call.Argument(0), 0)
		if i < 0 || i >= len(ss) {
			return goja.Null()
		}
		return c.cssSheetObject(ss[i])
	})
	rl := c.defineClass("CSSRuleList", nil, nil)
	rlThis := func(v goja.Value) *cssRuleList {
		o, _ := v.(*goja.Object)
		if l := st.ruleLists[o]; l != nil {
			return l
		}
		c.throwType("Illegal invocation")
		return nil
	}
	rl.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(rlThis(this).rules())) })
	rl.method("item", func(call goja.FunctionCall) goja.Value {
		rs := rlThis(call.This).rules()
		i := cssArgIndex(call.Argument(0), 0)
		if i < 0 || i >= len(rs) {
			return goja.Null()
		}
		return c.cssRuleObject(rs[i])
	})

	// StyleSheet / CSSStyleSheet
	ss := c.defineClass("StyleSheet", nil, nil)
	ss.getter("type", func(this goja.Value) goja.Value { c.cssThisSheet(this); return vm.ToValue("text/css") })
	ss.getter("href", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if !s.hasHref {
			return goja.Null()
		}
		return vm.ToValue(s.href)
	})
	ss.getter("ownerNode", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if s.ownerNode == nil {
			return goja.Null()
		}
		return c.wrap(s.ownerNode)
	})
	ss.getter("parentStyleSheet", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if s.ownerRule == nil || s.ownerRule.sheet == nil {
			return goja.Null()
		}
		return c.cssSheetObject(s.ownerRule.sheet)
	})
	ss.getter("title", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if s.title == "" {
			return goja.Null()
		}
		return vm.ToValue(s.title)
	})
	ss.accessor("media", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if s.media == nil {
			s.media = &cssMediaList{}
		}
		return c.cssMediaObject(s.media)
	}, func(this goja.Value, v goja.Value) {
		s := c.cssThisSheet(this)
		if s.media == nil {
			s.media = &cssMediaList{}
		}
		txt := ""
		if !goja.IsNull(v) {
			txt = v.String()
		}
		s.media.setText(txt)
		c.cssChanged()
	})
	ss.accessor("disabled", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisSheet(this).disabled)
	}, func(this goja.Value, v goja.Value) {
		s := c.cssThisSheet(this)
		if s.disabled != v.ToBoolean() {
			s.disabled = v.ToBoolean()
			c.cssChanged()
		}
	})

	css := c.defineClass("CSSStyleSheet", ss, func(call goja.ConstructorCall) *goja.Object {
		s := &cssSheet{c: c, constructed: true, loaded: true, constructorDoc: c.doc, media: &cssMediaList{}}
		s.base = c.baseURL()
		if opts, ok := call.Argument(0).(*goja.Object); ok {
			if b := opts.Get("baseURL"); b != nil && !goja.IsUndefined(b) {
				u, err := url.Parse(b.String())
				if err != nil {
					c.throwDOM("NotAllowedError", "Invalid base URL.")
				}
				s.base = c.baseURL().ResolveReference(u)
			}
			if m := opts.Get("media"); m != nil && !goja.IsUndefined(m) {
				if ml := st.mediaObjs[toObject(m)]; ml != nil {
					s.media.setText(ml.text())
				} else {
					s.media.setText(m.String())
				}
			}
			if d := opts.Get("disabled"); d != nil {
				s.disabled = d.ToBoolean()
			}
		}
		o := call.This
		if proto := call.NewTarget; proto != nil {
			if p, ok := proto.Get("prototype").(*goja.Object); ok {
				_ = o.SetPrototype(p)
			}
		}
		s.obj = o
		st.sheetObjs[o] = s
		return o
	})
	css.getter("ownerRule", func(this goja.Value) goja.Value {
		s := c.cssThisSheet(this)
		if s.ownerRule == nil {
			return goja.Null()
		}
		return c.cssRuleObject(s.ownerRule)
	})
	css.getter("cssRules", func(this goja.Value) goja.Value { return c.cssSheetRules(c.cssThisSheet(this)) })
	css.getter("rules", func(this goja.Value) goja.Value { return c.cssSheetRules(c.cssThisSheet(this)) })
	css.method("insertRule", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		if len(call.Arguments) == 0 {
			c.throwType("Failed to execute 'insertRule' on 'CSSStyleSheet': 1 argument required, but only 0 present.")
		}
		i := c.cssInsertRule(s, nil, argString(call, 0), cssArgIndex(call.Argument(1), 0), true)
		return vm.ToValue(i)
	})
	css.method("deleteRule", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		if len(call.Arguments) == 0 {
			c.throwType("Failed to execute 'deleteRule' on 'CSSStyleSheet': 1 argument required, but only 0 present.")
		}
		c.cssDeleteRule(s, nil, cssArgIndex(call.Argument(0), 0))
		return goja.Undefined()
	})
	css.method("addRule", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		sel := "undefined"
		if len(call.Arguments) > 0 {
			sel = call.Argument(0).String()
		}
		block := "undefined"
		if len(call.Arguments) > 1 {
			block = call.Argument(1).String()
		}
		text := sel + " { " + block + " }"
		if block == "" {
			text = sel + " { }"
		}
		c.cssInsertRule(s, nil, text, cssArgIndex(call.Argument(2), len(s.rules)), true)
		return vm.ToValue(-1)
	})
	css.method("removeRule", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		c.cssDeleteRule(s, nil, cssArgIndex(call.Argument(0), 0))
		return goja.Undefined()
	})
	css.method("replaceSync", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		if !s.constructed {
			c.throwDOM("NotAllowedError", "Can't call replaceSync on non-constructed CSSStyleSheets.")
		}
		c.cssReplaceSheet(s, argString(call, 0))
		return goja.Undefined()
	})
	css.method("replace", func(call goja.FunctionCall) goja.Value {
		s := c.cssThisSheet(call.This)
		if !s.constructed {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Can't call replace on non-constructed CSSStyleSheets."))
		}
		if s.pending > 0 {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Can't call replace on a CSSStyleSheet that is being replaced."))
		}
		c.cssReplaceSheet(s, argString(call, 0))
		return c.resolvedPromise(s.obj)
	})

	// CSSRule and subclasses
	rule := c.defineClass("CSSRule", nil, nil)
	for name, v := range map[string]int{"STYLE_RULE": 1, "CHARSET_RULE": 2, "IMPORT_RULE": 3, "MEDIA_RULE": 4,
		"FONT_FACE_RULE": 5, "PAGE_RULE": 6, "KEYFRAMES_RULE": 7, "KEYFRAME_RULE": 8, "MARGIN_RULE": 9,
		"NAMESPACE_RULE": 10, "COUNTER_STYLE_RULE": 11, "SUPPORTS_RULE": 12, "DOCUMENT_RULE": 13,
		"FONT_FEATURE_VALUES_RULE": 14, "VIEWPORT_RULE": 15, "REGION_STYLE_RULE": 16} {
		rule.constant(name, v)
	}
	rule.getter("type", func(this goja.Value) goja.Value { return vm.ToValue(cssRuleTypeNumbers[c.cssThisRule(this).kind]) })
	rule.accessor("cssText", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).cssText()) },
		func(this goja.Value, v goja.Value) {})
	rule.getter("parentRule", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.parent == nil {
			return goja.Null()
		}
		return c.cssRuleObject(r.parent)
	})
	rule.getter("parentStyleSheet", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.sheet == nil {
			return goja.Null()
		}
		return c.cssSheetObject(r.sheet)
	})

	grouping := c.defineClass("CSSGroupingRule", rule, nil)
	groupMethods := func(cl *class) {
		cl.getter("cssRules", func(this goja.Value) goja.Value { return c.cssChildRules(c.cssThisRule(this)) })
		cl.method("insertRule", func(call goja.FunctionCall) goja.Value {
			r := c.cssThisRule(call.This)
			if len(call.Arguments) == 0 {
				c.throwType("Failed to execute 'insertRule': 1 argument required, but only 0 present.")
			}
			return vm.ToValue(c.cssInsertRule(r.sheet, r, argString(call, 0), cssArgIndex(call.Argument(1), 0), false))
		})
		cl.method("deleteRule", func(call goja.FunctionCall) goja.Value {
			r := c.cssThisRule(call.This)
			c.cssDeleteRule(r.sheet, r, cssArgIndex(call.Argument(0), 0))
			return goja.Undefined()
		})
	}
	groupMethods(grouping)
	cond := c.defineClass("CSSConditionRule", grouping, nil)
	cond.getter("conditionText", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.kind == cssRuleMedia {
			return vm.ToValue(r.media.text())
		}
		return vm.ToValue(r.condition)
	})
	media := c.defineClass("CSSMediaRule", cond, nil)
	media.accessor("media", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		return c.cssMediaObject(r.media)
	}, func(this goja.Value, v goja.Value) {
		r := c.cssThisRule(this)
		s := ""
		if !goja.IsNull(v) {
			s = v.String()
		}
		r.media.setText(s)
		c.cssChanged()
	})
	media.getter("matches", func(this goja.Value) goja.Value { return vm.ToValue(c.cssMediaMatches(c.cssThisRule(this).media)) })
	c.defineClass("CSSSupportsRule", cond, nil)
	container := c.defineClass("CSSContainerRule", cond, nil)
	container.getter("containerName", func(this goja.Value) goja.Value {
		name, _ := cssSplitContainerPrelude(c.cssThisRule(this).condition)
		return vm.ToValue(name)
	})
	container.getter("containerQuery", func(this goja.Value) goja.Value {
		_, q := cssSplitContainerPrelude(c.cssThisRule(this).condition)
		return vm.ToValue(q)
	})

	styleRule := c.defineClass("CSSStyleRule", grouping, nil)
	styleRule.accessor("selectorText", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisRule(this).selText)
	}, func(this goja.Value, v goja.Value) {
		r := c.cssThisRule(this)
		nested := r.parent != nil && (r.parent.kind == cssRuleStyle || r.parent.inStyleRule() || r.parent.kind == cssRuleScope)
		sl, ok := cssParseSelectorList(cssParseComponents(v.String()), nested)
		if !ok {
			return
		}
		r.sel = sl
		r.selText = sl.String()
		r.resolved, r.resolvedFor = nil, nil
		c.cssChanged()
	})
	styleRule.getter("style", func(this goja.Value) goja.Value { return c.cssRuleStyle(c.cssThisRule(this)) })

	importRule := c.defineClass("CSSImportRule", rule, nil)
	importRule.getter("href", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).href) })
	importRule.accessor("media", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.media == nil {
			r.media = &cssMediaList{}
		}
		return c.cssMediaObject(r.media)
	}, func(this goja.Value, v goja.Value) {
		r := c.cssThisRule(this)
		if r.media == nil {
			r.media = &cssMediaList{}
		}
		r.media.setText(v.String())
		c.cssChanged()
	})
	importRule.getter("styleSheet", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.importSheet == nil {
			return goja.Null()
		}
		return c.cssSheetObject(r.importSheet)
	})
	importRule.getter("layerName", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if !r.hasLayer {
			return goja.Null()
		}
		return vm.ToValue(r.importLayer)
	})
	importRule.getter("supportsText", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.supportsText == "" {
			return goja.Null()
		}
		return vm.ToValue(r.supportsText)
	})

	styleGetter := func(this goja.Value) goja.Value { return c.cssRuleStyle(c.cssThisRule(this)) }
	c.defineClass("CSSFontFaceRule", rule, nil).getter("style", styleGetter)
	page := c.defineClass("CSSPageRule", grouping, nil)
	page.getter("style", styleGetter)
	page.accessor("selectorText", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).prelude) },
		func(this goja.Value, v goja.Value) {
			r := c.cssThisRule(this)
			s := strings.TrimSpace(v.String())
			if s == "" || strings.HasPrefix(s, ":") || cssValidIdentStart(s) {
				r.prelude = s
			}
		})
	c.defineClass("CSSMarginRule", rule, nil).getter("style", styleGetter).getter("name", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisRule(this).name)
	})
	nd := c.defineClass("CSSNestedDeclarations", rule, nil)
	nd.getter("style", styleGetter)

	kfs := c.defineClass("CSSKeyframesRule", rule, nil)
	kfs.accessor("name", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) },
		func(this goja.Value, v goja.Value) {
			c.cssThisRule(this).name = v.String()
			c.cssChanged()
		})
	kfs.getter("cssRules", func(this goja.Value) goja.Value { return c.cssChildRules(c.cssThisRule(this)) })
	kfs.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(c.cssThisRule(this).children)) })
	kfs.method("appendRule", func(call goja.FunctionCall) goja.Value {
		r := c.cssThisRule(call.This)
		bc := &cssBuildCtx{c: c, sheet: r.sheet}
		raws := cssRulesFromValues(cssParseComponents(argString(call, 0)))
		if len(raws) != 1 || raws[0].at {
			return goja.Undefined()
		}
		if k := bc.buildKeyframe(raws[0], r); k != nil {
			k.parent = r
			k.sheet = r.sheet
			r.children = append(r.children, k)
			c.cssChanged()
		}
		return goja.Undefined()
	})
	findKey := func(r *cssRule, key string) int {
		kt, ok := cssParseKeyText(cssParseComponents(key))
		if !ok {
			return -1
		}
		for i := len(r.children) - 1; i >= 0; i-- {
			if r.children[i].name == kt {
				return i
			}
		}
		return -1
	}
	kfs.method("deleteRule", func(call goja.FunctionCall) goja.Value {
		r := c.cssThisRule(call.This)
		if i := findKey(r, argString(call, 0)); i >= 0 {
			r.children[i].parent = nil
			r.children = append(r.children[:i:i], r.children[i+1:]...)
			c.cssChanged()
		}
		return goja.Undefined()
	})
	kfs.method("findRule", func(call goja.FunctionCall) goja.Value {
		r := c.cssThisRule(call.This)
		if i := findKey(r, argString(call, 0)); i >= 0 {
			return c.cssRuleObject(r.children[i])
		}
		return goja.Null()
	})
	kf := c.defineClass("CSSKeyframeRule", rule, nil)
	kf.accessor("keyText", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) },
		func(this goja.Value, v goja.Value) {
			r := c.cssThisRule(this)
			kt, ok := cssParseKeyText(cssParseComponents(v.String()))
			if !ok {
				c.throwDOM("SyntaxError", "The key '"+v.String()+"' is invalid and cannot be parsed")
			}
			r.name = kt
			c.cssChanged()
		})
	kf.getter("style", styleGetter)

	ns := c.defineClass("CSSNamespaceRule", rule, nil)
	ns.getter("namespaceURI", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).href) })
	ns.getter("prefix", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).nsPrefix) })

	lb := c.defineClass("CSSLayerBlockRule", grouping, nil)
	lb.getter("name", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) })
	ls := c.defineClass("CSSLayerStatementRule", rule, nil)
	ls.getter("nameList", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		items := make([]any, len(r.layerNames))
		for i, n := range r.layerNames {
			items[i] = n
		}
		arr := vm.NewArray(items...)
		c.cssFreeze(arr)
		return arr
	})
	scope := c.defineClass("CSSScopeRule", grouping, nil)
	scope.getter("start", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.scopeStart == nil {
			return goja.Null()
		}
		return vm.ToValue(r.scopeStartText)
	})
	scope.getter("end", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.scopeEnd == nil {
			return goja.Null()
		}
		return vm.ToValue(r.scopeEndText)
	})
	c.defineClass("CSSStartingStyleRule", grouping, nil)
	cs := c.defineClass("CSSCounterStyleRule", rule, nil)
	cs.getter("name", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) })
	for _, d := range []string{"system", "symbols", "additiveSymbols", "negative", "prefix", "suffix", "range", "pad", "speakAs", "fallback"} {
		desc := cssPropName(d)
		cs.getter(d, func(this goja.Value) goja.Value {
			r := c.cssThisRule(this)
			if r.decls == nil {
				return vm.ToValue("")
			}
			return vm.ToValue(r.decls.get(desc))
		})
	}
	prop := c.defineClass("CSSPropertyRule", rule, nil)
	prop.getter("name", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) })
	prop.getter("syntax", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		s := r.decls.get("syntax")
		return vm.ToValue(strings.Trim(s, "\""))
	})
	prop.getter("inherits", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisRule(this).decls.get("inherits") == "true")
	})
	prop.getter("initialValue", func(this goja.Value) goja.Value {
		r := c.cssThisRule(this)
		if r.decls.find("initial-value") < 0 {
			return goja.Null()
		}
		return vm.ToValue(r.decls.get("initial-value"))
	})
	ffv := c.defineClass("CSSFontFeatureValuesRule", rule, nil)
	ffv.getter("fontFamily", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).prelude) })
	fpv := c.defineClass("CSSFontPaletteValuesRule", rule, nil)
	fpv.getter("name", func(this goja.Value) goja.Value { return vm.ToValue(c.cssThisRule(this).name) })
	c.defineClass("CSSViewTransitionRule", rule, nil)
	c.defineClass("CSSPositionTryRule", rule, nil).getter("style", styleGetter).getter("name", func(this goja.Value) goja.Value {
		return vm.ToValue(c.cssThisRule(this).name)
	})

	c.cssInstallStyleDecl()
	_ = c.window.DefineDataProperty("__pandaCSS", c.cssNatives(), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

func toObject(v goja.Value) *goja.Object {
	o, _ := v.(*goja.Object)
	return o
}

func cssValidIdentStart(s string) bool {
	if s == "" {
		return false
	}
	r := s[0]
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-' || r >= 0x80
}

// cssSplitContainerPrelude separates an optional container name from the
// query.
func cssSplitContainerPrelude(cond string) (string, string) {
	vals := cssTrimWS(cssParseComponents(cond))
	if len(vals) > 0 && vals[0].isToken(tkIdent) && !vals[0].isIdent("not") && !vals[0].isIdent("style") {
		return vals[0].tok.value, strings.TrimSpace(cssSerializeValues(vals[1:]))
	}
	return "", cond
}

func (c *Context) cssFreeze(o *goja.Object) {
	if freeze, ok := goja.AssertFunction(c.vm.Get("Object").(*goja.Object).Get("freeze")); ok {
		_, _ = freeze(goja.Undefined(), o)
	}
}

// ---------------------------------------------------------------------------
// Element sheets

// cssStyleSheetFor returns the sheet of a connected <style> element,
// creating or re-creating it when its text or media changed.
func (c *Context) cssStyleSheetFor(n *html.Node) *cssSheet {
	st := c.cssState()
	if !c.isConnected(n) || !cssStyleTypeOK(n) {
		if s := st.elemSheets[n]; s != nil {
			s.ownerNode = nil
			delete(st.elemSheets, n)
		}
		return nil
	}
	text := cssChildText(n)
	media, _ := getAttr(n, "media")
	title := ""
	if rootOf(n) == c.doc {
		title = attr(n, "title")
	}
	s := st.elemSheets[n]
	if s != nil && s.srcText == text && s.srcMedia == media {
		s.title = title
		return s
	}
	disabled := false
	if s != nil {
		s.ownerNode = nil
		disabled = s.disabled
		_ = disabled
	}
	s = &cssSheet{c: c, ownerNode: n, srcText: text, srcMedia: media, title: title, loaded: true, quirks: c.cssQuirksMode(n)}
	s.media = cssParseMediaListText(media)
	s.media.onChange = func() { setAttrRaw(n, "media", s.media.text()); s.srcMedia = s.media.text() }
	s.rules = cssParseSheetText(c, s, text)
	st.elemSheets[n] = s
	st.version++
	c.cssLoadImports(s)
	return s
}

// cssChildText is the concatenation of an element's text node children.
func cssChildText(n *html.Node) string {
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			sb.WriteString(ch.Data)
		}
	}
	return sb.String()
}
