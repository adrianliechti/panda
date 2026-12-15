package browser

// CSSStyleDeclaration: inline styles (element.style), rule styles
// (rule.style) and computed styles (getComputedStyle).

import (
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

type cssDeclKind uint8

const (
	sdInline cssDeclKind = iota
	sdRule
	sdComputed
)

type cssStyleDecl struct {
	c      *Context
	kind   cssDeclKind
	n      *html.Node
	pseudo string
	rule   *cssRule
	blk    *cssDeclBlock
	// inline: the attribute text blk was parsed from
	inlineText string
	parsed     bool
	extra      map[string]goja.Value
	extraKeys  []string
}

func (d *cssStyleDecl) block() *cssDeclBlock {
	switch d.kind {
	case sdInline:
		s := attr(d.n, "style")
		if !d.parsed || s != d.inlineText {
			d.blk = cssParseInlineStyle(s, d.c.cssQuirksMode(d.n))
			d.inlineText = s
			d.parsed = true
		}
		return d.blk
	case sdRule:
		if d.rule.decls == nil {
			d.rule.decls = &cssDeclBlock{rule: d.rule}
		}
		return d.rule.decls
	}
	if d.blk == nil {
		d.blk = &cssDeclBlock{}
	}
	return d.blk
}

// changed propagates a mutation of the block.
func (d *cssStyleDecl) changed() {
	switch d.kind {
	case sdInline:
		text := d.blk.cssText()
		d.inlineText = text
		d.c.setAttribute(d.n, "style", text)
		d.inlineText = attr(d.n, "style")
	case sdRule:
		d.c.cssChanged()
	}
}

// cssJSPropName maps a JS property key of a CSSStyleDeclaration to a CSS
// property name.
func cssJSPropName(key string) (string, bool) {
	if key == "" || len(key) > 64 {
		return "", false
	}
	if key == "cssFloat" {
		return "float", true
	}
	var name string
	if strings.ContainsRune(key, '-') {
		for _, r := range key {
			if r >= 'A' && r <= 'Z' {
				return "", false
			}
		}
		name = key
	} else {
		var sb strings.Builder
		for i, r := range key {
			switch {
			case r >= 'A' && r <= 'Z':
				if i == 0 {
					if !strings.HasPrefix(key, "Webkit") {
						return "", false
					}
					sb.WriteByte('-')
					sb.WriteRune(r + 32)
					continue
				}
				sb.WriteByte('-')
				sb.WriteRune(r + 32)
			case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
				sb.WriteRune(r)
			default:
				return "", false
			}
		}
		name = sb.String()
		if strings.HasPrefix(name, "webkit-") {
			name = "-" + name
		}
	}
	if strings.HasPrefix(name, "--") || !cssKnownProperty(name) {
		return "", false
	}
	return name, true
}

// get returns a property's value (name lowercase, or a custom property).
func (d *cssStyleDecl) get(name string) string {
	if d.kind == sdComputed {
		return d.c.cssComputedValue(d.n, d.pseudo, name)
	}
	if !strings.HasPrefix(name, "--") {
		name = cssCanonicalProperty(name)
		if name == "" {
			return ""
		}
	}
	return d.block().get(name)
}

func (d *cssStyleDecl) names() []string {
	if d.kind == sdComputed {
		if !d.c.cssHasComputedStyle(d.n) {
			return nil
		}
		return cssComputedList
	}
	return d.block().names()
}

func (d *cssStyleDecl) readOnly(prop string) {
	if d.kind == sdComputed {
		d.c.throwDOM("NoModificationAllowedError", "Failed to set the '"+prop+"' property on 'CSSStyleDeclaration': These styles are computed, and therefore the '"+prop+"' property is read-only.")
	}
}

// setProperty implements CSSStyleDeclaration.setProperty.
func (d *cssStyleDecl) setProperty(name, value, priority string) {
	d.readOnly(name)
	if !strings.HasPrefix(name, "--") {
		name = strings.ToLower(name)
		if !cssKnownProperty(name) {
			return
		}
	}
	if strings.TrimSpace(value) == "" {
		d.removeProperty(name)
		return
	}
	priority = strings.ToLower(priority)
	if priority != "" && priority != "important" {
		return
	}
	vals := cssParseComponents(value)
	for i := range vals {
		v := &vals[i]
		if v.isToken(tkSemicolon) || v.isToken(tkRBrace) || v.block == '{' {
			return
		}
		if v.isDelim("!") && !strings.HasPrefix(name, "--") {
			return
		}
	}
	b := d.block()
	before := b.cssText()
	if !cssBlockSet(b, name, vals, priority == "important", false) {
		return
	}
	if b.cssText() == before {
		return // not updated: the style attribute keeps its text
	}
	d.changed()
}

func (d *cssStyleDecl) removeProperty(name string) string {
	d.readOnly(name)
	if !strings.HasPrefix(name, "--") {
		name = strings.ToLower(name)
		if c := cssCanonicalProperty(name); c != "" {
			name = c
		}
	}
	b := d.block()
	old := b.get(name)
	before := len(b.decls)
	b.remove(name)
	if len(b.decls) != before {
		d.changed()
	}
	return old
}

func (d *cssStyleDecl) Get(key string) goja.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		ns := d.names()
		if i >= 0 && i < len(ns) {
			return d.c.vm.ToValue(ns[i])
		}
		return nil
	}
	if v, ok := d.extra[key]; ok {
		return v
	}
	name, ok := cssJSPropName(key)
	if !ok {
		return nil
	}
	return d.c.vm.ToValue(d.get(name))
}

