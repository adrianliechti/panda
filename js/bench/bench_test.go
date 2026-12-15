// Package bench compares the panda/js engine with goja on binding-heavy and
// general workloads. Run with:
//
//	CGO_ENABLED=0 go test ./js/bench -bench . -benchmem
//
// Each JS benchmark calls run(n) once with n = b.N, so ns/op is the cost of
// one loop iteration in JavaScript.
package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"panda/js"
)

// node is a stand-in for *html.Node.
type node struct {
	tag   string
	text  string
	attrs map[string]string
	kids  []*node
}

// ---------------------------------------------------------------------------
// panda/js bindings (declared once per process)

var (
	pNodeClass, pElemClass *js.Class
)

func thisNode(c *js.Call) (*node, error) { return js.This[*node](c, pNodeClass) }

func init() {
	pNodeClass = js.NewClass(js.ClassSpec{
		Name: "Node",
		Accessors: []js.Accessor{
			{Name: "nodeType", Get: func(c *js.Call) (js.Value, error) {
				if _, err := thisNode(c); err != nil {
					return js.Undefined, err
				}
				return js.Int(1), nil
			}},
			{Name: "textContent", Get: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				return js.Str(n.text), nil
			}, Set: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				n.text = c.String(0)
				return js.Undefined, nil
			}},
		},
		Methods: []js.Method{
			{Name: "appendChild", Length: 1, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				k, ok := js.HostOf[*node](c.Arg(0), pNodeClass)
				if !ok {
					return js.Undefined, js.TypeError("not a Node")
				}
				n.kids = append(n.kids, k)
				return c.Arg(0), nil
			}},
		},
	})
	pElemClass = js.NewClass(js.ClassSpec{
		Name:   "Element",
		Parent: pNodeClass,
		Methods: []js.Method{
			{Name: "getAttribute", Length: 1, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				v, ok := n.attrs[c.String(0)]
				if !ok {
					return js.Null, nil
				}
				return js.Str(v), nil
			}},
			{Name: "setAttribute", Length: 2, Fn: func(c *js.Call) (js.Value, error) {
				n, err := thisNode(c)
				if err != nil {
					return js.Undefined, err
				}
				n.attrs[c.String(0)] = c.String(1)
				return js.Undefined, nil
			}},
		},
		Accessors: []js.Accessor{{Name: "tagName", Get: func(c *js.Call) (js.Value, error) {
			n, err := thisNode(c)
			if err != nil {
				return js.Undefined, err
			}
			return js.Str(n.tag), nil
		}}},
	})
}

type pandaPage struct {
	rt       *js.Runtime
	realm    *js.Realm
	wrappers map[*node]*js.Object
}

func (p *pandaPage) wrap(n *node) js.Value {
	if o := p.wrappers[n]; o != nil {
		return js.ObjectValue(o)
	}
	o := p.realm.NewInstance(pElemClass, n)
	p.wrappers[n] = o
	return js.ObjectValue(o)
}

func newPanda(tb testing.TB) *pandaPage {
	rt := js.New()
	p := &pandaPage{rt: rt, realm: rt.Realm(), wrappers: map[*node]*js.Object{}}
	p.realm.Install(pNodeClass, pElemClass)
	doc := p.realm.NewObject()
	doc.DefineFunc("createElement", 1, func(c *js.Call) (js.Value, error) {
		return p.wrap(&node{tag: strings.ToUpper(c.String(0)), attrs: map[string]string{}}), nil
	}, js.Writable|js.Configurable)
	p.realm.Global().Set("document", js.ObjectValue(doc))
	p.realm.Global().Set("el", p.wrap(&node{tag: "DIV", text: "hello", attrs: map[string]string{"id": "x"}}))
	return p
}

