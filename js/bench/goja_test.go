//go:build gojabench

// The goja side of the benchmarks. goja is not a dependency of the module;
// to run these, add it to go.mod (go get github.com/dop251/goja) and pass
// -tags gojabench.

package bench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"panda/js"
)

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

func BenchmarkGoja(b *testing.B) {
	for _, w := range workloads {
		b.Run(w.name, func(b *testing.B) { newGoja(b).bench(b, w.src) })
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

var gojaPolyfillPrograms []*goja.Program

func gojaPrograms(tb testing.TB) []*goja.Program {
	if gojaPolyfillPrograms == nil {
		for _, f := range loadPolyfills(tb) {
			p, err := goja.Compile("panda:"+f[0], f[1], true)
			if err != nil {
				tb.Fatalf("%s: %v", f[0], err)
			}
			gojaPolyfillPrograms = append(gojaPolyfillPrograms, p)
		}
	}
	return gojaPolyfillPrograms
}

func gojaPageStartup(progs []*goja.Program) error {
	vm := goja.New()
	g := &gojaPage{vm: vm}
	ctors := map[string]*goja.Object{}
	protos := map[string]*goja.Object{}
	for _, pc := range pageClasses {
		name := pc[0]
		ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object { return call.This }).(*goja.Object)
		_ = ctor.DefineDataProperty("name", vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
		proto := ctor.Get("prototype").(*goja.Object)
		if p := pc[1]; p != "" {
			_ = proto.SetPrototype(protos[p])
			_ = ctor.SetPrototype(ctors[p])
		}
		_ = proto.DefineDataPropertySymbol(goja.SymToStringTag, vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
		_ = vm.GlobalObject().DefineDataProperty(name, ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
		ctors[name], protos[name] = ctor, proto
		for j := 0; j < 4; j++ {
			g.method(proto, fmt.Sprintf("%sM%d", name, j), func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
			g.accessor(proto, fmt.Sprintf("%sG%d", name, j), func(goja.Value) goja.Value { return goja.Undefined() }, nil)
		}
		for j := 0; j < 2; j++ {
			g.accessor(proto, fmt.Sprintf("%sA%d", name, j), func(goja.Value) goja.Value { return goja.Undefined() }, func(goja.Value, goja.Value) {})
		}
	}
	inst := func(name string) *goja.Object {
		o := vm.NewObject()
		_ = o.SetPrototype(protos[name])
		return o
	}
	glob := vm.GlobalObject()
	_ = glob.Set("window", glob)
	_ = glob.Set("self", glob)
	_ = glob.Set("document", inst("Document"))
	_ = glob.Set("navigator", inst("Navigator"))
	_ = glob.Set("location", inst("Location"))
	if _, err := vm.RunString(pagePrelude); err != nil {
		return err
	}
	n := vm.NewObject()
	for _, name := range nativeNames {
		_ = n.Set(name, func(goja.FunctionCall) goja.Value { return goja.Undefined() })
	}
	_ = n.Set("isWorker", false)
	for i, p := range progs {
		fn, err := vm.RunProgram(p)
		if err != nil {
			return fmt.Errorf("%s: %w", polyfillOrder[i], err)
		}
		call, _ := goja.AssertFunction(fn)
		if _, err := call(goja.Undefined(), n); err != nil {
			return fmt.Errorf("%s: %w", polyfillOrder[i], err)
		}
	}
	return nil
}

func BenchmarkPageStartupGoja(b *testing.B) {
	progs := gojaPrograms(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := gojaPageStartup(progs); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPageStartupGoja(t *testing.T) {
	if err := gojaPageStartup(gojaPrograms(t)); err != nil {
		t.Errorf("goja: %v", err)
	}
}
