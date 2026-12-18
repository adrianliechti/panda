package browser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/experimental/table"

	"scout/js"
)

// WebAssembly. The browser's pages and workers share one wazero runtime
// (wasmStore): a module compiled in a page can be instantiated in a worker
// it was sent to. wasm.js has the JavaScript API; it converts values to and
// from WebAssembly's types and hands them to the natives here as plain
// values ("raw"): i32, f32 and f64 numbers, i64 decimal strings, externrefs
// and funcrefs as handles.
//
// Each import of an instance comes from wherever the import object says: a
// JavaScript function (a host function), or the Memory, Table, Global or
// exported function of another module. wazero links a module's imports by
// module name, so each import module name of an instance is resolved to a
// module made for it: the host functions' module, or a proxy that imports
// each item from its owner and exports it under the imported name.

type wasmStore struct {
	mu   sync.Mutex
	rt   wazero.Runtime
	seq  int64
	objs map[int64]any // handles: *wasmModule, *wasmFunc, *wasmMem, *wasmTable, *wasmGlobal
	// identities: one handle per function, memory and funcref
	funcKeys map[string]int64
	memKeys  map[api.Memory]int64
	refs     map[uint64]int64
	sigs     map[string]wasmFuncType // the function types of the compiled modules
	scratch  api.Module              // wasmScratchModule
}

type wasmModule struct {
	compiled wazero.CompiledModule
	info     *wasmInfo
}

type wasmFunc struct {
	fn    api.Function
	typ   wasmFuncType
	index uint32     // its index in its module (the JavaScript function's name)
	owner api.Module // a module exporting it, and the name (nil: reached through a table only)
	name  string
	ref   uint64 // its funcref, once known
}

type wasmMem struct {
	owner  api.Module
	name   string
	mem    api.Memory
	shared bool
}

type wasmTable struct {
	owner  api.Module
	name   string
	typ    wasmTableType
	helper api.Module // wasmTableHelper
}

type wasmGlobal struct {
	owner api.Module
	name  string
	typ   wasmGlobalType
	g     api.Global
}

// wasmRealm is a realm's WebAssembly state: the exception a JavaScript
// import threw, while the runtime unwinds to the call that gets it, and the
// modules the realm instantiated or made, closed with it.
type wasmRealm struct {
	throw   error
	modules []api.Module
}

// wasmError is a failure that wasm.js throws as the realm's error of that
// kind: CompileError, LinkError, RuntimeError, TypeError or RangeError.
type wasmError struct{ kind, msg string }

func (e *wasmError) Error() string { return e.kind + ": " + e.msg }

func (b *Browser) wasmStore() *wasmStore {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wasm == nil {
		cfg := wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 |
			experimental.CoreFeaturesThreads | experimental.CoreFeaturesTailCall |
			experimental.CoreFeaturesExtendedConst | experimental.CoreFeaturesExceptionHandling)
		b.wasm = &wasmStore{rt: wazero.NewRuntimeWithConfig(context.Background(), cfg), objs: map[int64]any{},
			funcKeys: map[string]int64{}, memKeys: map[api.Memory]int64{}, refs: map[uint64]int64{}, sigs: map[string]wasmFuncType{}}
	}
	return b.wasm
}

func (s *wasmStore) add(o any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.objs[s.seq] = o
	return s.seq
}

func (s *wasmStore) get(h int64) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objs[h]
}

func (s *wasmStore) name(prefix string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return prefix + strconv.FormatInt(s.seq, 10)
}

// instantiate compiles and instantiates a generated module.
func (s *wasmStore) instantiate(ctx context.Context, prefix string, bin []byte) (api.Module, error) {
	cm, err := s.rt.CompileModule(ctx, bin)
	if err != nil {
		return nil, err
	}
	return s.rt.InstantiateModule(ctx, cm, wazero.NewModuleConfig().WithName(s.name(prefix)).WithStartFunctions())
}

