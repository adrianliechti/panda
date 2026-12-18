package browser

import (
	"context"
	"strconv"

	"scout/js"
)

// installWasmNatives adds the helpers wasm.js builds the WebAssembly
// namespace on (wasm.go has the runtime side).
func (c *Context) installWasmNatives(n *js.Object) {
	vm := c.realm
	b := c.page.b
	set := func(name string, f js.Func) { _ = n.Set(name, newFn(vm, name, f)) }
	store := func() *wasmStore { return b.wasmStore() }
	handle := func(v js.Value) int64 { return int64(toNum(v)) }
	// fail throws err: a JavaScript exception as it is, a wasmError as the
	// realm's error of its kind (prefixed by the API that failed)
	fail := func(err error, api string) (js.Value, error) {
		if we, ok := err.(*wasmError); ok && api != "" && (we.kind == "CompileError" || we.kind == "LinkError") {
			err = &wasmError{we.kind, api + ": " + we.msg}
		}
		if _, ok := err.(*wasmError); ok {
			return js.Undefined, c.wasmJSError(err)
		}
		return js.Undefined, err
	}
	bytesArg := func(v js.Value) []byte {
		o, ok := asObj(v)
		if !ok {
			return nil
		}
		data, _ := o.Bytes()
		return append([]byte(nil), data...)
	}
	strs := func(vals ...any) js.Value {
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
		return js.Number(float64(h)), nil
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
				resolve(js.Number(float64(h)))
			})
		}()
		return p.Value(), nil
	})
	set("wasmValidate", func(call *js.Call) (js.Value, error) {
		ctx := context.Background()
		cm, err := store().rt.CompileModule(ctx, bytesArg(call.Arg(0)))
		if err != nil {
			return js.Bool(false), nil
		}
		cm.Close(ctx)
		return js.Bool(true), nil
	})
	module := func(v js.Value) *wasmModule { m, _ := store().get(handle(v)).(*wasmModule); return m }
	// wasmModuleImports(h) -> [[module, name, kind, valtype, mutable]]
	set("wasmModuleImports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		var out []js.Value
		for _, im := range m.info.imports {
			out = append(out, strs(im.module, im.name, wasmKindNames[im.kind], int(im.global.val), im.global.mutable))
		}
		return newArray(vm, out).Value(), nil
	})
	// wasmModuleExports(h) -> [[name, kind]]
	set("wasmModuleExports", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		var out []js.Value
		for _, ex := range m.info.exports {
			out = append(out, strs(ex.name, wasmKindNames[ex.kind]))
		}
		return newArray(vm, out).Value(), nil
	})
	set("wasmCustomSections", func(call *js.Call) (js.Value, error) {
		m := module(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		name := call.String(1)
		var out []js.Value
		for _, cs := range m.info.customs {
			if cs.name == name {
				out = append(out, vm.NewArrayBuffer(append([]byte(nil), cs.data...)).Value())
			}
		}
		return newArray(vm, out).Value(), nil
	})

	// Instances: wasmInstantiate(h, imports, api) -> the exports' handles
	set("wasmInstantiate", func(call *js.Call) (js.Value, error) {
		s := store()
		m := module(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		list, _ := asObj(call.Arg(1))
		args := make([]wasmImportArg, len(m.info.imports))
		for i := range args {
			v := jsGet(list, strconv.Itoa(i))
			if _, ok := assertFunction(v); ok {
				args[i].fn = v
			} else if o, ok := asObj(v); ok {
				args[i].fn, args[i].suspending = jsGet(o, "suspending"), true // a Suspending import
			} else {
				args[i].handle = handle(v)
			}
		}
		_, handles, err := c.wasmInstantiate(s, m, args)
		if err != nil {
			return fail(err, call.String(2))
		}
		out := make([]js.Value, len(handles))
		for i, h := range handles {
			out[i] = js.Number(float64(h))
		}
		return newArray(vm, out).Value(), nil
	})

	// Functions: wasmFuncInfo(h) -> [index, params, results]
	fnOf := func(v js.Value) *wasmFunc { f, _ := store().get(handle(v)).(*wasmFunc); return f }
	set("wasmFuncInfo", func(call *js.Call) (js.Value, error) {
		f := fnOf(call.Arg(0))
		if f == nil {
			return js.Null, nil
		}
		return strs(int(f.index), string(f.typ.params), string(f.typ.results)), nil
	})
	set("wasmCall", func(call *js.Call) (js.Value, error) {
		s := store()
		f := fnOf(call.Arg(0))
		if f == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		var args []js.Value
		if o, ok := asObj(call.Arg(1)); ok {
			for i := range f.typ.params {
				args = append(args, jsGet(o, strconv.Itoa(i)))
			}
		}
		res, err := c.wasmCall(s, f, args)
		if err != nil {
			return fail(err, "")
		}
		return newArray(vm, res).Value(), nil
	})

	// wasmCallPromising(h, args) -> a promise of the raw results
	set("wasmCallPromising", func(call *js.Call) (js.Value, error) {
		s := store()
		f := fnOf(call.Arg(0))
		if f == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		var args []js.Value
		if o, ok := asObj(call.Arg(1)); ok {
			for i := range f.typ.params {
				args = append(args, jsGet(o, strconv.Itoa(i)))
			}
		}
		v, err := c.wasmCallPromising(s, f, args)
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
	memOf := func(v js.Value) *wasmMem { m, _ := store().get(handle(v)).(*wasmMem); return m }
	// wasmMemNew(initial, maximum (-1: none), shared)
	set("wasmMemNew", func(call *js.Call) (js.Value, error) {
		s := store()
		l := wasmLimits{min: uint64(toNum(call.Arg(0))), shared: call.Arg(2).Truthy()}
		if mx := toNum(call.Arg(1)); mx >= 0 {
			l.hasMax, l.max = true, uint64(mx)
		}
		mod, err := s.instantiate(context.Background(), "m", wasmMemoryModule(l))
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Memory(): could not allocate memory"}, "")
		}
		if !l.shared {
			c.wasm.modules = append(c.wasm.modules, mod)
		}
		return js.Number(float64(s.memHandle(mod.ExportedMemory("m"), mod, "m", l.shared))), nil
	})
	set("wasmMemBuffer", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		return c.wasmMemoryBuffer(handle(call.Arg(0)), m).Value(), nil
	})
	// wasmMemGrow(h, delta) -> the previous size in pages, or -1
	set("wasmMemGrow", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		if m == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		prev, ok := m.mem.Grow(uint32(toNum(call.Arg(1))))
		c.wasmRefreshBuffers()
		if !ok {
			return js.Number(-1), nil
		}
		return js.Number(float64(prev)), nil
	})
	set("wasmMemShared", func(call *js.Call) (js.Value, error) {
		m := memOf(call.Arg(0))
		return js.Bool(m != nil && m.shared), nil
	})

	// Tables
	tableOf := func(v js.Value) *wasmTable { t, _ := store().get(handle(v)).(*wasmTable); return t }
	helper := func(t *wasmTable) (*wasmTable, error) {
		if t.helper == nil {
			m, err := store().instantiate(context.Background(), "x", wasmTableHelper(t.owner.Name(), t.name, t.typ))
			if err != nil {
				return nil, err
			}
			t.helper = m
			c.wasm.modules = append(c.wasm.modules, m)
		}
		return t, nil
	}
	tcall := func(t *wasmTable, name string, args ...uint64) ([]uint64, error) {
		if _, err := helper(t); err != nil {
			return nil, err
		}
		res, err := t.helper.ExportedFunction(name).Call(context.Background(), args...)
		if err != nil {
			return nil, c.wasmCallErr(err)
		}
		return res, nil
	}
	// wasmTableNew(elem, initial, maximum (-1: none), init)
	set("wasmTableNew", func(call *js.Call) (js.Value, error) {
		s := store()
		tt := wasmTableType{elem: byte(toNum(call.Arg(0))), limits: wasmLimits{min: uint64(toNum(call.Arg(1)))}}
		if mx := toNum(call.Arg(2)); mx >= 0 {
			tt.limits.hasMax, tt.limits.max = true, uint64(mx)
		}
		mod, err := s.instantiate(context.Background(), "t", wasmTableModule(tt))
		if err != nil {
			return fail(&wasmError{"RangeError", "WebAssembly.Table(): could not allocate table"}, "")
		}
		c.wasm.modules = append(c.wasm.modules, mod)
		t := &wasmTable{owner: mod, name: "t", typ: tt}
		if init := call.Arg(3); !init.IsNull() && !init.IsUndefined() && toNum(init) != 0 {
			bits, err := c.wasmBits(s, tt.elem, init)
			if err != nil {
				return fail(err, "")
			}
			for i := uint64(0); i < tt.limits.min; i++ {
				if _, err := tcall(t, "set", i, bits); err != nil {
					return fail(err, "")
				}
			}
		}
		return js.Number(float64(s.add(t))), nil
	})
	set("wasmTableType", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		return js.Number(float64(t.typ.elem)), nil
	})
	set("wasmTableSize", func(call *js.Call) (js.Value, error) {
		t := tableOf(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		res, err := tcall(t, "size")
		if err != nil {
			return fail(err, "")
		}
		return js.Number(float64(uint32(res[0]))), nil
	})
	set("wasmTableGet", func(call *js.Call) (js.Value, error) {
		s := store()
		t := tableOf(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		res, err := tcall(t, "get", uint64(uint32(toNum(call.Arg(1)))))
		if err != nil {
			return fail(err, "")
		}
		v, err := c.wasmRaw(s, t.typ.elem, res[0])
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmTableSet", func(call *js.Call) (js.Value, error) {
		s := store()
		t := tableOf(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		bits, err := c.wasmBits(s, t.typ.elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		if _, err := tcall(t, "set", uint64(uint32(toNum(call.Arg(1)))), bits); err != nil {
			return fail(err, "")
		}
		return js.Undefined, nil
	})
	// wasmTableGrow(h, delta, init) -> the previous size, or -1
	set("wasmTableGrow", func(call *js.Call) (js.Value, error) {
		s := store()
		t := tableOf(call.Arg(0))
		if t == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		bits, err := c.wasmBits(s, t.typ.elem, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		res, err := tcall(t, "grow", uint64(uint32(toNum(call.Arg(1)))), bits)
		if err != nil {
			return fail(err, "")
		}
		return js.Number(float64(int32(uint32(res[0])))), nil
	})

	// Globals
	globalOf := func(v js.Value) *wasmGlobal { g, _ := store().get(handle(v)).(*wasmGlobal); return g }
	// wasmGlobalNew(valtype, mutable, raw)
	set("wasmGlobalNew", func(call *js.Call) (js.Value, error) {
		s := store()
		gt := wasmGlobalType{val: byte(toNum(call.Arg(0))), mutable: call.Arg(1).Truthy()}
		bits, err := c.wasmBits(s, gt.val, call.Arg(2))
		if err != nil {
			return fail(err, "")
		}
		def := gt
		ref := gt.val == wasmFuncref || gt.val == wasmExternref
		if ref && bits != 0 {
			def.mutable = true // a reference is set after (constants are null)
		}
		init := bits
		if ref {
			init = 0
		}
		mod, err := s.instantiate(context.Background(), "g", wasmGlobalModule(def, init))
		if err != nil {
			return fail(err, "")
		}
		c.wasm.modules = append(c.wasm.modules, mod)
		g := mod.ExportedGlobal("g")
		if ref && bits != 0 {
			if mg, ok := g.(interface{ Set(uint64) }); ok {
				mg.Set(bits)
			}
		}
		return js.Number(float64(s.add(&wasmGlobal{owner: mod, name: "g", typ: gt, g: g}))), nil
	})
	set("wasmGlobalType", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		return strs(int(g.typ.val), g.typ.mutable), nil
	})
	set("wasmGlobalGet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		v, err := c.wasmRaw(store(), g.typ.val, g.g.Get())
		if err != nil {
			return fail(err, "")
		}
		return v, nil
	})
	set("wasmGlobalSet", func(call *js.Call) (js.Value, error) {
		g := globalOf(call.Arg(0))
		if g == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		bits, err := c.wasmBits(store(), g.typ.val, call.Arg(1))
		if err != nil {
			return fail(err, "")
		}
		if mg, ok := g.g.(interface{ Set(uint64) }); ok {
			mg.Set(bits)
		}
		return js.Undefined, nil
	})
}
