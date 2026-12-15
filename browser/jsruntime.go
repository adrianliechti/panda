package browser

import (
	"golang.org/x/net/html"

	"panda/js"
)

// The page's JavaScript agent.
//
// Every document, frame, popup and worker of a page has its own realm
// (Context.realm), and all of them share one js.Runtime: they run on the
// page's event loop, so objects pass between realms directly (no
// membrane). Runtime-wide hooks find the realm's Context through
// Realm.Data.

// jsRuntime returns the page's runtime, creating it on first use.
func (p *Page) jsRuntime() *js.Runtime {
	if p.rt != nil {
		return p.rt
	}
	rt := js.New()
	rt.SetMaxCallStackSize(2000)
	rt.SetPromiseRejectionTracker(func(pr *js.Object, op js.RejectionOp) {
		if c := p.currentContext(); c != nil {
			c.trackRejection(pr, op)
		}
	})
	rt.SetErrorReporter(func(err error) {
		if c := p.currentContext(); c != nil {
			c.reportException(err)
		}
	})
	rt.SetModuleFetcher(p.fetchModule)
	rt.SetImportMeta(p.importMetaHook)
	p.rt = rt
	return rt
}

// ctxOf returns the Context of a realm (nil for the runtime's unused main
// realm).
func ctxOf(re *js.Realm) *Context {
	if re == nil {
		return nil
	}
	c, _ := re.Data().(*Context)
	return c
}

// currentContext returns the Context of the running JavaScript: the
// realm of the running function, else the innermost guarded realm, else
// the top-level document.
func (p *Page) currentContext() *Context {
	if p.rt != nil {
		if c := ctxOf(p.rt.CurrentRealm()); c != nil {
			return c
		}
	}
	if p.fx != nil {
		if n := len(p.fx.realms); n > 0 && p.fx.realms[n-1] != nil {
			return p.fx.realms[n-1]
		}
	}
	return p.ctx
}

// nodeOfObj returns the node behind a node wrapper of any realm of the
// page (the Node brand check: only node wrappers hold a node in their host
// slot), or nil.
func (c *Context) nodeOfObj(o *js.Object) *html.Node {
	if o == nil {
		return nil
	}
	n, _ := o.Host().(*html.Node)
	return n
}

// nodeWrappers returns the page's node -> wrapper map.
func (p *Page) nodeWrappers() map[*html.Node]*js.Object {
	if p.wrappers == nil {
		p.wrappers = map[*html.Node]*js.Object{}
	}
	return p.wrappers
}

// setWrapper records o, created by this realm, as n's wrapper.
func (c *Context) setWrapper(n *html.Node, o *js.Object) {
	c.wrappers[n] = o
	c.wrapped = append(c.wrapped, n)
}

// unmapWrappers forgets the wrappers this realm created.
func (c *Context) unmapWrappers() {
	for _, n := range c.wrapped {
		delete(c.wrappers, n)
	}
	c.wrapped = nil
}