// compile validates and compiles a module.
func (s *wasmStore) compile(bin []byte) (int64, error) {
	ctx := context.Background()
	cm, err := s.rt.CompileModule(ctx, bin)
	if err != nil {
		return 0, &wasmError{"CompileError", wasmCompileMessage(err)}
	}
	info, err := parseWasm(bin)
	if err != nil {
		cm.Close(ctx)
		return 0, &wasmError{"CompileError", err.Error()}
	}
	s.mu.Lock()
	for _, t := range info.types {
		s.sigs[t.key()] = t
	}
	s.mu.Unlock()
	return s.add(&wasmModule{compiled: cm, info: info}), nil
}

func wasmCompileMessage(err error) string {
	m := err.Error()
	if i := strings.Index(m, "\n"); i >= 0 {
		m = m[:i]
	}
	return m
}

// exportHandle is the handle of function index of instance owner, which
// exports it as name (one handle per function of an instance).
func (s *wasmStore) exportHandle(owner api.Module, name string, index uint32, fn api.Function) int64 {
	key := owner.Name() + "#" + strconv.FormatUint(uint64(index), 10)
	s.mu.Lock()
	if h, ok := s.funcKeys[key]; ok {
		s.mu.Unlock()
		return h
	}
	s.mu.Unlock()
	d := fn.Definition()
	h := s.add(&wasmFunc{fn: fn, typ: wasmFuncType{params: d.ParamTypes(), results: d.ResultTypes()}, index: d.Index(), owner: owner, name: name})
	s.mu.Lock()
	s.funcKeys[key] = h
	s.mu.Unlock()
	return h
}

func (s *wasmStore) memHandle(m api.Memory, owner api.Module, name string, shared bool) int64 {
	s.mu.Lock()
	if h, ok := s.memKeys[m]; ok {
		s.mu.Unlock()
		return h
	}
	s.mu.Unlock()
	h := s.add(&wasmMem{owner: owner, name: name, mem: m, shared: shared})
	s.mu.Lock()
	s.memKeys[m] = h
	s.mu.Unlock()
	return h
}

// refOf is the funcref of a function.
func (s *wasmStore) refOf(h int64) (uint64, error) {
	f, _ := s.get(h).(*wasmFunc)
	if f == nil {
		return 0, &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}
	}
	if f.ref != 0 {
		return f.ref, nil
	}
	if f.owner == nil {
		return 0, &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}
	}
	ctx := context.Background()
	m, err := s.instantiate(ctx, "r", wasmRefHelper(f.owner.Name(), f.name, f.typ))
	if err != nil {
		return 0, err
	}
	defer m.Close(ctx)
	res, err := m.ExportedFunction("r").Call(ctx)
	if err != nil {
		return 0, err
	}
	f.ref = res[0]
	s.mu.Lock()
	s.refs[f.ref] = h
	s.mu.Unlock()
	return f.ref, nil
}

// funcOfRef is the function a funcref stands for: found through a table
// with each function type the store knows until one matches.
func (s *wasmStore) funcOfRef(ref uint64) (int64, error) {
	if ref == 0 {
		return 0, nil
	}
	s.mu.Lock()
	if h, ok := s.refs[ref]; ok {
		s.mu.Unlock()
		return h, nil
	}
	sigs := make([]wasmFuncType, 0, len(s.sigs))
	for _, t := range s.sigs {
		sigs = append(sigs, t)
	}
	s.mu.Unlock()
	ctx := context.Background()
	s.mu.Lock()
	if s.scratch == nil {
		s.mu.Unlock()
		m, err := s.instantiate(ctx, "s", wasmScratchModule())
		if err != nil {
			return 0, err
		}
		s.mu.Lock()
		s.scratch = m
	}
	scratch := s.scratch
	s.mu.Unlock()
	if _, err := scratch.ExportedFunction("set").Call(ctx, ref); err != nil {
		return 0, err
	}
	for _, t := range sigs {
		fn := lookupTableFunc(scratch, t)
		if fn == nil {
			continue
		}
		// an exported function of that index and type, whose ref is not
		// known yet, may be it
		d := fn.Definition()
		var cands []int64
		s.mu.Lock()
		for h, o := range s.objs {
			if f, ok := o.(*wasmFunc); ok && f.ref == 0 && f.owner != nil && f.index == d.Index() && f.typ.key() == t.key() {
				cands = append(cands, h)
			}
		}
		s.mu.Unlock()
		for _, h := range cands {
			if r, err := s.refOf(h); err == nil && r == ref {
				return h, nil
			}
		}
		// a function no export names: called through its reference
		h := s.add(&wasmFunc{fn: fn, typ: t, index: d.Index(), ref: ref})
		s.mu.Lock()
		s.refs[ref] = h
		s.mu.Unlock()
		return h, nil
	}
	return 0, &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}
}

