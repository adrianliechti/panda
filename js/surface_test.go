package js

import "testing"

// Builtins list their members in V8's order (v8order.txt), lazily built
// ones included, and the RegExp fast paths survive the reordering.
func TestV8Order(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{`Object.getOwnPropertyNames(Object.prototype).join()`,
			"constructor,__defineGetter__,__defineSetter__,hasOwnProperty,__lookupGetter__,__lookupSetter__,isPrototypeOf,propertyIsEnumerable,toString,valueOf,__proto__,toLocaleString"},
		{`Object.getOwnPropertyNames(Math).slice(0, 4).join()`, "abs,acos,acosh,asin"},
		{`Reflect.ownKeys(Map.prototype).map(String).slice(-2).join()`, "Symbol(Symbol.toStringTag),Symbol(Symbol.iterator)"},
		{`Object.getOwnPropertyNames(Object.getPrototypeOf(function* () {}).prototype).join()`, "constructor,next,return,throw"},
		{`Object.getOwnPropertyNames(globalThis).slice(0, 5).join()`, "Object,Function,Array,Number,parseFloat"},
		{`Object.getOwnPropertyNames(RegExp.prototype).slice(0, 3).join()`, "constructor,exec,dotAll"},
		{`'a-b-c'.replace(/-/g, '+') + /(b)/.exec('abc')[1] + 'x1y2'.split(/\d/).join()`, "a+b+cbx,y,"},
	} {
		if got := runJS(t, c.expr); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
}

// A hidden symbol keys properties that scripts can neither list nor meet
// in a proxy trap.
func TestHiddenSymbol(t *testing.T) {
	rt := New()
	re := rt.Realm()
	sym := re.NewHiddenSymbol("hook")
	proto := re.NewObject()
	if err := proto.DefineValue(rt.SymbolAtom(sym), Str("found"), Writable|Configurable); err != nil {
		t.Fatal(err)
	}
	g := re.Global()
	_ = g.Set("proto", proto.Value())
	_ = g.Set("sym", sym)
	_ = g.Set("lookup", re.NewFunction("lookup", 1, func(call *Call) (Value, error) {
		o := call.Arg(0).Object()
		v, err := o.GetAtom(rt.SymbolAtom(sym))
		return v, err
	}).Value())
	for _, c := range []struct{ expr, want string }{
		{`Reflect.ownKeys(proto).length`, "0"},
		{`Object.getOwnPropertySymbols(proto).length`, "0"},
		{`lookup(Object.create(proto))`, "found"},
		{`var seen = []; var p = new Proxy({}, { get(t, k) { seen.push(String(k)); }, has(t, k) { seen.push(String(k)); return false; } });
		  String(lookup(p)) + ',' + seen.length`, "undefined,0"},
		{`var r = Proxy.revocable({}, {}); r.revoke(); String(lookup(r.proxy))`, "undefined"},
	} {
		v, err := rt.RunScript("test.js", c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := rt.toString(v).String(); got != c.want {
			t.Errorf("%s = %q, want %q", c.expr, got, c.want)
		}
	}
}
