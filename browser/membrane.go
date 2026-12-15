package browser

import (
	"errors"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"panda/js"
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
	target *js.Object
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

	initialBlank bool                  // the initial about:blank document of its frame
	currentEvent js.Value              // window.event
	xoLocations  map[*frame]*js.Object // cross-origin Location views
	delayCount   int                   // child navigations delaying this document's load event
	loadWaiter   func()                // the rest of the load steps, once nothing delays them

	imports    map[*js.Object]*js.Object // other realm's object -> local proxy
	foreign    map[*js.Object]foreignRef // local proxy -> other realm's object
	winProxies map[*frame]*js.Object
	winFrames  map[*js.Object]*frame

	tramp    callable
	ops      []func()
	factory  callable
	hasFn    callable
	fnProto  *js.Object
	toString callable
}

func (c *Context) fx() *frameRealm {
	if c.fr == nil {
		c.fr = &frameRealm{
			children:    map[*html.Node]*frame{},
			imports:     map[*js.Object]*js.Object{},
			foreign:     map[*js.Object]foreignRef{},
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

// callIn runs f inside src's runtime: exceptions thrown there (or by
// getters/setters f triggers) are rethrown in c as imported values.
func (c *Context) callIn(src *Context, f func()) {
	if src == c || src.realm == nil {
		f()
		return
	}
	r := src.fx()
	if r.tramp == nil {
		r.tramp, _ = assertFunction(newFn(src.realm, "", func(*js.Call) (js.Value, error) {
			r.ops[len(r.ops)-1]()
			return js.Undefined, nil
		}))
	}
	r.ops = append(r.ops, f)
	n := len(r.ops)
	var err error
	func() {
		defer func() { r.ops = r.ops[:n-1] }()
		_, err = r.tramp(js.Undefined)
	}()
	if err != nil {
		c.rethrow(src, err)
	}
}

// rethrow throws in c the error a call into src returned.
func (c *Context) rethrow(src *Context, err error) {
	var ex *js.Exception
	if errors.As(err, &ex) {
		throwErr(js.Throw(c.importValue(src, ex.Value())))
	}
	throwErr(err)
}

func (c *Context) importArgs(src *Context, args []js.Value) []js.Value {
	out := make([]js.Value, len(args))
	for i, a := range args {
		out[i] = c.importValue(src, a)
	}
	return out
}

// importValue returns how the value v of realm src is seen from realm c.
func (c *Context) importValue(src *Context, v js.Value) js.Value {
	if v.IsUndefined() {
		return js.Undefined
	}
	o, ok := asObj(v)
	if !ok || src == c || src == nil {
		return v
	}
	if sr := src.fr; sr != nil {
		if ref, ok := sr.foreign[o]; ok {
			if ref.src == c {
				return ref.target.Value()
			}
			return c.importValue(ref.src, ref.target.Value())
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
		return p.Value()
	}
	return c.makeProxy(src, o)
}

// foreignTarget returns the object and realm behind a local proxy (or the
// current Window behind a WindowProxy).
func (c *Context) foreignTarget(v js.Value) (*Context, *js.Object) {
	o, ok := asObj(v)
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
func (c *Context) forwardThis(call *js.Call, name string) (js.Value, bool) {
	src, t := c.foreignTarget(call.This())
	if t == nil {
		return js.Undefined, false
	}
	var res js.Value
	args := src.importArgs(c, call.Args())
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		fn, ok := assertFunction(get(t, name))
		if !ok {
			throwErr(js.TypeError("Illegal invocation"))
		}
		v, err := fn(t.Value(), args...)
		if err != nil {
			throwErr(err)
		}
		res = v
	})
	return c.importValue(src, res), true
}

func (c *Context) makeProxy(src *Context, o *js.Object) js.Value {
	if _, isFn := assertFunction(o.Value()); isFn {
		return c.makeFuncProxy(src, o)
	}
	protoLike := false
	isArray, isPromise := false, false
	c.callIn(src, func() {
		isArray = o.ClassName() == "Array"
		isPromise = o.ClassName() == "Promise"
		if isArray || isPromise {
			return
		}
		if ctor, ok := asObj(get(o, "constructor")); ok {
			if p, ok := asObj(get(ctor, "prototype")); ok && p == o {
				protoLike = true
			}
		}
	})
	r := c.fx()
	var p *js.Object
	switch {
	case isPromise:
		return c.importPromise(src, o)
	case protoLike:
		return c.makeProtoProxy(src, o)
	case isArray:
		p = c.realm.NewDynamicArray(&foreignArray{c: c, src: src, target: o})
	default:
		p = c.realm.NewDynamicObject(&foreignObject{c: c, src: src, target: o})
	}
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	if !isArray {
		var proto *js.Object
		c.callIn(src, func() { proto = protoOf(o) })
		if proto == nil {
			_ = p.SetPrototype(nil)
		} else if pp, ok := asObj(c.importValue(src, proto.Value())); ok {
			_ = p.SetPrototype(pp)
		}
	}
	return p.Value()
}

// forwardAccessor defines name on p as an accessor reading and writing the
// property on the receiver's real object (or on target).
func (c *Context) forwardAccessor(p *js.Object, src *Context, target *js.Object, name string, sym *goja.Symbol) {
	recv := func(this js.Value) *js.Object {
		if s, t := c.foreignTarget(this); t != nil && s == src {
			return t
		}
		return target
	}
	get := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
		t := recv(call.This())
		var v js.Value
		c.callIn(src, func() {
			defer c.pushRealm(c)()
			if sym != nil {
				v = t.GetSymbol(sym)
			} else {
				v = get(t, name)
			}
		})
		return c.importValue(src, v), nil
	})
	set := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
		t := recv(call.This())
		val := src.importValue(c, call.Arg(0))
		c.callIn(src, func() {
			defer c.pushRealm(c)()
			var err error
			if sym != nil {
				err = t.SetSymbol(sym, val)
			} else {
				err = t.Set(name, val)
			}
			if err != nil {
				throwErr(err)
			}
		})
		return js.Undefined, nil
	})
	if sym != nil {
		_ = p.DefineAccessorPropertySymbol(sym, get, set, true, false)
	} else {
		_ = defineAccessorProp(p, name, get, set, true, false)
	}
}