func lookupTableFunc(m api.Module, t wasmFuncType) (fn api.Function) {
	defer func() {
		if recover() != nil {
			fn = nil
		}
	}()
	return table.LookupFunction(m, 0, 0, t.params, t.results)
}

// ---------------------------------------------------------------------------
// Values

// wasmBits converts a raw value to the runtime's bits for type t.
func (c *Context) wasmBits(s *wasmStore, t byte, v js.Value) (uint64, error) {
	switch t {
	case wasmI32:
		return uint64(uint32(int32(toNum(v)))), nil
	case wasmI64:
		n, err := strconv.ParseInt(toStr(v), 10, 64)
		if err != nil {
			return 0, &wasmError{"TypeError", "invalid i64"}
		}
		return uint64(n), nil
	case wasmF32:
		return wasmBitsOfF32(toNum(v)), nil
	case wasmF64:
		return math.Float64bits(toNum(v)), nil
	case wasmExternref:
		return uint64(toNum(v)), nil
	case wasmFuncref:
		h := int64(toNum(v))
		if h == 0 {
			return 0, nil
		}
		return s.refOf(h)
	}
	return 0, &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}
}

// wasmRaw converts bits of type t to a raw value.
func (c *Context) wasmRaw(s *wasmStore, t byte, bits uint64) (js.Value, error) {
	switch t {
	case wasmI32:
		return js.Number(float64(int32(uint32(bits)))), nil
	case wasmI64:
		return js.Str(strconv.FormatInt(int64(bits), 10)), nil
	case wasmF32:
		return js.Number(float64(math.Float32frombits(uint32(bits)))), nil
	case wasmF64:
		return js.Number(math.Float64frombits(bits)), nil
	case wasmExternref:
		return js.Number(float64(bits)), nil
	case wasmFuncref:
		h, err := s.funcOfRef(bits)
		return js.Number(float64(h)), err
	}
	return js.Undefined, &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}
}

// ---------------------------------------------------------------------------
// Calls

// wasmThrown unwinds a call into a host function: the JavaScript
// exception is c.wasm.throw.
type wasmThrown struct{}

// wasmCallErr turns a failed call into what the native throws: the
// exception a JavaScript import threw, or a trap.
func (c *Context) wasmCallErr(err error) error {
	if c.wasm.throw != nil {
		e := c.wasm.throw
		c.wasm.throw = nil
		return e
	}
	var we *wasmError
	if errors.As(err, &we) {
		return err
	}
	m := err.Error()
	if i := strings.Index(m, "wasm error: "); i >= 0 {
		m = m[i+len("wasm error: "):]
	}
	if i := strings.Index(m, "\n"); i >= 0 {
		m = m[:i]
	}
	switch m {
	case "stack overflow":
		return &wasmError{"RangeError", "Maximum call stack size exceeded"}
	case "integer divide by zero":
		m = "divide by zero"
	case "integer overflow":
		m = "divide result unrepresentable"
	case "invalid conversion to integer":
		m = "float unrepresentable in integer range"
	case "out of bounds memory access":
		m = "memory access out of bounds"
	case "invalid table access":
		m = "table index is out of bounds"
	case "indirect call type mismatch":
		m = "null function or function signature mismatch"
	case "unaligned atomic":
		m = "operation does not support unaligned accesses"
	case "null reference":
		m = "dereferencing a null pointer"
	}
	return &wasmError{"RuntimeError", m}
}

