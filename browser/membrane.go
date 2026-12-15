package browser

import (
	"errors"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// Cross-realm membrane.
//
// Every browsing context (top-level page, iframe, popup) has its own Context
// and goja runtime. An object of one realm can't be used by another runtime,
// so when a value crosses from realm src to realm c it is imported: c gets a
// proxy that forwards every operation to the original object, running it in
// src. Proxies are cached per target object, so identity holds, and a proxy
// crossing back into the target's realm is unwrapped to the original.
//
// Kinds of proxies:
//   - functions: a real function of realm c (made by a small JS factory so it
//     is constructible when the target is) that calls the target in src with
//     this/arguments imported into src and imports the result or exception;
//   - prototypes (objects whose constructor.prototype is themselves): a plain
//     object with forwarding accessors for each own property (and own
//     symbol), whose [[Prototype]] is the import of the target's prototype,
//     so that instanceof against an imported constructor works and inherited
//     symbols (Symbol.iterator, Symbol.toStringTag) are found;
//   - arrays: a dynamic array;
//   - other objects: a dynamic object forwarding Get/Set/Has/Delete/Keys to
//     the target (Get walks the target's whole prototype chain, so accessors
//     run with the target as receiver);
//   - windows: a WindowProxy (frames.go) that forwards to the current Window
//     of a browsing context, so it survives navigations.

type foreignRef struct {
	src    *Context
	target *goja.Object
}

// frameRealm holds the per-Context state used by frames and the membrane.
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

	initialBlank bool                    // the initial about:blank document of its frame
	currentEvent goja.Value              // window.event
	xoLocations  map[*frame]*goja.Object // cross-origin Location views
	delayCount   int                     // child navigations delaying this document's load event
	loadWaiter   func()                  // the rest of the load steps, once nothing delays them

	imports    map[*goja.Object]*goja.Object // other realm's object -> local proxy
	foreign    map[*goja.Object]foreignRef   // local proxy -> other realm's object
	winProxies map[*frame]*goja.Object
	winFrames  map[*goja.Object]*frame

	tramp    goja.Callable
	ops      []func()
	factory  goja.Callable
	hasFn    goja.Callable
	fnProto  *goja.Object
	toString goja.Callable
}