func (d *cssStyleDecl) Set(key string, val goja.Value) bool {
	if _, err := strconv.Atoi(key); err == nil {
		return true
	}
	name, ok := cssJSPropName(key)
	if !ok {
		if d.extra == nil {
			d.extra = map[string]goja.Value{}
		}
		if _, had := d.extra[key]; !had {
			d.extraKeys = append(d.extraKeys, key)
		}
		d.extra[key] = val
		return true
	}
	v := ""
	if val != nil && !goja.IsNull(val) {
		v = val.String()
	}
	d.c.ceScope(func() { d.setProperty(name, v, "") })
	return true
}

func (d *cssStyleDecl) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(d.names())
	}
	if _, ok := d.extra[key]; ok {
		return true
	}
	_, ok := cssJSPropName(key)
	return ok
}

func (d *cssStyleDecl) Delete(key string) bool {
	if _, ok := d.extra[key]; ok {
		delete(d.extra, key)
		for i, k := range d.extraKeys {
			if k == key {
				d.extraKeys = append(d.extraKeys[:i], d.extraKeys[i+1:]...)
				break
			}
		}
		return true
	}
	if _, ok := cssJSPropName(key); ok {
		return false
	}
	return true
}

func (d *cssStyleDecl) Keys() []string {
	n := len(d.names())
	keys := make([]string, 0, n+len(d.extraKeys))
	for i := 0; i < n; i++ {
		keys = append(keys, strconv.Itoa(i))
	}
	return append(keys, d.extraKeys...)
}

func (c *Context) cssDeclObject(d *cssStyleDecl) *goja.Object {
	o := c.vm.NewDynamicObject(d)
	_ = o.SetPrototype(c.classes["CSSStyleDeclaration"].proto)
	c.cssState().declObjs[o] = d
	return o
}

// cssInlineStyle returns element.style.
func (c *Context) cssInlineStyle(n *html.Node) goja.Value {
	st := c.cssState()
	if o := st.inlineObjs[n]; o != nil {
		return o
	}
	o := c.cssDeclObject(&cssStyleDecl{c: c, kind: sdInline, n: n})
	st.inlineObjs[n] = o
	return o
}