// wasmCall calls a function with raw arguments and returns its raw
// results.
func (c *Context) wasmCall(s *wasmStore, f *wasmFunc, args []js.Value) ([]js.Value, error) {
	params := make([]uint64, len(f.typ.params))
	for i, t := range f.typ.params {
		var a js.Value = js.Undefined
		if i < len(args) {
			a = args[i]
		}
		b, err := c.wasmBits(s, t, a)
		if err != nil {
			return nil, err
		}
		params[i] = b
	}
	res, err := f.fn.Call(context.Background(), params...)
	c.wasmRefreshBuffers()
	if err != nil {
		return nil, c.wasmCallErr(err)
	}
	out := make([]js.Value, len(f.typ.results))
	for i, t := range f.typ.results {
		v, err := c.wasmRaw(s, t, res[i])
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// wasmHostCall runs a JavaScript import for the runtime: wasm.js's
// wasmImportCall converts the arguments, calls it and converts its result.
func (c *Context) wasmHostCall(s *wasmStore, fn js.Value, t wasmFuncType, stack []uint64) {
	c.wasmRefreshBuffers()
	args := make([]js.Value, len(t.params))
	for i, p := range t.params {
		v, err := c.wasmRaw(s, p, stack[i])
		if err != nil {
			c.wasm.throw = c.wasmJSError(err)
			panic(wasmThrown{})
		}
		args[i] = v
	}
	tramp, _ := assertFunction(jsGet(c.native, "wasmImportCall"))
	res, err := tramp(js.Undefined, fn, js.Str(string(t.params)), js.Str(string(t.results)), newArray(c.realm, args).Value())
	if err != nil {
		c.wasm.throw = err
		panic(wasmThrown{})
	}
	o, _ := asObj(res)
	for i, r := range t.results {
		var v js.Value = js.Undefined
		if o != nil {
			v = jsGet(o, strconv.Itoa(i))
		}
		bits, err := c.wasmBits(s, r, v)
		if err != nil {
			c.wasm.throw = c.wasmJSError(err)
			panic(wasmThrown{})
		}
		stack[i] = bits
	}
}

// wasmJSError makes err the exception wasm.js throws for it.
func (c *Context) wasmJSError(err error) error { return js.Throw(c.wasmErrorValue(err)) }

// wasmErrorValue is the realm's error object for err (wasm.js's
// WebAssembly.CompileError, LinkError, RuntimeError, or TypeError ...).
func (c *Context) wasmErrorValue(err error) js.Value {
	var we *wasmError
	if !errors.As(err, &we) {
		we = &wasmError{"RuntimeError", err.Error()}
	}
	mk, ok := assertFunction(jsGet(c.native, "wasmError"))
	if !ok {
		return js.Str(we.msg)
	}
	v, _ := mk(js.Undefined, js.Str(we.kind), js.Str(we.msg))
	return v
}

// ---------------------------------------------------------------------------
// Instances

// wasmImportArg is an import an instance gets: a JavaScript function (a
// Suspending one's) or the handle of a function, memory, table or global.
type wasmImportArg struct {
	fn         js.Value
	suspending bool
	handle     int64
}

// wasmInstantiate instantiates a module with its imports, in import order;
// it returns the instance and its exports' handles, in export order
// (functions, memories, tables, globals; 0 for a tag).
func (c *Context) wasmInstantiate(s *wasmStore, m *wasmModule, imports []wasmImportArg) (api.Module, []int64, error) {
	ctx := context.Background()
	info := m.info
	var made []api.Module // modules made for the imports
	fail := func(err error) (api.Module, []int64, error) {
		for _, mm := range made {
			mm.Close(ctx)
		}
		return nil, nil, err
	}
	link := func(i int, msg string) error {
		im := info.imports[i]
		return &wasmError{"LinkError", fmt.Sprintf("Import #%d \"%s\" \"%s\": %s", i, im.module, im.name, msg)}
	}
	// group the imports by module name
	type group struct {
		host  wazero.HostModuleBuilder
		hostN string
		items []wasmProxyItem
		nHost int
	}
	groups := map[string]*group{}
	var order []string
	for i, im := range info.imports {
		g := groups[im.module]
		if g == nil {
			g = &group{}
			groups[im.module] = g
			order = append(order, im.module)
		}
		arg := imports[i]
		item := wasmProxyItem{name: im.name, kind: im.kind, tt: im.table, ml: im.mem, gt: im.global}
		switch im.kind {
		case wasmKindFunc:
			ft, _ := info.typeAt(im.typeIdx)
			item.ft = ft
			var host func(ctx context.Context, mod api.Module, stack []uint64)
			if arg.handle != 0 {
				f, _ := s.get(arg.handle).(*wasmFunc)
				if f == nil {
					return fail(link(i, "function import requires a callable"))
				}
				if f.typ.key() != ft.key() {
					return fail(link(i, "imported function does not match the expected type"))
				}
				if f.owner != nil {
					item.module, item.field = f.owner.Name(), f.name
					break
				}
				// a function reached through a table: forward calls to it
				fn := f.fn
				host = func(ctx context.Context, mod api.Module, stack []uint64) {
					res, err := fn.Call(ctx, stack[:len(ft.params)]...)
					if err != nil {
						if c.wasm.throw == nil {
							c.wasm.throw = c.wasmJSError(c.wasmCallErr(err))
						}
						panic(wasmThrown{})
					}
					copy(stack, res)
				}
			} else {
				host = c.wasmImport(s, arg.fn, ft, arg.suspending)
			}
			if g.host == nil {
				g.hostN = s.name("h")
				g.host = s.rt.NewHostModuleBuilder(g.hostN)
			}
			field := "f" + strconv.Itoa(g.nHost)
			g.nHost++
			g.host.NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(host), ft.params, ft.results).Export(field)
			item.module, item.field = g.hostN, field
		case wasmKindMemory:
			mm, _ := s.get(arg.handle).(*wasmMem)
			if mm == nil {
				return fail(link(i, "memory import must be a WebAssembly.Memory object"))
			}
			if mm.shared != im.mem.shared {
				return fail(link(i, "mismatch in shared state of memory declaration and import"))
			}
			if pages := uint64(mm.mem.Size() / 65536); pages < im.mem.min {
				return fail(link(i, fmt.Sprintf("memory import has %d pages which is smaller than the declared initial of %d", pages, im.mem.min)))
			}
			item.module, item.field = mm.owner.Name(), mm.name
		case wasmKindTable:
			tt, _ := s.get(arg.handle).(*wasmTable)
			if tt == nil {
				return fail(link(i, "table import requires a WebAssembly.Table"))
			}
			if tt.typ.elem != im.table.elem {
				return fail(link(i, "imported table does not match the expected type"))
			}
			item.module, item.field = tt.owner.Name(), tt.name
		case wasmKindGlobal:
			gg, _ := s.get(arg.handle).(*wasmGlobal)
			if gg == nil {
				return fail(link(i, "global import must be a number, valid Wasm reference, or WebAssembly.Global object"))
			}
			if gg.typ.mutable != im.global.mutable {
				return fail(link(i, "imported global does not match the expected mutability"))
			}
			if gg.typ.val != im.global.val {
				return fail(link(i, "imported global does not match the expected type"))
			}
			item.module, item.field = gg.owner.Name(), gg.name
		default:
			return fail(link(i, "tag import requires a WebAssembly.Tag"))
		}
		g.items = append(g.items, item)
	}
	resolved := map[string]api.Module{}
	for _, name := range order {
		g := groups[name]
		var hostMod api.Module
		if g.host != nil {
			hm, err := g.host.Instantiate(ctx)
			if err != nil {
				return fail(&wasmError{"LinkError", err.Error()})
			}
			made = append(made, hm)
			hostMod = hm
		}
		_ = hostMod
		// an import of one (module, name) twice links both to one export
		seen := map[string]bool{}
		var items []wasmProxyItem
		for _, it := range g.items {
			if !seen[it.name] {
				seen[it.name] = true
				items = append(items, it)
			}
		}
		pm, err := s.instantiate(ctx, "p", wasmProxyModule(items))
		if err != nil {
			return fail(&wasmError{"LinkError", wasmCompileMessage(err)})
		}
		made = append(made, pm)
		resolved[name] = pm
	}
	rctx := experimental.WithImportResolver(ctx, func(name string) api.Module { return resolved[name] })
	inst, err := s.rt.InstantiateModule(rctx, m.compiled, wazero.NewModuleConfig().WithName(s.name("u")).WithStartFunctions())
	if err != nil {
		if c.wasm.throw != nil || strings.Contains(err.Error(), "wasm error: ") {
			_, _, e := fail(c.wasmCallErr(err))
			return nil, nil, e
		}
		return fail(&wasmError{"LinkError", wasmCompileMessage(err)})
	}
	c.wasmRefreshBuffers()
	c.wasm.modules = append(c.wasm.modules, made...)
	c.wasm.modules = append(c.wasm.modules, inst)

	// the exports' handles
	impHandle := map[[2]int]int64{} // (kind, index) of an import -> its handle
	count := map[byte]int{}
	for i, im := range info.imports {
		impHandle[[2]int{int(im.kind), count[im.kind]}] = imports[i].handle
		count[im.kind]++
	}
	out := make([]int64, len(info.exports))
	for i, ex := range info.exports {
		switch ex.kind {
		case wasmKindFunc:
			// an imported wasm function is the same function
			if int(ex.index) < count[wasmKindFunc] {
				if h := impHandle[[2]int{wasmKindFunc, int(ex.index)}]; h != 0 {
					out[i] = h
					break
				}
			}
			out[i] = s.exportHandle(inst, ex.name, ex.index, inst.ExportedFunction(ex.name))
		case wasmKindMemory:
			mem := inst.ExportedMemory(ex.name)
			shared := false
			if int(ex.index) < count[wasmKindMemory] {
				if mm, ok := s.get(impHandle[[2]int{wasmKindMemory, int(ex.index)}]).(*wasmMem); ok {
					shared = mm.shared
				}
			} else if j := int(ex.index) - count[wasmKindMemory]; j < len(info.mems) {
				shared = info.mems[j].shared
			}
			out[i] = s.memHandle(mem, inst, ex.name, shared)
		case wasmKindTable:
			if h := impHandle[[2]int{wasmKindTable, int(ex.index)}]; h != 0 && int(ex.index) < count[wasmKindTable] {
				out[i] = h
				break
			}
			j := int(ex.index) - count[wasmKindTable]
			if j >= 0 && j < len(info.tables) {
				out[i] = s.add(&wasmTable{owner: inst, name: ex.name, typ: info.tables[j]})
			}
		case wasmKindGlobal:
			if h := impHandle[[2]int{wasmKindGlobal, int(ex.index)}]; h != 0 && int(ex.index) < count[wasmKindGlobal] {
				out[i] = h
				break
			}
			j := int(ex.index) - count[wasmKindGlobal]
			if j >= 0 && j < len(info.globals) {
				out[i] = s.add(&wasmGlobal{owner: inst, name: ex.name, typ: info.globals[j], g: inst.ExportedGlobal(ex.name)})
			}
		}
	}
	return inst, out, nil
}

// ---------------------------------------------------------------------------
// Memories

// wasmBuffer is a Memory's buffer in a realm, valid while the memory keeps
// its size.
type wasmBuffer struct {
	c    *Context
	h    int64
	mem  *wasmMem
	ab   *js.Object
	size uint32
}

// wasmMemoryBuffer is the realm's buffer of a memory: an ArrayBuffer over
// the memory's bytes (a SharedArrayBuffer for a shared memory).
func (c *Context) wasmMemoryBuffer(h int64, m *wasmMem) *js.Object {
	p := c.page
	size := m.mem.Size()
	for _, b := range p.wasmBuffers {
		if b.c == c && b.h == h && b.size == size && !b.ab.IsDetached() {
			return b.ab
		}
	}
	c.wasmRefreshBuffers()
	data, _ := m.mem.Read(0, size)
	var ab *js.Object
	if m.shared {
		ab = c.realm.NewSharedArrayBuffer(data[:size:size])
	} else {
		ab = c.realm.NewArrayBuffer(data[:size:size])
	}
	p.wasmBuffers = append(p.wasmBuffers, &wasmBuffer{c: c, h: h, mem: m, ab: ab, size: size})
	return ab
}

// wasmRefreshBuffers detaches the buffers of memories that grew (their
// bytes may have moved): the next read of buffer makes a new one.
func (c *Context) wasmRefreshBuffers() {
	p := c.page
	if p == nil || len(p.wasmBuffers) == 0 {
		return
	}
	kept := p.wasmBuffers[:0]
	for _, b := range p.wasmBuffers {
		if b.c.disposed || b.ab.IsDetached() {
			continue
		}
		if b.mem.mem.Size() != b.size {
			if !b.mem.shared {
				_ = b.ab.Detach()
			}
			continue
		}
		kept = append(kept, b)
	}
	p.wasmBuffers = kept
}

// wasmDispose closes the modules c instantiated and made (a shared memory,
// which another agent may use, stays).
func (c *Context) wasmDispose() {
	ctx := context.Background()
	for _, m := range c.wasm.modules {
		m.Close(ctx)
	}
	c.wasm.modules = nil
}

// ---------------------------------------------------------------------------
// JavaScript Promise Integration
//
// A promising export runs on its own goroutine, its stack: the loop waits
// for it and runs the JavaScript it calls (imports), until it finishes or
// a Suspending import returns a promise. Then the call suspends: the loop
// goes on, and the promise's settling resumes the wasm stack. A Suspending
// import called with JavaScript frames between it and the promising export
// (or outside one) cannot suspend: SuspendError.

type jspiKey struct{}

const (
	jspiCall    = iota // run do on the loop
	jspiSuspend        // call a Suspending import
	jspiDone           // the export returned
)

type jspiReq struct {
	kind  int
	do    func()
	fn    js.Value
	t     wasmFuncType
	stack []uint64
	res   []uint64
	err   error
}

type jspiRun struct {
	c       *Context
	s       *wasmStore
	results []byte
	req     chan jspiReq
	resp    chan bool // true: the call threw (c.wasm.throw)
	resolve func(js.Value)
	reject  func(js.Value)
}

func jspiOf(ctx context.Context) *jspiRun {
	r, _ := ctx.Value(jspiKey{}).(*jspiRun)
	return r
}

// wasmImport is the host function of a JavaScript import: on the
// promising goroutine, its call goes to the loop.
func (c *Context) wasmImport(s *wasmStore, fn js.Value, t wasmFuncType, suspending bool) api.GoModuleFunc {
	return func(ctx context.Context, mod api.Module, stack []uint64) {
		run := jspiOf(ctx)
		switch {
		case run != nil && suspending:
			run.req <- jspiReq{kind: jspiSuspend, fn: fn, t: t, stack: stack}
		case run != nil:
			run.req <- jspiReq{kind: jspiCall, do: func() { c.wasmHostCall(s, fn, t, stack) }}
		case suspending:
			c.wasmSuspendingCall(s, fn, t, stack, nil)
			return
		default:
			c.wasmHostCall(s, fn, t, stack)
			return
		}
		if <-run.resp {
			panic(wasmThrown{})
		}
	}
}

// wasmCatch runs do, which unwinds with wasmThrown when it throws.
func wasmCatch(do func()) (thrown bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(wasmThrown); !ok {
				panic(r)
			}
			thrown = true
		}
	}()
	do()
	return false
}