func (c *Context) fx() *frameRealm {
	if c.fr == nil {
		c.fr = &frameRealm{
			children:    map[*html.Node]*frame{},
			imports:     map[*goja.Object]*goja.Object{},
			foreign:     map[*goja.Object]foreignRef{},
			winProxies:  map[*frame]*goja.Object{},
			winFrames:   map[*goja.Object]*frame{},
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

// callIn runs f inside src's runtime: exceptions thrown there (or by
// getters/setters f triggers) are rethrown in c as imported values.
func (c *Context) callIn(src *Context, f func()) {
	if src == c || src.vm == nil {
		f()
		return
	}
	r := src.fx()
	if r.tramp == nil {
		r.tramp, _ = goja.AssertFunction(src.vm.ToValue(func(goja.FunctionCall) goja.Value {
			r.ops[len(r.ops)-1]()
			return goja.Undefined()
		}))
	}
	r.ops = append(r.ops, f)
	n := len(r.ops)
	var err error
	func() {
		defer func() { r.ops = r.ops[:n-1] }()
		_, err = r.tramp(goja.Undefined())
	}()
	if err != nil {
		c.rethrow(src, err)
	}
}

// rethrow throws in c the error a call into src returned.
func (c *Context) rethrow(src *Context, err error) {
	var ex *goja.Exception
	if errors.As(err, &ex) {
		panic(c.importValue(src, ex.Value()))
	}
	panic(c.vm.NewGoError(err))
}

func (c *Context) importArgs(src *Context, args []goja.Value) []goja.Value {
	out := make([]goja.Value, len(args))
	for i, a := range args {
		out[i] = c.importValue(src, a)
	}
	return out
}

// importValue returns how the value v of realm src is seen from realm c.
func (c *Context) importValue(src *Context, v goja.Value) goja.Value {
	if v == nil {
		return goja.Undefined()
	}
	o, ok := v.(*goja.Object)
	if !ok || src == c || src == nil {
		return v
	}
	if sr := src.fr; sr != nil {
		if ref, ok := sr.foreign[o]; ok {
			if ref.src == c {
				return ref.target
			}
			return c.importValue(ref.src, ref.target)
		}
		if f := sr.winFrames[o]; f != nil {
			return c.windowFor(f)
		}
		if o == src.window && sr.frame != nil {
			return c.windowFor(sr.frame)
		}
	}
	r := c.fx()
	if p := r.imports[o]; p != nil {
		return p
	}
	return c.makeProxy(src, o)
}

// foreignTarget returns the object and realm behind a local proxy (or the
// current Window behind a WindowProxy).
func (c *Context) foreignTarget(v goja.Value) (*Context, *goja.Object) {
	o, ok := v.(*goja.Object)
	if !ok || c.fr == nil {
		return nil, nil
	}
	if ref, ok := c.fr.foreign[o]; ok {
		return ref.src, ref.target
	}
	if f := c.fr.winFrames[o]; f != nil && f.ctx != nil && f.ctx != c {
		return f.ctx, f.ctx.window
	}
	return nil, nil
}

// forwardThis calls method name on the real object when a native method of
// c is invoked on a proxy of another realm's object (e.g. a borrowed
// location.assign called on a frame's Location). ok is false when this is
// not foreign.
func (c *Context) forwardThis(call goja.FunctionCall, name string) (goja.Value, bool) {
	src, t := c.foreignTarget(call.This)
	if t == nil {
		return nil, false
	}
	var res goja.Value
	args := src.importArgs(c, call.Arguments)
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		fn, ok := goja.AssertFunction(t.Get(name))
		if !ok {
			panic(src.vm.NewTypeError("Illegal invocation"))
		}
		v, err := fn(t, args...)
		if err != nil {
			panic(err)
		}
		res = v
	})
	return c.importValue(src, res), true
}

// promiseThen returns c's Promise.prototype.then.
func (c *Context) promiseThen() *goja.Object {
	if pc, ok := c.vm.Get("Promise").(*goja.Object); ok {
		if proto, ok := pc.Get("prototype").(*goja.Object); ok {
			then, _ := proto.Get("then").(*goja.Object)
			return then
		}
	}
	return nil
}

func (c *Context) makeProxy(src *Context, o *goja.Object) goja.Value {
	if _, isFn := goja.AssertFunction(o); isFn {
		return c.makeFuncProxy(src, o)
	}
	protoLike := false
	isArray, isPromise := false, false
	c.callIn(src, func() {
		isArray = o.ClassName() == "Array"
		// goja's promises have class "Object" (o.Export() would convert
		// any other object deeply, so it's only tried for a dead realm's
		// values). A dead realm's promises are imported as local ones.
		if !isPromise && src.disposed && o.ClassName() == "Object" {
			if p, ok := o.Get("then").(*goja.Object); ok && p == src.promiseThen() {
				_, isPromise = o.Export().(*goja.Promise)
			}
		}
		if isArray || isPromise {
			return
		}
		if ctor, ok := o.Get("constructor").(*goja.Object); ok {
			if p, ok := ctor.Get("prototype").(*goja.Object); ok && p == o {
				protoLike = true
			}
		}
	})
	r := c.fx()
	var p *goja.Object
	switch {
	case isPromise:
		return c.importPromise(src, o)
	case protoLike:
		return c.makeProtoProxy(src, o)
	case isArray:
		p = c.vm.NewDynamicArray(&foreignArray{c: c, src: src, target: o})
	default:
		p = c.vm.NewDynamicObject(&foreignObject{c: c, src: src, target: o})
	}
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	if !isArray {
		var proto *goja.Object
		c.callIn(src, func() { proto = o.Prototype() })
		if proto == nil {
			_ = p.SetPrototype(nil)
		} else if pp, ok := c.importValue(src, proto).(*goja.Object); ok {
			_ = p.SetPrototype(pp)
		}
	}
	return p
}

// forwardAccessor defines name on p as an accessor reading and writing the
// property on the receiver's real object (or on target).
func (c *Context) forwardAccessor(p *goja.Object, src *Context, target *goja.Object, name string, sym *goja.Symbol) {
	recv := func(this goja.Value) *goja.Object {
		if s, t := c.foreignTarget(this); t != nil && s == src {
			return t
		}
		return target
	}
	get := c.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		t := recv(call.This)
		var v goja.Value
		c.callIn(src, func() {
			defer c.pushRealm(c)()
			if sym != nil {
				v = t.GetSymbol(sym)
			} else {
				v = t.Get(name)
			}
		})
		return c.importValue(src, v)
	})
	set := c.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		t := recv(call.This)
		val := src.importValue(c, call.Argument(0))
		c.callIn(src, func() {
			defer c.pushRealm(c)()
			var err error
			if sym != nil {
				err = t.SetSymbol(sym, val)
			} else {
				err = t.Set(name, val)
			}
			if err != nil {
				panic(err)
			}
		})
		return goja.Undefined()
	})
	if sym != nil {
		_ = p.DefineAccessorPropertySymbol(sym, get, set, goja.FLAG_TRUE, goja.FLAG_FALSE)
	} else {
		_ = p.DefineAccessorProperty(name, get, set, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
}

func (c *Context) makeProtoProxy(src *Context, o *goja.Object) goja.Value {
	r := c.fx()
	p := c.vm.NewObject()
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	var names []string
	var syms []*goja.Symbol
	var proto *goja.Object
	c.callIn(src, func() {
		names = o.GetOwnPropertyNames()
		syms = o.Symbols()
		proto = o.Prototype()
	})
	for _, k := range names {
		c.forwardAccessor(p, src, o, k, nil)
	}
	for _, s := range syms {
		c.forwardAccessor(p, src, o, "", s)
	}
	if proto == nil {
		_ = p.SetPrototype(nil)
	} else if pp, ok := c.importValue(src, proto).(*goja.Object); ok {
		_ = p.SetPrototype(pp)
	}
	return p
}

const funcFactorySrc = `'use strict'; (function (call, construct, isCtor) {
  if (isCtor) return function () { return new.target ? construct(...arguments) : call(this, ...arguments); };
  return ({ f() { return call(this, ...arguments); } }).f;
})`

func (c *Context) makeFuncProxy(src *Context, target *goja.Object) goja.Value {
	r := c.fx()
	if r.factory == nil {
		v, err := c.vm.RunString(funcFactorySrc)
		if err != nil {
			panic(err)
		}
		r.factory, _ = goja.AssertFunction(v)
		r.fnProto, _ = c.vm.Get("Function").(*goja.Object).Get("prototype").(*goja.Object)
	}
	fn, _ := goja.AssertFunction(target)
	ctor, isCtor := goja.AssertConstructor(target)
	native := src.isNativeFunction(target)
	vm := c.vm
	callFn := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		this := src.importValue(c, call.Argument(0))
		var args []goja.Value
		if len(call.Arguments) > 1 {
			args = src.importArgs(c, call.Arguments[1:])
		}
		inc := src
		if native {
			inc = c
		}
		pop := c.pushRealm(inc)
		v, err := fn(this, args...)
		pop()
		if err != nil {
			c.rethrow(src, err)
		}
		return c.importValue(src, v)
	})
	var construct goja.Value = goja.Undefined()
	if isCtor {
		construct = vm.ToValue(func(call goja.FunctionCall) goja.Value {
			args := src.importArgs(c, call.Arguments)
			pop := c.pushRealm(c)
			res, err := ctor(nil, args...)
			pop()
			if err != nil {
				c.rethrow(src, err)
			}
			return c.importValue(src, res)
		})
	}
	pv, err := r.factory(goja.Undefined(), callFn, construct, vm.ToValue(isCtor))
	if err != nil {
		panic(err)
	}
	p := pv.(*goja.Object)
	r.imports[target] = p
	r.foreign[p] = foreignRef{src: src, target: target}

	var name, length, protoProp goja.Value
	var names []string
	var proto *goja.Object
	c.callIn(src, func() {
		name = target.Get("name")
		length = target.Get("length")
		names = target.GetOwnPropertyNames()
		proto = target.Prototype()
		if isCtor {
			protoProp = target.Get("prototype")
		}
	})
	if name != nil {
		if _, isObj := name.(*goja.Object); !isObj {
			_ = p.DefineDataProperty("name", name, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
		}
	}
	if length != nil {
		if _, isObj := length.(*goja.Object); !isObj {
			_ = p.DefineDataProperty("length", length, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
		}
	}
	for _, k := range names {
		switch k {
		case "name", "length", "prototype", "caller", "arguments":
			continue
		}
		c.forwardAccessor(p, src, target, k, nil)
	}
	if po, ok := protoProp.(*goja.Object); ok {
		_ = p.Set("prototype", c.importValue(src, po))
	}
	if proto != nil && proto != src.fx().functionPrototype(src) {
		if pp, ok := c.importValue(src, proto).(*goja.Object); ok {
			_ = p.SetPrototype(pp)
		}
	}
	return p
}

func (r *frameRealm) functionPrototype(c *Context) *goja.Object {
	if r.fnProto == nil {
		if f, ok := c.vm.Get("Function").(*goja.Object); ok {
			r.fnProto, _ = f.Get("prototype").(*goja.Object)
		}
	}
	return r.fnProto
}

// isNativeFunction reports whether fn is implemented in Go.
func (c *Context) isNativeFunction(fn *goja.Object) bool {
	r := c.fx()
	if r.toString == nil {
		v, err := c.vm.RunString(`(f) => Function.prototype.toString.call(f)`)
		if err != nil {
			return false
		}
		r.toString, _ = goja.AssertFunction(v)
	}
	s, err := r.toString(goja.Undefined(), fn)
	if err != nil {
		return false
	}
	return strings.Contains(s.String(), "[native code]")
}

// hasProperty implements `key in o` for an object of realm c.
func (c *Context) hasProperty(o *goja.Object, key string) bool {
	r := c.fx()
	if r.hasFn == nil {
		v, err := c.vm.RunString(`(o, k) => k in o`)
		if err != nil {
			return false
		}
		r.hasFn, _ = goja.AssertFunction(v)
	}
	v, err := r.hasFn(goja.Undefined(), o, c.vm.ToValue(key))
	return err == nil && v.ToBoolean()
}

// foreignObject forwards a dynamic object's operations to target.
type foreignObject struct {
	c, src *Context
	target *goja.Object
}

func (f *foreignObject) Get(key string) goja.Value {
	var v goja.Value
	f.c.callIn(f.src, func() {
		defer f.c.pushRealm(f.c)()
		v = f.target.Get(key)
	})
	if v == nil {
		return nil
	}
	return f.c.importValue(f.src, v)
}

func (f *foreignObject) Set(key string, val goja.Value) bool {
	v := f.src.importValue(f.c, val)
	f.c.callIn(f.src, func() {
		defer f.c.pushRealm(f.c)()
		if err := f.target.Set(key, v); err != nil {
			panic(err)
		}
	})
	return true
}

func (f *foreignObject) Has(key string) bool { return f.src.hasProperty(f.target, key) }

func (f *foreignObject) Delete(key string) bool {
	ok := true
	f.c.callIn(f.src, func() { ok = f.target.Delete(key) == nil })
	return ok
}

func (f *foreignObject) Keys() []string {
	var keys []string
	f.c.callIn(f.src, func() { keys = f.target.Keys() })
	return keys
}

// foreignArray forwards a dynamic array's operations to an array target.
type foreignArray struct {
	c, src *Context
	target *goja.Object
}

func (a *foreignArray) Len() int {
	n := 0
	a.c.callIn(a.src, func() {
		if l := a.target.Get("length"); l != nil {
			n = int(l.ToInteger())
		}
	})
	return n
}

func (a *foreignArray) Get(idx int) goja.Value {
	if idx < 0 {
		return nil
	}
	var v goja.Value
	a.c.callIn(a.src, func() {
		if l := a.target.Get("length"); l == nil || int64(idx) >= l.ToInteger() {
			return
		}
		v = a.target.Get(strconv.Itoa(idx))
		if v == nil {
			v = goja.Undefined()
		}
	})
	if v == nil {
		return nil
	}
	return a.c.importValue(a.src, v)
}

func (a *foreignArray) Set(idx int, val goja.Value) bool {
	v := a.src.importValue(a.c, val)
	ok := true
	a.c.callIn(a.src, func() { ok = a.target.Set(strconv.Itoa(idx), v) == nil })
	return ok
}

func (a *foreignArray) SetLen(n int) bool {
	ok := true
	a.c.callIn(a.src, func() { ok = a.target.Set("length", n) == nil })
	return ok
}

// forwardGet reads property name of the real object when a native getter of
// c is invoked on another realm's object.
func (c *Context) forwardGet(this goja.Value, name string) (goja.Value, bool) {
	src, t := c.foreignTarget(this)
	if t == nil {
		return nil, false
	}
	var v goja.Value
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		v = t.Get(name)
	})
	return c.importValue(src, v), true
}

