package js

import "testing"

// Error stacks read as V8's: the expectations are Chrome's output for the
// same sources, run as unnamed scripts with a sourceURL, as a page's
// injected scripts are.
func TestV8StackFormat(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"methodCall",
			`var o = { m() { return new Error().stack.split('\n').slice(1, 3).join('|'); } };
out(o.m());`,
			`    at Object.m (t.js:1:24)|    at t.js:2:7`},
		{"iife",
			`out((function () { return new Error().stack.split('\n').slice(1, 3).join('|'); })());`,
			`    at t.js:1:27|    at t.js:1:82`},
		{"inferMember",
			`var a = {};
a.b = function () { return new Error().stack.split('\n')[1]; };
out(a.b());`,
			`    at a.b (t.js:2:28)`},
		{"inferParenArrow",
			`var a = {};
a.p = (() => { var b = {}; b.q = function () { return new Error().stack.split('\n')[1]; }; return b.q(); })();
out(a.p);`,
			`    at a.p.b.q (t.js:2:55)`},
		{"inferLazyArrow",
			`var a = {}, b = {};
a.p = () => { b.q = function () { return new Error().stack.split('\n')[1]; }; return b.q(); };
out(a.p());`,
			`    at b.q (t.js:2:42)`},
		{"inferCtor",
			`var Widget = function () { this.render = function () { return new Error().stack.split('\n')[1]; }; };
out(new Widget().render());`,
			`    at Widget.render (t.js:1:63)`},
		{"inferClassField",
			`var a = {};
a.k = class { static s = (() => { var b = {}; b.q = function () { return new Error().stack.split('\n')[1]; }; return b.q(); })(); };
out(a.k.s);`,
			`    at a.k.s.b.q (t.js:2:74)`},
		{"inferCallArg",
			`var a = {}, b = {}, foo = f => f();
a.p = foo(function () { b.q = function () { return new Error().stack.split('\n')[1]; }; return b.q(); });
out(a.p);`,
			`    at b.q (t.js:2:52)`},
		{"directEval",
			`function caller() { return eval("new Error().stack.split('\\n')[1]"); }
out(caller());`,
			`    at eval (eval at caller (:1:28), <anonymous>:1:1)`},
		{"newFunction",
			`out(new Function("return new Error().stack.split('\\n').slice(1, 3).join('|')")());`,
			`    at eval (eval at <anonymous> (:1:5), <anonymous>:3:8)|    at t.js:1:80`},
		{"hiddenCall",
			`function f() { return new Error().stack.split('\n').slice(1, 3).join('|'); }
out(f.call(null));`,
			`    at f (t.js:1:23)|    at t.js:2:7`},
		{"hiddenReflect",
			`function f() { return new Error().stack.split('\n').slice(1, 3).join('|'); }
out(Reflect.apply(f, null, []));`,
			`    at f (t.js:1:23)|    at t.js:2:13`},
		{"replaceFn",
			`out('a'.replace(/a/, function () { return new Error().stack.split('\n').slice(1, 3).join('|'); }));`,
			`    at t.js:1:43|    at String.replace (<anonymous>)`},
		{"asyncChain",
			`async function inner() { await null; throw new Error('x'); }
async function outer() { await inner(); }
outer().catch(e => out(e.stack.split('\n').slice(1).join('|')));`,
			`    at inner (t.js:1:44)|    at async outer (t.js:2:26)`},
		{"promiseAll",
			`async function g() { await null; throw new Error('x'); }
Promise.all([1, g()]).catch(e => out(e.stack.split('\n').slice(1).join('|')));`,
			`    at g (t.js:1:40)|    at async Promise.all (index 1)`},
		{"getterName",
			`var o = { get g() { return new Error().stack.split('\n')[1]; } };
out(o.g);`,
			`    at get g (t.js:1:28)`},
		{"setterPos",
			`var o = { set v(x) { this.s = new Error().stack.split('\n')[2]; } };
o.v = 1;
out(o.s);`,
			`    at t.js:2:5`},
		{"taggedPos",
			"function tag() { return new Error().stack.split('\\n')[2]; }\nout(tag`x`);",
			`    at t.js:2:8`},
		{"newPos",
			`function C() { this.s = new Error().stack.split('\n')[2]; }
out(new C().s);`,
			`    at t.js:2:5`},
		{"asMethod",
			`var o = { m() { return new Error().stack.split('\n')[1]; } };
var p = { x: o.m };
out(p.x());`,
			`    at Object.m [as x] (t.js:1:24)`},
		{"staticMethod",
			`class K { static s() { return new Error().stack.split('\n')[1]; } }
out(K.s());`,
			`    at K.s (t.js:1:31)`},
		{"ownNames",
			`out(Object.getOwnPropertyNames(new Error('x')).join(','));`,
			`stack,message`},
		{"callSite",
			`Error.prepareStackTrace = (e, cs) => cs.slice(0, 2).map(c => [c.getFunctionName(), c.getMethodName(), c.getTypeName(), c.getLineNumber(), c.getColumnNumber(), c.isEval()].join(':')).join('|');
var o = { m() { return new Error().stack; } };
var s = o.m();
Error.prepareStackTrace = undefined;
out(s);`,
			`m:m:Object:2:24:false|:::3:11:false`},
		{"inferConciseBody",
			`var a = {}, b = {};
a.p = () => (b.q = function () { return new Error().stack.split('\n')[1]; });
out(a.p()());`,
			`    at b.q (t.js:2:41)`},
		{"inferConciseDropsOwn",
			`var a = {}, bar = (x, f) => f(x);
a.p = bar(1, x => [function () { return new Error().stack.split('\n')[1]; }])[0];
out(a.p());`,
			`    at Object.p (t.js:2:41)`},
		{"inferConciseCallDropsOuter",
			`var a = {}, k, g = (x, f) => { k = x[0]; };
g([function () { return new Error().stack.split('\n')[1]; }], f => f());
a.b = 1;
out(k());`,
			`    at t.js:2:25`},
		{"inferLeftover",
			`var a = {}, fs = [];
fs.push(function () { return new Error().stack.split('\n')[1]; }, function () {});
a.b = 1;
out(fs[0]());`,
			`    at a.b (t.js:2:30)`},
		{"inferNotFunction",
			`var a = {};
a.p = (function () { a.inner = function () { return new Error().stack.split('\n')[1]; }; return a.inner(); })();
out(a.p);`,
			`    at a.p.a.inner (t.js:2:53)`},
		{"inferMethodEnclosing",
			`class KW { W() { this.r = function () { return new Error().stack.split('\n')[1]; }; return this.r(); } }
out(new KW().W());`,
			`    at W.r (t.js:1:48)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := New()
			re := rt.Realm()
			if _, err := re.RunScript("", "globalThis.out = v => { globalThis.result = v; };"); err != nil {
				t.Fatal(err)
			}
			if _, err := re.RunScript("", c.src+"\n//# sourceURL=t.js"); err != nil {
				t.Fatal(err)
			}
			if err := rt.RunJobs(); err != nil {
				t.Fatal(err)
			}
			v, err := re.RunScript("", "String(globalThis.result)")
			if err != nil {
				t.Fatal(err)
			}
			if got := v.String(); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}