// wasmSuspendingCall calls a Suspending import: its results, or, if it
// returns a promise, run's suspension until the promise settles (with no
// run, a SuspendError).
func (c *Context) wasmSuspendingCall(s *wasmStore, fn js.Value, t wasmFuncType, stack []uint64, run *jspiRun) (suspended bool) {
	args := make([]js.Value, len(t.params))
	for i, p := range t.params {
		v, err := c.wasmRaw(s, p, stack[i])
		if err != nil {
			c.wasm.throw = c.wasmJSError(err)
			panic(wasmThrown{})
		}
		args[i] = v
	}
	helper, _ := assertFunction(jsGet(c.native, "wasmSuspendingCall"))
	out, err := helper(js.Undefined, fn, js.Str(string(t.params)), js.Str(string(t.results)), newArray(c.realm, args).Value())
	if err != nil {
		c.wasm.throw = err
		panic(wasmThrown{})
	}
	o, _ := asObj(out)
	if p := jsGet(o, "promise"); !p.IsUndefined() {
		if run == nil {
			c.wasm.throw = c.wasmJSError(&wasmError{"SuspendError", "trying to suspend JS frames"})
			panic(wasmThrown{})
		}
		then, _ := assertFunction(jsGet(p.Object(), "then"))
		onValue := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
			run.resp <- wasmCatch(func() { c.wasmSetResults(s, t, stack, call.Arg(0)) })
			run.serve()
			return js.Undefined, nil
		})
		onError := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
			c.wasm.throw = js.Throw(call.Arg(0))
			run.resp <- true
			run.serve()
			return js.Undefined, nil
		})
		_, _ = then(p, onValue, onError)
		return true
	}
	c.wasmSetResults(s, t, stack, jsGet(o, "raw"))
	return false
}

