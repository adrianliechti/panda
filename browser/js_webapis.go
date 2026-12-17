package browser

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"panda/js"
)

// installWebAPIHelpers adds the native helpers used by webapis.js to the
// helper object N: firing trusted events from JS-implemented interfaces and
// the permissions policy of the frames containing this document.
func (c *Context) installWebAPIHelpers(n *js.Object) {
	vm := c.realm
	// dispatchTrusted(target, event) dispatches event as a user-agent
	// (isTrusted) event and returns dispatchEvent's result.
	_ = n.Set("dispatchTrusted", newFn(vm, "dispatchTrusted", func(call *js.Call) (js.Value, error) {
		t, ok := asObj(call.Arg(0))
		ev, ok2 := asObj(call.Arg(1))
		if !ok || !ok2 || c.events[ev] == nil {
			return js.Undefined, js.TypeError("dispatchTrusted: invalid target or event")
		}
		es := c.events[ev]
		if es.dispatching {
			return js.Undefined, js.DOMException("InvalidStateError", "The event is already being dispatched.")
		}
		es.trusted = true
		return js.Bool(c.dispatch(t, ev)), nil
	}))
	// shadowSetHTMLUnsafe(shadowRoot, html) parses html with declarative
	// shadow roots in the context of the host and replaces the shadow
	// root's children (ShadowRoot.setHTMLUnsafe).
	_ = n.Set("shadowSetHTMLUnsafe", newFn(vm, "shadowSetHTMLUnsafe", func(call *js.Call) (js.Value, error) {
		root := c.nodeArg(call.Arg(0))
		host := c.shadowHosts[root]
		if host == nil {
			return js.Undefined, js.TypeError("shadowSetHTMLUnsafe: not a shadow root")
		}
		html := call.String(1)
		c.ceScope(func() { // a [CEReactions] method
			c.dsdParse, c.dsdNoContextHost = true, true
			defer func() { c.dsdParse, c.dsdNoContextHost = false, false }()
			c.replaceChildren(root, c.parseFragment(html, host))
		})
		return js.Undefined, nil
	}))
	// parseHTMLFor(parent, html, runScripts) parses html with the HTML
	// parser (also in XML documents) and declarative shadow roots, in the
	// context of the element that children of parent are parsed in: parent
	// itself, a shadow root's host or a template content's template. It
	// returns a DocumentFragment, or null when parent has no such element
	// (the HTML parsing methods). With runScripts, the fragment's scripts
	// run once inserted.
	_ = n.Set("parseHTMLFor", newFn(vm, "parseHTMLFor", func(call *js.Call) (js.Value, error) {
		parent := c.nodeArg(call.Arg(0))
		if parent == nil {
			return js.Null, nil
		}
		ctx := parent
		if host := c.shadowHosts[parent]; host != nil {
			ctx = host
		} else if c.isFragment(parent) {
			if ctx = c.templateHostOf(parent); ctx == nil {
				return js.Null, nil
			}
		} else if parent.Type != html.ElementNode {
			return js.Null, nil
		}
		markup := call.String(1)
		var nodes []*html.Node
		c.ceScope(func() {
			c.dsdParse, c.dsdNoContextHost, c.forceHTMLParse = true, true, true
			defer func() { c.dsdParse, c.dsdNoContextHost, c.forceHTMLParse = false, false, false }()
			nodes = c.parseFragment(markup, ctx)
		})
		frag := c.createdIn(c.ownerDocument(ctx), c.newFragment())
		for _, x := range nodes {
			frag.AppendChild(x)
		}
		if call.Bool(2) {
			c.unmarkScripts(frag)
		}
		return c.wrap(frag), nil
	}))
	// policyAllows(feature) reports whether the permissions policy lets this
	// document use feature (one whose default allowlist is 'self').
	_ = n.Set("policyAllows", newFn(vm, "policyAllows", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.policyAllows(call.String(0))), nil
	}))
}

// policyAllows walks up the frame tree applying each container's allow
// attribute ("feature [allowlist]") or, when the feature isn't declared
// there, the default 'self' allowlist.
func (c *Context) policyAllows(feature string) bool {
	for f := c.bctx(); f != nil && f.parent != nil; f = f.parent {
		if f.owner == nil || f.element == nil || f.ctx == nil {
			return false
		}
		origin, parentOrigin := f.ctx.origin(), f.owner.origin()
		allow, _ := getAttr(f.element, "allow")
		list, declared := allowlistFor(allow, feature)
		if !declared {
			if origin != parentOrigin || origin == "null" {
				return false
			}
			continue
		}
		src := ""
		if s, ok := getAttr(f.element, "src"); ok {
			if u, err := f.owner.resolve(s); err == nil {
				src = urlOrigin(u)
			}
		}
		if len(list) == 0 {
			list = []string{"'src'"}
		}
		allowed := false
		for _, t := range list {
			switch t {
			case "*":
				allowed = true
			case "'self'":
				allowed = allowed || origin == parentOrigin
			case "'src'":
				allowed = allowed || origin == src
			case "'none'":
			default:
				if u, err := url.Parse(t); err == nil && urlOrigin(u) == origin {
					allowed = true
				}
			}
		}
		if !allowed || origin == "null" && !allowlistHas(list, "*") {
			return false
		}
	}
	return true
}

// allowlistFor finds feature's directive in an iframe allow attribute.
func allowlistFor(allow, feature string) ([]string, bool) {
	for _, d := range strings.Split(allow, ";") {
		if fs := strings.Fields(d); len(fs) > 0 && fs[0] == feature {
			return fs[1:], true
		}
	}
	return nil, false
}

func allowlistHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
