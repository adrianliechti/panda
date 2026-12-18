package browser

import (
	"strconv"

	"scout/js"
	"scout/wasm"
)

// installWasmNatives adds the helpers wasm.js builds the WebAssembly
// namespace on (wasm.go has the runtime side).
func (c *Context) installWasmNatives(n *js.Object) {
	vm := c.realm
	b := c.page.b
	set := func(name string, f js.Func) { _ = n.Set(name, newFn(vm, name, f)) }
	store := func() *wasmStore { return b.wasmStore() }
	handle := func(v js.Value) int64 { return int64(toNum(v)) }
	num := func(x int64) js.Value { return js.Number(float64(x)) }
	// fail throws err: a JavaScript exception as it is, a wasmError as the
	// realm's error of its kind (prefixed by the API that failed)
	fail := func(err error, api string) (js.Value, error) {
		if we, ok := err.(*wasmError); ok && api != "" && (we.kind == "CompileError" || we.kind == "LinkError") {
			err = &wasmError{we.kind, api + ": " + we.msg}
		}
		return js.Undefined, c.wasmJSErr(err)
	}
	illegal := func() (js.Value, error) { return js.Undefined, js.TypeError("Illegal invocation") }
	bytesArg := func(v js.Value) []byte {
		o, ok := asObj(v)
		if !ok {
			return nil
		}
		data, _ := o.Bytes()
		return append([]byte(nil), data...)
	}
	list := func(vals ...any) js.Value {
		out := make([]js.Value, len(vals))
		for i, x := range vals {
			switch x := x.(type) {
			case string:
				out[i] = js.Str(x)
			case int:
				out[i] = js.Number(float64(x))
			case int64:
				out[i] = js.Number(float64(x))
			case bool:
				out[i] = js.Bool(x)
			case js.Value:
				out[i] = x
			}
		}
		return newArray(vm, out).Value()
	}
	c.onDispose = append(c.onDispose, c.wasmDispose)

	// Modules
	set("wasmCompile", func(call *js.Call) (js.Value, error) {
		h, err := store().compile(bytesArg(call.Arg(0)))
		if err != nil {
			return fail(err, call.String(1))
		}
		return num(h), nil
	})
	set("wasmCompileAsync", func(call *js.Call) (js.Value, error) {
		bin, api := bytesArg(call.Arg(0)), call.String(1)
		p, resolve, reject := vm.NewPromise()
		go func() {
			h, err := store().compile(bin)
			c.page.post(func() {
				if c.disposed {
					return
				}
				if err != nil {
					if we, ok := err.(*wasmError); ok {
						err = &wasmError{we.kind, api + ": " + we.msg}
					}
					reject(c.wasmErrorValue(err))
					return
				}
				resolve(num(h))
			})
		}()
		return p.Value(), nil
	})
	set("wasmValidate", func(call *js.Call) (js.Value, error) {
		return js.Bool(wasm.Validate(bytesArg(call.Arg(0))) == nil), nil
	})
	module := func(v js.Value) *wasm.Module { m, _ := store().get(handle(v)).(*wasm.Module); return m }
	// wasmModuleImports(h) -> [[module, name, kind, valtype, mutable]]
	set("wasmModuleImports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		var out []js.Value
		for _, im := range m.Imports {
			out = append(out, list(im.Module, im.Name, im.Kind.String(), int(im.Global.Type), im.Global.Mutable))
		}
		return newArray(vm, out).Value(), nil
	})
	// wasmModuleExports(h) -> [[name, kind]]
	set("wasmModuleExports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		var out []js.Value
		for _, ex := range m.Exports {
			out = append(out, list(ex.Name, ex.Kind.String()))
		}
		return newArray(vm, out).Value(), nil
	})
	set("wasmCustomSections", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		name := call.String(1)
		var out []js.Value
		for _, cs := range m.Customs {
			if cs.Name == name {
				out = append(out, vm.NewArrayBuffer(append([]byte(nil), cs.Data...)).Value())
			}
		}
		return newArray(vm, out).Value(), nil
	})

	// Instances: wasmInstantiate(h, imports, api) -> the exports' handles
	set("wasmInstantiate", func(call *js.Call) (js.Value, error) {
		s := store()
		m := module(call.Arg(0))
		if m == nil {
			return illegal()
		}
		lst, _ := asObj(call.Arg(1))
		args := make([]wasmImportArg, len(m.Imports))
		for i := range args {
			v := jsGet(lst, strconv.Itoa(i))
			if _, ok := assertFunction(v); ok {
				args[i].fn = v
			} else if o, ok := asObj(v); ok {
				args[i].fn, args[i].suspending = jsGet(o, "suspending"), true // a Suspending import
			} else {
				args[i].handle = handle(v)
			}
		}
		handles, err := c.wasmInstantiate(s, m, args)
		if err != nil {
			return fail(err, call.String(2))
		}
		out := make([]js.Value, len(handles))
		for i, h := range handles {
			out[i] = num(h)
		}
		return newArray(vm, out).Value(), nil
	})

	// Functions: wasmFuncInfo(h) -> [index, params, results]
	fnOf := func(v js.Value) *wasm.Func { f, _ := store().get(handle(v)).(*wasm.Func); return f }
	set("wasmFuncInfo", func(call *js.Call) (js.Value, error) {
		f := fnOf(call.Arg(0))
		if f == nil {
			return js.Null, nil
		}
		ft := f.Type()
		return list(store().funcName(f), typeString(ft.Params), typeString(ft.Results)), nil
	})
	rawArgs := func(f *wasm.Func, v js.Value) []js.Value {
		var args []js.Value
		if o, ok := asObj(v); ok {
			for i := range f.Type().Params {
				args = append(args, jsGet(o, strconv.Itoa(i)))
			}
		}
		return args
	}
	set("wasmCall", func(call *js.Call) (js.Value, error) {
		f := fnOf(call.Arg(0))
		if f == nil {
			return illegal()
		}
		res, err := c.wasmCall(store(), f, rawArgs(f, call.Arg(1)))
		if err != nil {
			return fail(err, "")
		}
		return newArray(vm, res).Value(), nil
	})
	// wasmCallPromising(h, args) -> a promise of the raw results
	set("wasmCallPromising", func(call *js.Call) (js.Value, error) {
		f := fnOf(call.Arg(0))
		if f == nil {
			return illegal()
		}
		v, err := c.wasmCallPromising(store(), f, rawArgs(f, call.Arg(1)))
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})

	// Externrefs: JavaScript values by handle (0 is null)
	set("wasmExternNew", func(call *js.Call) (js.Value, error) {
		p := c.page
		if p.wasmExterns == nil {
			p.wasmExterns = map[uint64]js.Value{}
		}
		p.wasmExternSeq++
		p.wasmExterns[p.wasmExternSeq] = call.Arg(0)
		return js.Number(float64(p.wasmExternSeq)), nil
	})
	set("wasmExternGet", func(call *js.Call) (js.Value, error) {
		if v, ok := c.page.wasmExterns[uint64(toNum(call.Arg(0)))]; ok {
			return v, nil
		}
		return js.Undefined, nil
	})

	// Memories
	memOf := func(v js.Value) *wasm.Memory { m, _ := store().get(handle(v)).(*wasm.Memory); return m }
	// wasmMemNew(initial, maximum (-1: none), shared)
	set("wasmMemNew", func(call *js.Call) (js.Value, error) {
		s := store()
		l := wasm.Limits{Min: uint64(toNum(call.Arg(0))), Shared: call.Arg(2).Truthy()}
		if mx := toNum(call.Arg(1)); mx >= 0 {
			l.HasMax, l.Max = true, uint64(mx)
		}
		mem, err := wasm.NewMemory(l)
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Memory(): could not allocate memory"}, "")
		}
		if l.Shared {
			return num(s.handle(mem)), nil // other agents may use it
		}
		return num(c.wasmOwn(s, mem)), nil
	})
	set("wasmMemBuffer", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return illegal()
		}
		return c.wasmMemoryBuffer(m).Value(), nil
	})
	// wasmMemGrow(h, delta) -> the previous size in pages, or -1
	set("wasmMemGrow", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return illegal()
		}
		prev, ok := m.Grow(uint64(toNum(call.Arg(1))))
		c.wasmRefreshBuffers()
		if !ok {
			return js.Number(-1), nil
		}
		return js.Number(float64(prev)), nil
	})
	set("wasmMemShared", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		return js.Bool(m != nil && m.Shared()), nil
	})

	// Tables
	tableOf := func(v js.Value) *wasm.Table { t, _ := store().get(handle(v)).(*wasm.Table); return t }
	// wasmTableNew(elem, initial, maximum (-1: none), init)
	set("wasmTableNew", func(call *js.Call) (js.Value, error) {
		s := store()
		tt := wasm.TableType{Elem: wasm.ValType(toNum(call.Arg(0))), Limits: wasm.Limits{Min: uint64(toNum(call.Arg(1)))}}
		if mx := toNum(call.Arg(2)); mx >= 0 {
			tt.HasMax, tt.Max = true, uint64(mx)
		}
		init, err := c.wasmBits(s, tt.Elem, call.Arg(3))
		if err != nil {
			return fail(err, "")
		}
		t, err := wasm.NewTable(tt, init)
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Table(): could not allocate table"}, "")
		}
		return num(c.wasmOwn(s, t)), nil
	})
	set("wasmTableType", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		return js.Number(float64(t.Type().Elem)), nil
	})
	set("wasmTableSize", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		return js.Number(float64(t.Size())), nil
	})
	set("wasmTableGet", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, ok := t.Get(uint32(toNum(call.Arg(1))))
		if !ok {
			return fail(&wasmError{"RangeError", "WebAssembly.Table.get(): invalid address"}, "")
		}
		v, err := c.wasmRaw(store(), t.Type().Elem, bits)
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmTableSet", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, err := c.wasmBits(store(), t.Type().Elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		if !t.Set(uint32(toNum(call.Arg(1))), bits) {
			return fail(&wasmError{"RangeError", "WebAssembly.Table.set(): invalid address"}, "")
		}
		return js.Undefined, nil
	})
	// wasmTableGrow(h, delta, init) -> the previous size, or -1
	set("wasmTableGrow", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return illegal()
		}
		bits, err := c.wasmBits(store(), t.Type().Elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		prev, ok := t.Grow(uint32(toNum(call.Arg(1))), bits)
		if !ok {
			return js.Number(-1), nil
		}
		return js.Number(float64(prev)), nil
	})

	// Globals
	globalOf := func(v js.Value) *wasm.Global { g, _ := store().get(handle(v)).(*wasm.Global); return g }
	// wasmGlobalNew(valtype, mutable, raw)
	set("wasmGlobalNew", func(call *js.Call) (js.Value, error) {
		s := store()
		gt := wasm.GlobalType{Type: wasm.ValType(toNum(call.Arg(0))), Mutable: call.Arg(1).Truthy()}
		bits, err := c.wasmBits(s, gt.Type, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		return num(c.wasmOwn(s, wasm.NewGlobal(gt, bits))), nil
	})
	set("wasmGlobalType", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		return list(int(g.Type().Type), g.Type().Mutable), nil
	})
	set("wasmGlobalGet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		v, err := c.wasmRaw(store(), g.Type().Type, g.Get())
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmGlobalSet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return illegal()
		}
		bits, err := c.wasmBits(store(), g.Type().Type, call.Arg(1))
		if err != nil {
			return fail(err, "")
		}
		g.Set(bits)
		return js.Undefined, nil
	})

	// Tags: wasmTagNew(params) -> h; wasmTagParams(h) -> params
	set("wasmTagNew", func(call *js.Call) (js.Value, error) {
		return num(c.wasmOwn(store(), wasm.NewTag(typesOf(call.String(0))))), nil
	})
	set("wasmTagParams", func(call *js.Call) (js.Value, error) {
		t, _ := store().get(handle(call.Arg(0))).(*wasm.Tag)
		if t == nil {
			return illegal()
		}
		return js.Str(typeString(t.Params())), nil
	})
	set("wasmJSTag", func(call *js.Call) (js.Value, error) {
		s := store()
		return num(s.handle(s.jsTag)), nil
	})
}