// forwardSet writes property name of the real object when a native setter
// of c is invoked on another realm's object.
func (c *Context) forwardSet(this goja.Value, name string, val goja.Value) bool {
	src, t := c.foreignTarget(this)
	if t == nil {
		return false
	}
	v := src.importValue(c, val)
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		if err := t.Set(name, v); err != nil {
			panic(err)
		}
	})
	return true
}

// importPromise imports a promise as a promise of c that settles with it,
// so c's own Promise methods and await accept it (a proxy would fail their
// brand checks). The original is subscribed to in its realm; settling it
// queues c's reactions as c's jobs.
func (c *Context) importPromise(src *Context, o *goja.Object) goja.Value {
	r := c.fx()
	promise, resolve, reject := c.vm.NewPromise()
	p := c.vm.ToValue(promise).(*goja.Object)
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	settle := func(f func(interface{}) error) goja.Value {
		return src.vm.ToValue(func(call goja.FunctionCall) goja.Value {
			if c.disposed {
				return goja.Undefined()
			}
			_ = f(c.importValue(src, call.Argument(0)))
			c.microtaskCheckpoint()
			return goja.Undefined()
		})
	}
	c.callIn(src, func() {
		then, ok := goja.AssertFunction(o.Get("then"))
		if !ok {
			return
		}
		if _, err := then(o, settle(resolve), settle(reject)); err != nil {
			panic(err)
		}
	})
	return p
}
