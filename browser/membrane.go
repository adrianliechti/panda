package browser

import (
	"golang.org/x/net/html"

	"panda/js"
)

// Cross-realm access.
//
// Every browsing context (top-level page, iframe, popup) and worker has its
// own Context and realm, and all realms of a page share one js.Runtime
// (jsruntime.go). Objects therefore pass between realms directly: a frame's
// document, nodes, functions and promises are the same objects in every
// realm. What the goja-era membrane did and is still needed:
//
//   - windows of other browsing contexts are seen through WindowProxy
//     objects (frames.go, windowFor) that forward to the frame's current
//     Window, so they survive navigations and enforce cross-origin rules;
//     importValue maps a realm's global object (and another realm's
//     WindowProxy) to the proxy the receiving realm uses;
//   - the incumbent realm stack (pushRealm), which approximates the
//     incumbent/entry settings objects;
//   - a native of one realm invoked on another realm's wrapper runs the
//     member of that object's own realm (class.boundary in context.go).

// frameRealm holds the per-Context state used by frames.
type frameRealm struct {
	frame    *frame
	children map[*html.Node]*frame

	// origin and base override the document's for about:blank and srcdoc
	// documents, which inherit them from their creator.
	origin string
	base   string

	// frames of this document in tree order, cached by mutation version.
	list        []*frame
	listVersion int

	initialBlank bool                  // the initial about:blank document of its frame
	currentEvent js.Value              // window.event
	xoLocations  map[*frame]*js.Object // cross-origin Location views
	delayCount   int                   // child navigations delaying this document's load event
	loadWaiter   func()                // the rest of the load steps, once nothing delays them

	winProxies   map[*frame]*js.Object // WindowProxy objects this realm uses
	winFrames    map[*js.Object]*frame
	proxyFactory callable
}

func (c *Context) fx() *frameRealm {
	if c.fr == nil {
		c.fr = &frameRealm{
			children:    map[*html.Node]*frame{},
			winProxies:  map[*frame]*js.Object{},
			winFrames:   map[*js.Object]*frame{},
			listVersion: -1,
		}
	}
	return c.fr
}

// pushRealm records the realm on whose behalf the code that follows runs
// (an approximation of the incumbent/entry settings object).
func (c *Context) pushRealm(r *Context) func() {
	pf := c.page.pf()
	pf.realms = append(pf.realms, r)
	n := len(pf.realms)
	return func() {
		if len(pf.realms) >= n {
			pf.realms = pf.realms[:n-1]
		}
	}
}

// incumbent returns the realm of the script that is calling into c, or c.
func (c *Context) incumbent() *Context {
	pf := c.page.pf()
	if n := len(pf.realms); n > 0 && pf.realms[n-1] != nil {
		return pf.realms[n-1]
	}
	return c
}

// callIn runs f on behalf of realm c with realm src's objects. Realms share
// the runtime, so this only records c as the incumbent realm.
func (c *Context) callIn(src *Context, f func()) {
	if src == c || src == nil {
		f()
		return
	}
	defer c.pushRealm(c)()
	f()
}

func (c *Context) importArgs(src *Context, args []js.Value) []js.Value {
	out := make([]js.Value, len(args))
	for i, a := range args {
		out[i] = c.importValue(src, a)
	}
	return out
}

// importValue returns how the value v of realm src is seen from realm c:
// the same value, except that windows of other browsing contexts are
// replaced by c's WindowProxy for them.
func (c *Context) importValue(src *Context, v js.Value) js.Value {
	o := v.Object()
	if o == nil {
		return v
	}
	if f := c.page.windowFrame(o); f != nil {
		return c.windowFor(f)
	}
	return v
}

// windowFrame returns the browsing context whose Window is o (a realm's
// global object or any realm's WindowProxy), or nil.
func (p *Page) windowFrame(o *js.Object) *frame {
	for _, d := range append([]*Context{p.ctx}, p.frameContexts()...) {
		if d == nil || d.fr == nil {
			continue
		}
		if o == d.window && d.fr.frame != nil {
			return d.fr.frame
		}
		if f := d.fr.winFrames[o]; f != nil {
			return f
		}
	}
	return nil
}

// foreignTarget returns the realm and object behind v when v is an event
// of another realm of the page, or the current Window behind one of c's
// WindowProxy objects.
func (c *Context) foreignTarget(v js.Value) (*Context, *js.Object) {
	o := v.Object()
	if o == nil {
		return nil, nil
	}
	if c.fr != nil {
		if f := c.fr.winFrames[o]; f != nil && f.ctx != nil && f.ctx != c {
			return f.ctx, f.ctx.window
		}
	}
	if c.events[o] != nil {
		return nil, nil
	}
	for _, d := range append([]*Context{c.page.ctx}, c.page.frameContexts()...) {
		if d != nil && d != c && d.events[o] != nil {
			return d, o
		}
	}
	return nil, nil
}

// forwardThis, forwardGet and forwardSet handled natives invoked on
// another realm's proxy in the goja era; a shared runtime has no such
// proxies (see class.boundary), so they never forward.
func (c *Context) forwardThis(call *js.Call, name string) (js.Value, bool) {
	return js.Undefined, false
}
func (c *Context) forwardGet(this js.Value, name string) (js.Value, bool) { return js.Undefined, false }
func (c *Context) forwardSet(this js.Value, name string, v js.Value) bool { return false }

// hasProperty implements `key in o`.
func (c *Context) hasProperty(o *js.Object, key string) bool {
	ok, err := o.Has(key)
	return err == nil && ok
}