func (p *pandaPage) bench(b *testing.B, src string) {
	if _, err := p.realm.RunScript("bench.js", src); err != nil {
		b.Fatal(err)
	}
	run, _ := p.realm.Global().Get("run")
	b.ReportAllocs()
	b.ResetTimer()
	if _, err := run.Object().Call(js.Undefined, js.Int(int64(b.N))); err != nil {
		b.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// goja bindings, in the style of browser/context.go (class helper + maps)

type gojaPage struct {
	vm       *goja.Runtime
	wrappers map[*node]*goja.Object
	nodes    map[*goja.Object]*node
	elProto  *goja.Object
}

func (g *gojaPage) nodeOf(v goja.Value) *node {
	if o, ok := v.(*goja.Object); ok {
		return g.nodes[o]
	}
	return nil
}

func (g *gojaPage) wrap(n *node) goja.Value {
	if o := g.wrappers[n]; o != nil {
		return o
	}
	o := g.vm.NewObject()
	_ = o.SetPrototype(g.elProto)
	g.wrappers[n] = o
	g.nodes[o] = n
	return o
}

func (g *gojaPage) defineClass(name string, parent *goja.Object) (ctor, proto *goja.Object) {
	vm := g.vm
	ctor = vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		panic(vm.NewTypeError("Illegal constructor"))
	}).(*goja.Object)
	proto = ctor.Get("prototype").(*goja.Object)
	if parent != nil {
		_ = proto.SetPrototype(parent)
	}
	_ = vm.GlobalObject().DefineDataProperty(name, ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	return
}

func (g *gojaPage) method(proto *goja.Object, name string, fn func(call goja.FunctionCall) goja.Value) {
	f := g.vm.ToValue(fn).(*goja.Object)
	_ = proto.DefineDataProperty(name, f, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

func (g *gojaPage) accessor(proto *goja.Object, name string, get func(this goja.Value) goja.Value, set func(this, v goja.Value)) {
	vm := g.vm
	var gv, sv goja.Value
	if get != nil {
		gv = vm.ToValue(func(call goja.FunctionCall) goja.Value { return get(call.This) })
	}
	if set != nil {
		sv = vm.ToValue(func(call goja.FunctionCall) goja.Value { set(call.This, call.Argument(0)); return goja.Undefined() })
	}
	_ = proto.DefineAccessorProperty(name, gv, sv, goja.FLAG_TRUE, goja.FLAG_TRUE)
}

func newGoja(tb testing.TB) *gojaPage {
	vm := goja.New()
	g := &gojaPage{vm: vm, wrappers: map[*node]*goja.Object{}, nodes: map[*goja.Object]*node{}}
	_, nodeProto := g.defineClass("Node", nil)
	_, elProto := g.defineClass("Element", nodeProto)
	g.elProto = elProto
	illegal := func() { panic(vm.NewTypeError("Illegal invocation")) }
	g.accessor(nodeProto, "nodeType", func(this goja.Value) goja.Value {
		if g.nodeOf(this) == nil {
			illegal()
		}
		return vm.ToValue(1)
	}, nil)
	g.accessor(nodeProto, "textContent", func(this goja.Value) goja.Value {
		n := g.nodeOf(this)
		if n == nil {
			illegal()
		}
		return vm.ToValue(n.text)
	}, func(this, v goja.Value) {
		n := g.nodeOf(this)
		if n == nil {
			illegal()
		}
		n.text = v.String()
	})
	g.method(nodeProto, "appendChild", func(call goja.FunctionCall) goja.Value {
		n := g.nodeOf(call.This)
		k := g.nodeOf(call.Argument(0))
		if n == nil || k == nil {
			illegal()
		}
		n.kids = append(n.kids, k)
		return call.Argument(0)
	})
	g.method(elProto, "getAttribute", func(call goja.FunctionCall) goja.Value {
		n := g.nodeOf(call.This)
		if n == nil {
			illegal()
		}
		v, ok := n.attrs[call.Argument(0).String()]
		if !ok {
			return goja.Null()
		}
		return vm.ToValue(v)
	})
	g.method(elProto, "setAttribute", func(call goja.FunctionCall) goja.Value {
		n := g.nodeOf(call.This)
		if n == nil {
			illegal()
		}
		n.attrs[call.Argument(0).String()] = call.Argument(1).String()
		return goja.Undefined()
	})
	g.accessor(elProto, "tagName", func(this goja.Value) goja.Value {
		n := g.nodeOf(this)
		if n == nil {
			illegal()
		}
		return vm.ToValue(n.tag)
	}, nil)
	doc := vm.NewObject()
	_ = doc.Set("createElement", func(call goja.FunctionCall) goja.Value {
		return g.wrap(&node{tag: strings.ToUpper(call.Argument(0).String()), attrs: map[string]string{}})
	})
	_ = vm.Set("document", doc)
	_ = vm.Set("el", g.wrap(&node{tag: "DIV", text: "hello", attrs: map[string]string{"id": "x"}}))
	return g
}

func (g *gojaPage) bench(b *testing.B, src string) {
	if _, err := g.vm.RunString(src); err != nil {
		b.Fatal(err)
	}
	run, _ := goja.AssertFunction(g.vm.Get("run"))
	b.ReportAllocs()
	b.ResetTimer()
	if _, err := run(goja.Undefined(), g.vm.ToValue(b.N)); err != nil {
		b.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// workloads

var workloads = []struct{ name, src string }{
	// accessor on the prototype chain (Node.prototype.nodeType)
	{"GetterLoop", `function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.nodeType; return s }`},
	// string-returning getter
	{"StringGetter", `function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.tagName.length; return s }`},
	// expando (own data property) on a host object
	{"ExpandoGet", `el.foo = 1; function run(n) { let s = 0; for (let i = 0; i < n; i++) s += el.foo; return s }`},
	// method call with a string argument
	{"MethodStringArg", `function run(n) { let s = 0; for (let i = 0; i < n; i++) if (el.getAttribute("id") !== null) s++; return s }`},
	{"SetAttribute", `function run(n) { for (let i = 0; i < n; i++) el.setAttribute("data-x", "v"); }`},
	{"SetterLoop", `function run(n) { for (let i = 0; i < n; i++) el.textContent = "abc"; }`},
	// a new wrapper per iteration (Go node + JS object)
	{"CreateWrapper", `function run(n) { let last; for (let i = 0; i < n; i++) last = document.createElement("div"); return last }`},
	{"AppendChild", `const p = document.createElement("ul"), c = document.createElement("li"); function run(n) { for (let i = 0; i < n; i++) p.appendChild(c); }`},
	// plain JavaScript
	{"Fib", `function fib(x) { return x < 2 ? x : fib(x - 1) + fib(x - 2) } function run(n) { for (let i = 0; i < n; i++) fib(15) }`},
	{"ObjectAlloc", `function run(n) { let t = 0; for (let i = 0; i < n; i++) { const o = {a: i, b: i + 1, c: [i]}; t += o.a + o.b + o.c[0] } return t }`},
	{"ArrayPushSum", `function run(n) { const a = []; for (let i = 0; i < n; i++) a.push(i); let s = 0; for (const v of a) s += v; return s }`},
	{"StringConcat", `function run(n) { let s = ""; for (let i = 0; i < n; i++) { s += "ab"; if (s.length > 1000) s = "" } return s.length }`},
	{"ClassMethod", `class P { constructor(x) { this.x = x } get dbl() { return this.x * 2 } inc() { this.x++ } } const p = new P(1); function run(n) { let s = 0; for (let i = 0; i < n; i++) { p.inc(); s += p.dbl } return s }`},
	{"Closure", `function mk() { let c = 0; return () => ++c } const f = mk(); function run(n) { let s = 0; for (let i = 0; i < n; i++) s += f(); return s }`},
	{"JSONRoundTrip", `const o = {a: [1, 2, 3], b: "str", c: {d: true, e: null}}; function run(n) { let s = 0; for (let i = 0; i < n; i++) s += JSON.parse(JSON.stringify(o)).a.length; return s }`},
	{"RegExp", `const re = /(\w+)@(\w+)\.com/; function run(n) { let s = 0; for (let i = 0; i < n; i++) if (re.test("mail me: someone@example.com now")) s++; return s }`},
	{"RegExpLiteralLong", `const s = "x".repeat(10000) + "needle" + "y".repeat(100); const re = /needle/; function run(n) { let c = 0; for (let i = 0; i < n; i++) if (re.test(s)) c++; return c }`},
	{"RegExpTrim", `const s = "   hello world, this is a test   "; const re = /^\s+|\s+$/g; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.replace(re, "").length; return c }`},
	{"RegExpSplit", `const s = "alpha, beta,gamma,  delta, epsilon,zeta, eta, theta"; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.split(/,\s*/).length; return c }`},
	{"RegExpReplaceFn", `const s = "the quick brown fox jumps over the lazy dog"; function run(n) { let c = 0; for (let i = 0; i < n; i++) c += s.replace(/\b(\w)(\w*)/g, (m, a, b) => a.toUpperCase() + b).length; return c }`},
	{"RegExpURL", `const urls = ["https://example.com/path/to/page?x=1&y=2#frag", "http://localhost:8080/", "ftp://files.example.org/pub/file.txt", "not a url at all"]; const re = /^([a-z][a-z0-9+.-]*):\/\/([^\/?#:]+)(?::(\d+))?(\/[^?#]*)?(?:\?([^#]*))?(?:#(.*))?$/i; function run(n) { let c = 0; for (let i = 0; i < n; i++) { const m = re.exec(urls[i & 3]); if (m) c += m[2].length } return c }`},
}

func BenchmarkPanda(b *testing.B) {
	for _, w := range workloads {
		b.Run(w.name, func(b *testing.B) { newPanda(b).bench(b, w.src) })
	}
}

func BenchmarkGoja(b *testing.B) {
	for _, w := range workloads {
		b.Run(w.name, func(b *testing.B) { newGoja(b).bench(b, w.src) })
	}
}

// ---------------------------------------------------------------------------
// startup: a new runtime with ~600 native members (60 classes x 4 methods,
// 4 getters, 2 accessors), as a browser page does.

const (
	nClasses   = 60
	nMethods   = 4
	nGetters   = 4
	nAccessors = 2
)

var startupClasses = func() []*js.Class {
	noop := func(c *js.Call) (js.Value, error) { return js.Undefined, nil }
	var out []*js.Class
	var parent *js.Class
	for i := 0; i < nClasses; i++ {
		spec := js.ClassSpec{Name: fmt.Sprintf("Iface%d", i)}
		if i%5 != 0 {
			spec.Parent = parent
		}
		for j := 0; j < nMethods; j++ {
			spec.Methods = append(spec.Methods, js.Method{Name: fmt.Sprintf("m%d", j), Length: 1, Fn: noop})
		}
		for j := 0; j < nGetters; j++ {
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("g%d", j), Get: noop})
		}
		for j := 0; j < nAccessors; j++ {
			spec.Accessors = append(spec.Accessors, js.Accessor{Name: fmt.Sprintf("a%d", j), Get: noop, Set: noop})
		}
		c := js.NewClass(spec)
		out = append(out, c)
		parent = c
	}
	return out
}()

func BenchmarkStartupPanda(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		rt.Realm().Install(startupClasses...)
	}
}

func BenchmarkStartupGoja(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		g := &gojaPage{vm: goja.New()}
		var parent *goja.Object
		for c := 0; c < nClasses; c++ {
			p := parent
			if c%5 == 0 {
				p = nil
			}
			_, proto := g.defineClass(fmt.Sprintf("Iface%d", c), p)
			for j := 0; j < nMethods; j++ {
				g.method(proto, fmt.Sprintf("m%d", j), func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
			}
			for j := 0; j < nGetters; j++ {
				g.accessor(proto, fmt.Sprintf("g%d", j), func(goja.Value) goja.Value { return goja.Undefined() }, nil)
			}
			for j := 0; j < nAccessors; j++ {
				g.accessor(proto, fmt.Sprintf("a%d", j), func(goja.Value) goja.Value { return goja.Undefined() }, func(goja.Value, goja.Value) {})
			}
			parent = proto
		}
	}
}

// ---------------------------------------------------------------------------
// polyfill compile: parse + bytecode for browser/*.js (about 13k lines).

func polyfillSources(b *testing.B) map[string]string {
	files, _ := filepath.Glob("../../browser/*.js")
	if len(files) == 0 {
		b.Skip("browser/*.js not found")
	}
	out := map[string]string{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		out[filepath.Base(f)] = string(src)
	}
	return out
}

func BenchmarkPolyfillCompilePanda(b *testing.B) {
	srcs := polyfillSources(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		for name, src := range srcs {
			s, err := js.Compile(name, src)
			if err != nil {
				b.Fatalf("%s: %v", name, err)
			}
			// a function expression: running it compiles to bytecode and
			// creates the closure
			if _, err := rt.RunCompiled(s); err != nil {
				b.Fatalf("%s: %v", name, err)
			}
		}
	}
}

func BenchmarkPolyfillCompileGoja(b *testing.B) {
	srcs := polyfillSources(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm := goja.New()
		for name, src := range srcs {
			p, err := goja.Compile(name, src, true)
			if err != nil {
				b.Fatalf("%s: %v", name, err)
			}
			if _, err := vm.RunProgram(p); err != nil {
				b.Fatalf("%s: %v", name, err)
			}
		}
	}
}

// Per-page cost when the parsed scripts are cached process-wide (the
// browser's situation): panda generates bytecode per runtime, goja reuses
// its Program.
func BenchmarkPolyfillCachedPanda(b *testing.B) {
	srcs := polyfillSources(b)
	var scripts []*js.Script
	for name, src := range srcs {
		s, err := js.Compile(name, src)
		if err != nil {
			b.Fatal(err)
		}
		scripts = append(scripts, s)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rt := js.New()
		for _, s := range scripts {
			if _, err := rt.RunCompiled(s); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkPolyfillCachedGoja(b *testing.B) {
	srcs := polyfillSources(b)
	var progs []*goja.Program
	for name, src := range srcs {
		p, err := goja.Compile(name, src, true)
		if err != nil {
			b.Fatal(err)
		}
		progs = append(progs, p)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		vm := goja.New()
		for _, p := range progs {
			if _, err := vm.RunProgram(p); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// The workloads must compute the same results in both engines.
func TestWorkloadsAgree(t *testing.T) {
	for _, w := range workloads {
		p := newPanda(t)
		g := newGoja(t)
		if _, err := p.realm.RunScript("w.js", w.src); err != nil {
			t.Fatalf("%s panda: %v", w.name, err)
		}
		if _, err := g.vm.RunString(w.src); err != nil {
			t.Fatalf("%s goja: %v", w.name, err)
		}
		pr, _ := p.realm.Global().Get("run")
		pv, err := pr.Object().Call(js.Undefined, js.Int(50))
		if err != nil {
			t.Fatalf("%s panda run: %v", w.name, err)
		}
		gr, _ := goja.AssertFunction(g.vm.Get("run"))
		gv, err := gr(goja.Undefined(), g.vm.ToValue(50))
		if err != nil {
			t.Fatalf("%s goja run: %v", w.name, err)
		}
		ps, gs := pv.String(), gv.String()
		if pv.IsObject() {
			ps = "object"
		}
		if _, ok := gv.(*goja.Object); ok {
			gs = "object"
		}
		if ps != gs {
			t.Errorf("%s: panda %q goja %q", w.name, ps, gs)
		}
	}
}