// wasmSetResults writes an import's raw results to the stack.
func (c *Context) wasmSetResults(s *wasmStore, t wasmFuncType, stack []uint64, raw js.Value) {
	o, _ := asObj(raw)
	for i, r := range t.results {
		var v js.Value = js.Undefined
		if o != nil {
			v = jsGet(o, strconv.Itoa(i))
		}
		bits, err := c.wasmBits(s, r, v)
		if err != nil {
			c.wasm.throw = c.wasmJSError(err)
			panic(wasmThrown{})
		}
		stack[i] = bits
	}
}

// serve runs the promising goroutine's requests on the loop until it
// suspends or returns.
func (run *jspiRun) serve() {
	c, s := run.c, run.s
	for {
		r := <-run.req
		c.wasmRefreshBuffers()
		switch r.kind {
		case jspiCall:
			run.resp <- wasmCatch(r.do)
		case jspiSuspend:
			var suspended bool
			thrown := wasmCatch(func() { suspended = c.wasmSuspendingCall(s, r.fn, r.t, r.stack, run) })
			if suspended {
				return // the promise's settling resumes it
			}
			run.resp <- thrown
		case jspiDone:
			if r.err != nil {
				err := c.wasmCallErr(r.err)
				var we *wasmError
				if errors.As(err, &we) {
					run.reject(c.wasmErrorValue(err))
				} else {
					run.reject(jsErrorValue(c.realm, err))
				}
				return
			}
			out := make([]js.Value, len(run.results))
			for i, t := range run.results {
				v, err := c.wasmRaw(s, t, r.res[i])
				if err != nil {
					run.reject(c.wasmErrorValue(err))
					return
				}
				out[i] = v
			}
			run.resolve(newArray(c.realm, out).Value())
			return
		}
	}
}

