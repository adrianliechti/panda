package js

import "testing"

// Functions of CompileBuiltin code read as V8's natives: toString, names,
// no prototype or [[Construct]] for methods, and no stack frames.
func TestBuiltinScripts(t *testing.T) {
	rt := New()
	re := rt.Realm()
	s, err := CompileBuiltin("panda:test.js", `
	  class Thing { constructor() { this.v = 1; } m() { return 1; } }
	  globalThis.Thing = Thing;
	  const define = (o, k, v) => Object.defineProperty(o, k, { value: v, writable: true, configurable: true });
	  define(Thing.prototype, 'walk', function (a, b) { return a + b; });
	  define(Thing.prototype, 'boom', function () { null.x; });
	  define(Thing.prototype, 'callback', function (f) { return f(); });
	  Object.defineProperty(Thing.prototype, 'size', { get() { return 1; }, set(v) {}, configurable: true });
	  define(globalThis, 'helper', function named() { return 2; });
	  globalThis.ns = { run: function () {} };
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := re.Run(s); err != nil {
		t.Fatal(err)
	}
	re.NameBuiltins()
	for _, c := range []struct{ expr, want string }{
		{`String(Thing)`, "function Thing() { [native code] }"},
		{`String(Thing.prototype.walk)`, "function walk() { [native code] }"},
		{`Thing.prototype.walk.name`, "walk"},
		{`Object.getOwnPropertyDescriptor(Thing.prototype, 'size').get.name`, "get size"},
		{`String(Object.getOwnPropertyDescriptor(Thing.prototype, 'size').set)`, "function set size() { [native code] }"},
		{`helper.name`, "named"}, // a method that has a name keeps it
		{`ns.run.name`, "run"},
		{`String(Object.hasOwn(Thing.prototype.walk, 'prototype'))`, "false"},
		{`(() => { try { new (Thing.prototype.walk)(); return 'constructed'; } catch (e) { return e.name; } })()`, "TypeError"},
		{`new Thing().v + ''`, "1"},
		{`String(Thing.prototype.m)`, "function m() { [native code] }"},
		{`String(Math.max)`, "function max() { [native code] }"},
		{`String(function f() { return 1 })`, "function f() { return 1 }"},
		// the builtin frame is left out: the stack shows the page's frames only
		{`(() => { try { new Thing().boom(); } catch (e) { return e.stack.split('\n').slice(1).join('|'); } })()`, "    at t:1:28|    at t:1:101"}, // V8 places calls at the method name, or at the ( of a parenthesized callee
		{`new Thing().callback(() => new Error('x').stack.split('\n').length) + ''`, "3"},
	} {
		v, err := re.RunScript("t", c.expr)
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		if got := v.String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
}