func (c *Context) makeProtoProxy(src *Context, o *js.Object) js.Value {
	r := c.fx()
	p := c.realm.NewObject()
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	var names []string
	var syms []*goja.Symbol
	var proto *js.Object
	c.callIn(src, func() {
		names = o.GetOwnPropertyNames()
		syms = o.Symbols()
		proto = protoOf(o)
	})
	for _, k := range names {
		c.forwardAccessor(p, src, o, k, nil)
	}
	for _, s := range syms {
		c.forwardAccessor(p, src, o, "", s)
	}
	if proto == nil {
		_ = p.SetPrototype(nil)
	} else if pp, ok := asObj(c.importValue(src, proto.Value())); ok {
		_ = p.SetPrototype(pp)
	}
	return p.Value()
}

const funcFactorySrc = `'use strict'; (function (call, construct, isCtor) {
  if (isCtor) return function () { return new.target ? construct(...arguments) : call(this, ...arguments); };
  return ({ f() { return call(this, ...arguments); } }).f;
})`

func (c *Context) makeFuncProxy(src *Context, target *js.Object) js.Value {
	r := c.fx()
	if r.factory == nil {
		v, err := c.realm.RunScript("", funcFactorySrc)
		if err != nil {
			throwErr(err)
		}
		r.factory, _ = assertFunction(v)
		r.fnProto, _ = asObj(get(get(c.realm.Global(), "Function").Object(), "prototype"))
	}
	fn, _ := assertFunction(target.Value())
	ctor, isCtor := assertConstructor(target.Value())
	native := src.isNativeFunction(target)
	vm := c.realm
	callFn := newFn(vm, "", func(call *js.Call) (js.Value, error) {
		this := src.importValue(c, call.Arg(0))
		var args []js.Value
		if call.Len() > 1 {
			args = src.importArgs(c, call.Args()[1:])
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
		return c.importValue(src, v), nil
	})
	var construct js.Value = js.Undefined
	if isCtor {
		construct = newFn(vm, "", func(call *js.Call) (js.Value, error) {
			args := src.importArgs(c, call.Args())
			pop := c.pushRealm(c)
			res, err := ctor(nil, args...)
			pop()
			if err != nil {
				c.rethrow(src, err)
			}
			return c.importValue(src, res.Value()), nil
		})
	}
	pv, err := r.factory(js.Undefined, callFn, construct, js.Bool(isCtor))
	if err != nil {
		throwErr(err)
	}
	p := pv.Object()
	r.imports[target] = p
	r.foreign[p] = foreignRef{src: src, target: target}

	var name, length, protoProp js.Value
	var names []string
	var proto *js.Object
	c.callIn(src, func() {
		name = get(target, "name")
		length = get(target, "length")
		names = target.GetOwnPropertyNames()
		proto = protoOf(target)
		if isCtor {
			protoProp = get(target, "prototype")
		}
	})
	if !name.IsUndefined() {
		if _, isObj := asObj(name); !isObj {
			_ = defineData(p, "name", name, false, true, false)
		}
	}
	if !length.IsUndefined() {
		if _, isObj := asObj(length); !isObj {
			_ = defineData(p, "length", length, false, true, false)
		}
	}
	for _, k := range names {
		switch k {
		case "name", "length", "prototype", "caller", "arguments":
			continue
		}
		c.forwardAccessor(p, src, target, k, nil)
	}
	if po, ok := asObj(protoProp); ok {
		_ = p.Set("prototype", c.importValue(src, po.Value()))
	}
	if proto != nil && proto != src.fx().functionPrototype(src) {
		if pp, ok := asObj(c.importValue(src, proto.Value())); ok {
			_ = p.SetPrototype(pp)
		}
	}
	return p.Value()
}

func (r *frameRealm) functionPrototype(c *Context) *js.Object {
	if r.fnProto == nil {
		if f, ok := asObj(get(c.realm.Global(), "Function")); ok {
			r.fnProto, _ = asObj(get(f, "prototype"))
		}
	}
	return r.fnProto
}

// isNativeFunction reports whether fn is implemented in Go.
func (c *Context) isNativeFunction(fn *js.Object) bool {
	r := c.fx()
	if r.toString == nil {
		v, err := c.realm.RunScript("", `(f) => Function.prototype.toString.call(f)`)
		if err != nil {
			return false
		}
		r.toString, _ = assertFunction(v)
	}
	s, err := r.toString(js.Undefined, fn.Value())
	if err != nil {
		return false
	}
	return strings.Contains(toStr(s), "[native code]")
}

// hasProperty implements `key in o` for an object of realm c.
func (c *Context) hasProperty(o *js.Object, key string) bool {
	r := c.fx()
	if r.hasFn == nil {
		v, err := c.realm.RunScript("", `(o, k) => k in o`)
		if err != nil {
			return false
		}
		r.hasFn, _ = assertFunction(v)
	}
	v, err := r.hasFn(js.Undefined, o.Value(), js.Str(key))
	return err == nil && v.Truthy()
}

// foreignObject forwards a dynamic object's operations to target.
type foreignObject struct {
	c, src *Context
	target *js.Object
}

func (f *foreignObject) Get(key string) js.Value {
	var v js.Value
	f.c.callIn(f.src, func() {
		defer f.c.pushRealm(f.c)()
		v = get(f.target, key)
	})
	if v.IsUndefined() {
		return js.Undefined
	}
	return f.c.importValue(f.src, v)
}

func (f *foreignObject) Set(key string, val js.Value) bool {
	v := f.src.importValue(f.c, val)
	f.c.callIn(f.src, func() {
		defer f.c.pushRealm(f.c)()
		if err := f.target.Set(key, v); err != nil {
			throwErr(err)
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
	f.c.callIn(f.src, func() { keys = keysOf(f.target) })
	return keys
}

// foreignArray forwards a dynamic array's operations to an array target.
type foreignArray struct {
	c, src *Context
	target *js.Object
}

func (a *foreignArray) Len() int {
	n := 0
	a.c.callIn(a.src, func() {
		if l := get(a.target, "length"); !l.IsUndefined() {
			n = int(toInt(l))
		}
	})
	return n
}

func (a *foreignArray) Get(idx int) js.Value {
	if idx < 0 {
		return js.Undefined
	}
	var v js.Value
	a.c.callIn(a.src, func() {
		if l := get(a.target, "length"); l.IsUndefined() || int64(idx) >= toInt(l) {
			return
		}
		v = get(a.target, strconv.Itoa(idx))
		if v.IsUndefined() {
			v = js.Undefined
		}
	})
	if v.IsUndefined() {
		return js.Undefined
	}
	return a.c.importValue(a.src, v)
}

func (a *foreignArray) Set(idx int, val js.Value) bool {
	v := a.src.importValue(a.c, val)
	ok := true
	a.c.callIn(a.src, func() { ok = a.target.Set(strconv.Itoa(idx), v) == nil })
	return ok
}

func (a *foreignArray) SetLen(n int) bool {
	ok := true
	a.c.callIn(a.src, func() { ok = a.target.Set("length", js.Int(int64(n))) == nil })
	return ok
}

// forwardGet reads property name of the real object when a native getter of
// c is invoked on another realm's object.
func (c *Context) forwardGet(this js.Value, name string) (js.Value, bool) {
	src, t := c.foreignTarget(this)
	if t == nil {
		return js.Undefined, false
	}
	var v js.Value
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		v = get(t, name)
	})
	return c.importValue(src, v), true
}

// forwardSet writes property name of the real object when a native setter
// of c is invoked on another realm's object.
func (c *Context) forwardSet(this js.Value, name string, val js.Value) bool {
	src, t := c.foreignTarget(this)
	if t == nil {
		return false
	}
	v := src.importValue(c, val)
	c.callIn(src, func() {
		defer c.pushRealm(c)()
		if err := t.Set(name, v); err != nil {
			throwErr(err)
		}
	})
	return true
}

// importPromise imports a promise as a promise of c that settles with it,
// so c's own Promise methods and await accept it (a proxy would fail their
// brand checks). The original is subscribed to in its realm; settling it
// queues c's reactions as c's jobs.
func (c *Context) importPromise(src *Context, o *js.Object) js.Value {
	r := c.fx()
	promise, resolve, reject := c.realm.NewPromise()
	p := promise.Value().Object()
	r.imports[o] = p
	r.foreign[p] = foreignRef{src: src, target: o}
	settle := func(f func(interface{}) error) js.Value {
		return newFn(src.realm, "", func(call *js.Call) (js.Value, error) {
			if c.disposed {
				return js.Undefined, nil
			}
			f(c.importValue(src, call.Arg(0)))
			c.microtaskCheckpoint()
			return js.Undefined, nil
		})
	}
	c.callIn(src, func() {
		then, ok := assertFunction(get(o, "then"))
		if !ok {
			return
		}
		if _, err := then(o.Value(), settle(resolve), settle(reject)); err != nil {
			throwErr(err)
		}
	})
	return p.Value()
}