// cssRuleStyle returns rule.style.
func (c *Context) cssRuleStyle(r *cssRule) goja.Value {
	if r.styleObj != nil {
		return r.styleObj
	}
	if r.decls == nil {
		r.decls = &cssDeclBlock{rule: r}
	}
	o := c.cssDeclObject(&cssStyleDecl{c: c, kind: sdRule, rule: r})
	r.styleObj = o
	return o
}

// cssComputedStyle returns a new live computed style object.
func (c *Context) cssComputedStyle(n *html.Node, pseudo string) goja.Value {
	return c.cssDeclObject(&cssStyleDecl{c: c, kind: sdComputed, n: n, pseudo: pseudo})
}

func (c *Context) cssInstallStyleDecl() {
	vm := c.vm
	st := c.cssState()
	cl := c.defineClass("CSSStyleDeclaration", nil, nil)
	get := func(this goja.Value) *cssStyleDecl {
		o, _ := this.(*goja.Object)
		if d := st.declObjs[o]; d != nil {
			return d
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.accessor("cssText", func(this goja.Value) goja.Value {
		d := get(this)
		if d.kind == sdComputed {
			return vm.ToValue("")
		}
		return vm.ToValue(d.block().cssText())
	}, func(this goja.Value, v goja.Value) {
		d := get(this)
		if d.kind == sdComputed {
			c.throwDOM("NoModificationAllowedError", "Failed to set the 'cssText' property on 'CSSStyleDeclaration': These styles are computed, and therefore read-only.")
		}
		s := ""
		if !goja.IsNull(v) {
			s = v.String()
		}
		d.block().setCSSText(s)
		d.changed()
	})
	cl.getter("length", func(this goja.Value) goja.Value { return vm.ToValue(len(get(this).names())) })
	cl.getter("parentRule", func(this goja.Value) goja.Value {
		d := get(this)
		if d.kind == sdRule {
			return c.cssRuleObject(d.rule)
		}
		return goja.Null()
	})
	cl.accessor("cssFloat", func(this goja.Value) goja.Value { return vm.ToValue(get(this).get("float")) },
		func(this goja.Value, v goja.Value) {
			s := ""
			if !goja.IsNull(v) {
				s = v.String()
			}
			get(this).setProperty("float", s, "")
		})
	cl.method("getPropertyValue", func(call goja.FunctionCall) goja.Value {
		name := argString(call, 0)
		if !strings.HasPrefix(name, "--") {
			name = strings.ToLower(name)
		}
		return vm.ToValue(get(call.This).get(name))
	})
	cl.method("getPropertyPriority", func(call goja.FunctionCall) goja.Value {
		d := get(call.This)
		if d.kind == sdComputed {
			return vm.ToValue("")
		}
		name := argString(call, 0)
		if !strings.HasPrefix(name, "--") {
			name = cssCanonicalProperty(strings.ToLower(name))
		}
		return vm.ToValue(d.block().priority(name))
	})
	cl.method("setProperty", func(call goja.FunctionCall) goja.Value {
		d := get(call.This)
		val := ""
		if v := call.Argument(1); !goja.IsNull(v) && !goja.IsUndefined(v) {
			val = v.String()
		} else if goja.IsUndefined(v) && len(call.Arguments) > 1 {
			val = "undefined"
		}
		prio := ""
		if p := call.Argument(2); !goja.IsUndefined(p) && !goja.IsNull(p) {
			prio = p.String()
		}
		d.setProperty(argString(call, 0), val, prio)
		return goja.Undefined()
	})
	cl.method("removeProperty", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(get(call.This).removeProperty(argString(call, 0)))
	})
	cl.method("item", func(call goja.FunctionCall) goja.Value {
		ns := get(call.This).names()
		i := cssArgIndex(call.Argument(0), 0)
		if i < 0 || i >= len(ns) {
			return vm.ToValue("")
		}
		return vm.ToValue(ns[i])
	})
}