// wasmCallPromising starts a promising call of f: a promise of its raw
// results.
func (c *Context) wasmCallPromising(s *wasmStore, f *wasmFunc, args []js.Value) (js.Value, error) {
	if f.owner == nil {
		return js.Undefined, &wasmError{"TypeError", "WebAssembly.promising(): Argument 0 must be a WebAssembly exported function"}
	}
	params := make([]uint64, len(f.typ.params))
	for i, t := range f.typ.params {
		var a js.Value = js.Undefined
		if i < len(args) {
			a = args[i]
		}
		b, err := c.wasmBits(s, t, a)
		if err != nil {
			return js.Undefined, err
		}
		params[i] = b
	}
	fn := f.owner.ExportedFunction(f.name) // its own, for the goroutine
	p, resolve, reject := c.realm.NewPromise()
	run := &jspiRun{c: c, s: s, results: f.typ.results, req: make(chan jspiReq), resp: make(chan bool), resolve: resolve, reject: reject}
	ctx := context.WithValue(context.Background(), jspiKey{}, run)
	go func() {
		res, err := fn.Call(ctx, params...)
		run.req <- jspiReq{kind: jspiDone, res: res, err: err}
	}()
	run.serve()
	return p.Value(), nil
}

// jsErrorValue is the value a JavaScript exception threw.
func jsErrorValue(re *js.Realm, err error) js.Value {
	var ex *js.Exception
	if errors.As(err, &ex) {
		return ex.Value()
	}
	if tv, ok := err.(interface{ JSValue(*js.Realm) js.Value }); ok {
		return tv.JSValue(re)
	}
	return js.Str(err.Error())
}
