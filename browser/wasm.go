package browser

import (
	"errors"
	"math"
	"strconv"
	"sync"

	"scout/js"
	"scout/wasm"
)

// WebAssembly. scout/wasm compiles and runs the modules; wasm.js has the
// JavaScript API. Values cross between them as plain values ("raw"): i32,
// f32 and f64 as numbers, i64 as decimal strings, externrefs and funcrefs
// as handles (0: null).
//
// The browser's pages and workers share one store of handles (wasmStore):
// a module compiled in a page can be instantiated in a worker it was sent
// to, and a shared memory is the same in both. A handle stands for one
// object of scout/wasm, and an object has one handle, so that the
// JavaScript wrappers of a function, memory, table, global or tag keep
// their identity.

type wasmStore struct {
	mu    sync.Mutex
	seq   int64
	objs  map[int64]any // *wasm.Module, *wasm.Func, *wasm.Memory, *wasm.Table, *wasm.Global, *wasm.Tag
	ids   map[any]int64
	names map[*wasm.Func]int // host functions: the index they were first exported under
	jsTag *wasm.Tag          // WebAssembly.JSTag
}

// wasmRealm is a realm's WebAssembly state.
type wasmRealm struct {
	thread    *wasm.Thread     // runs the realm's calls into code
	instances []*wasm.Instance // closed with the realm
	handles   []int64          // the handles of what the realm made, dropped with it
}

// wasmError is a failure that wasm.js throws as the realm's error of that
// kind: CompileError, LinkError, RuntimeError, TypeError or RangeError.
type wasmError struct{ kind, msg string }

func (e *wasmError) Error() string { return e.kind + ": " + e.msg }

func (b *Browser) wasmStore() *wasmStore {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wasm == nil {
		b.wasm = &wasmStore{objs: map[int64]any{}, ids: map[any]int64{}, names: map[*wasm.Func]int{},
			jsTag: wasm.NewTag([]wasm.ValType{wasm.ExternRef})}
	}
	return b.wasm
}

// handle is o's handle, made if it has none.
func (s *wasmStore) handle(o any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.ids[o]; ok {
		return h
	}
	s.seq++
	s.objs[s.seq] = o
	s.ids[o] = s.seq
	return s.seq
}

func (s *wasmStore) get(h int64) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objs[h]
}

func (s *wasmStore) drop(hs []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hs {
		if o, ok := s.objs[h]; ok {
			delete(s.ids, o)
			delete(s.objs, h)
			if f, ok := o.(*wasm.Func); ok {
				delete(s.names, f)
			}
		}
	}
}

// wasmOwn gives the realm a handle of o: one it drops when it goes.
func (c *Context) wasmOwn(s *wasmStore, o any) int64 {
	s.mu.Lock()
	_, had := s.ids[o]
	s.mu.Unlock()
	h := s.handle(o)
	if !had {
		c.wasm.handles = append(c.wasm.handles, h)
	}
	return h
}

// funcName is the name of a function's JavaScript function: its index in
// the module that exported it.
func (s *wasmStore) funcName(f *wasm.Func) int {
	if i := f.Index(); i >= 0 {
		return i
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names[f]
}

// compile validates and compiles a module.
func (s *wasmStore) compile(bin []byte) (int64, error) {
	m, err := wasm.Compile(bin)
	if err != nil {
		return 0, &wasmError{"CompileError", err.Error()}
	}
	return s.handle(m), nil
}

// thread is the thread that runs the realm's calls.
func (c *Context) wasmThread() *wasm.Thread {
	if c.wasm.thread == nil {
		t := wasm.NewThread()
		t.Data = c
		rt := c.rt
		t.Interrupt = func() error { return rt.CheckInterrupt() }
		c.wasm.thread = t
	}
	return c.wasm.thread
}

// ---------------------------------------------------------------------------
// Values

func wasmBitsOfF32(f float64) uint64 { return uint64(math.Float32bits(float32(f))) }

var errIncompatible = &wasmError{"TypeError", "type incompatibility when transforming from/to JS"}

// wasmBits converts a raw value to the runtime's bits for type t.
func (c *Context) wasmBits(s *wasmStore, t wasm.ValType, v js.Value) (uint64, error) {
	switch t {
	case wasm.I32:
		return uint64(uint32(int32(toNum(v)))), nil
	case wasm.I64:
		n, err := strconv.ParseInt(toStr(v), 10, 64)
		if err != nil {
			return 0, &wasmError{"TypeError", "invalid i64"}
		}
		return uint64(n), nil
	case wasm.F32:
		return wasmBitsOfF32(toNum(v)), nil
	case wasm.F64:
		return math.Float64bits(toNum(v)), nil
	case wasm.ExternRef:
		return uint64(toNum(v)), nil
	case wasm.FuncRef:
		h := int64(toNum(v))
		if h == 0 {
			return 0, nil
		}
		f, ok := s.get(h).(*wasm.Func)
		if !ok {
			return 0, errIncompatible
		}
		return f.Ref(), nil
	}
	return 0, errIncompatible
}

// wasmRaw converts bits of type t to a raw value.
func (c *Context) wasmRaw(s *wasmStore, t wasm.ValType, bits uint64) (js.Value, error) {
	switch t {
	case wasm.I32:
		return js.Number(float64(int32(uint32(bits)))), nil
	case wasm.I64:
		return js.Str(strconv.FormatInt(int64(bits), 10)), nil
	case wasm.F32:
		return js.Number(float64(math.Float32frombits(uint32(bits)))), nil
	case wasm.F64:
		return js.Number(math.Float64frombits(bits)), nil
	case wasm.ExternRef:
		return js.Number(float64(bits)), nil
	case wasm.FuncRef:
		f := wasm.FuncOf(bits)
		if f == nil {
			return js.Number(0), nil
		}
		return js.Number(float64(c.wasmOwn(s, f))), nil
	}
	return js.Undefined, errIncompatible
}

// wasmArgs converts raw arguments to bits.
func (c *Context) wasmArgs(s *wasmStore, types []wasm.ValType, args []js.Value) ([]uint64, error) {
	out := make([]uint64, 0, len(types))
	for i, t := range types {
		var a js.Value = js.Undefined
		if i < len(args) {
			a = args[i]
		}
		b, err := c.wasmBits(s, t, a)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// wasmResults converts results to raw values.
func (c *Context) wasmResults(s *wasmStore, types []wasm.ValType, bits []uint64) ([]js.Value, error) {
	out := make([]js.Value, len(types))
	for i, t := range types {
		v, err := c.wasmRaw(s, t, bits[i])
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// wasmSetRaw writes an array of raw values, of types, to stack.
func (c *Context) wasmSetRaw(s *wasmStore, types []wasm.ValType, stack []uint64, raw js.Value) error {
	o, _ := asObj(raw)
	for i, t := range types {
		var v js.Value = js.Undefined
		if o != nil {
			v = jsGet(o, strconv.Itoa(i))
		}
		bits, err := c.wasmBits(s, t, v)
		if err != nil {
			return err
		}
		stack[i] = bits
	}
	return nil
}

func typeString(ts []wasm.ValType) string {
	b := make([]byte, len(ts))
	for i, t := range ts {
		b[i] = byte(t)
	}
	return string(b)
}

func typesOf(s string) []wasm.ValType {
	ts := make([]wasm.ValType, len(s))
	for i := range len(s) {
		ts[i] = wasm.ValType(s[i])
	}
	return ts
}

// ---------------------------------------------------------------------------
// Errors and exceptions

// wasmJSErr turns what code failed with into what the native throws: a
// WebAssembly exception as its JavaScript value, a trap as a RuntimeError
// (stack exhaustion as a RangeError), a wasmError as the realm's error of
// its kind. A JavaScript exception or an interrupt that went through the
// code goes on as it is.
func (c *Context) wasmJSErr(err error) error {
	var exc *wasm.Exception
	if errors.As(err, &exc) {
		return c.wasmThrowException(exc)
	}
	var tr *wasm.Trap
	if errors.As(err, &tr) {
		return js.Throw(c.wasmErrorValue(wasmTrapError(tr)))
	}
	var we *wasmError
	if errors.As(err, &we) {
		return js.Throw(c.wasmErrorValue(we))
	}
	return err
}

func wasmTrapError(tr *wasm.Trap) *wasmError {
	if tr.Code == wasm.TrapStackExhausted {
		return &wasmError{"RangeError", "Maximum call stack size exceeded"}
	}
	return &wasmError{"RuntimeError", tr.Error()}
}

// wasmErrorValue is the realm's error object for err (wasm.js's
// WebAssembly.CompileError, LinkError, RuntimeError, or TypeError ...).
func (c *Context) wasmErrorValue(err error) js.Value {
	var we *wasmError
	if !errors.As(err, &we) {
		var tr *wasm.Trap
		if errors.As(err, &tr) {
			we = wasmTrapError(tr)
		} else {
			we = &wasmError{"RuntimeError", err.Error()}
		}
	}
	mk, ok := assertFunction(jsGet(c.native, "wasmError"))
	if !ok {
		return js.Str(we.msg)
	}
	v, _ := mk(js.Undefined, js.Str(we.kind), js.Str(we.msg))
	return v
}

// wasmJSError makes err the exception wasm.js throws for it.
func (c *Context) wasmJSError(err error) error { return js.Throw(c.wasmErrorValue(err)) }

// wasmThrowException is the JavaScript exception of a WebAssembly
// exception: the value that was thrown into the code, the externref of
// JSTag's, or a WebAssembly.Exception.
func (c *Context) wasmThrowException(exc *wasm.Exception) error {
	switch d := exc.Data.(type) {
	case error:
		return d
	case js.Value:
		return js.Throw(d)
	}
	s := c.page.b.wasmStore()
	if exc.Tag == s.jsTag {
		v, _ := c.wasmExtern(exc.Payload[0])
		return js.Throw(v)
	}
	params := exc.Tag.Params()
	raw, err := c.wasmResults(s, params, exc.Payload)
	if err != nil {
		return c.wasmJSError(err)
	}
	mk, _ := assertFunction(jsGet(c.native, "wasmExceptionNew"))
	v, err := mk(js.Undefined, js.Number(float64(c.wasmOwn(s, exc.Tag))), newArray(c.realm, raw).Value())
	if err != nil {
		return err
	}
	exc.Data = v
	return js.Throw(v)
}

func (c *Context) wasmExtern(h uint64) (js.Value, bool) {
	v, ok := c.page.wasmExterns[h]
	if !ok {
		return js.Null, false
	}
	return v, true
}

// wasmFromJS turns what a JavaScript import threw into what the code gets:
// a WebAssembly exception, which it may catch: a WebAssembly.Exception's
// own, or one of JSTag with the value. A trap of other code, an interrupt
// or a Go error goes through the code uncaught.
func (c *Context) wasmFromJS(err error) error {
	var v js.Value
	var ex *js.Exception
	if errors.As(err, &ex) {
		v = ex.Value()
	} else if tv, ok := err.(interface{ JSValue(*js.Realm) js.Value }); ok {
		v = tv.JSValue(c.realm)
	} else {
		return err
	}
	s := c.page.b.wasmStore()
	info, _ := assertFunction(jsGet(c.native, "wasmExceptionInfo"))
	r, ierr := info(js.Undefined, v)
	if ierr != nil {
		return err
	}
	if r.IsNull() || r.IsUndefined() {
		externOf, _ := assertFunction(jsGet(c.native, "wasmExternOf"))
		ext, eerr := externOf(js.Undefined, v)
		if eerr != nil {
			return err
		}
		return &wasm.Exception{Tag: s.jsTag, Payload: []uint64{uint64(toNum(ext))}, Data: err}
	}
	o, ok := asObj(r)
	if !ok {
		return err // a trap's RuntimeError
	}
	tag, _ := s.get(int64(toNum(jsGet(o, "0")))).(*wasm.Tag)
	if tag == nil {
		return err
	}
	params := tag.Params()
	payload := make([]uint64, 0, len(params))
	raw, _ := asObj(jsGet(o, "1"))
	for i, p := range params {
		var x js.Value = js.Undefined
		if raw != nil {
			x = jsGet(raw, strconv.Itoa(i))
		}
		bits, berr := c.wasmBits(s, p, x)
		if berr != nil {
			return err
		}
		payload = append(payload, bits)
		if p == wasm.V128 {
			payload = append(payload, 0)
		}
	}
	return &wasm.Exception{Tag: tag, Payload: payload, Data: err}
}

// ---------------------------------------------------------------------------
// Calls

// wasmCall calls a function with raw arguments and returns its raw
// results.
func (c *Context) wasmCall(s *wasmStore, f *wasm.Func, args []js.Value) ([]js.Value, error) {
	ft := f.Type()
	params, err := c.wasmArgs(s, ft.Params, args)
	if err != nil {
		return nil, err
	}
	res, err := c.wasmThread().Call(f, params...)
	c.wasmRefreshBuffers()
	if err != nil {
		return nil, c.wasmJSErr(err)
	}
	return c.wasmResults(s, ft.Results, res)
}

// wasmHostFunc is the function of a JavaScript import: wasm.js's
// wasmImportCall converts the arguments, calls it and converts its result.
func (c *Context) wasmHostFunc(s *wasmStore, fn js.Value, ft *wasm.FuncType, suspending bool) wasm.HostFunc {
	params, results := js.Str(typeString(ft.Params)), js.Str(typeString(ft.Results))
	return func(t *wasm.Thread, stack []uint64) error {
		c.wasmRefreshBuffers()
		args, err := c.wasmResults(s, ft.Params, stack)
		if err != nil {
			return c.wasmFromJS(c.wasmJSError(err))
		}
		if suspending {
			return c.wasmSuspendingCall(s, t, fn, ft, stack, args)
		}
		tramp, _ := assertFunction(jsGet(c.native, "wasmImportCall"))
		res, err := tramp(js.Undefined, fn, params, results, newArray(c.realm, args).Value())
		if err != nil {
			return c.wasmFromJS(err)
		}
		if err := c.wasmSetRaw(s, ft.Results, stack, res); err != nil {
			return c.wasmFromJS(c.wasmJSError(err))
		}
		return nil
	}
}

// ---------------------------------------------------------------------------
// Instances

// wasmImportArg is an import an instance gets: a JavaScript function (a
// Suspending one's) or the handle of a function, memory, table, global or
// tag.
type wasmImportArg struct {
	fn         js.Value
	suspending bool
	handle     int64
}

// wasmInstantiate instantiates a module with its imports, in import order;
// it returns the exports' handles, in export order.
func (c *Context) wasmInstantiate(s *wasmStore, m *wasm.Module, args []wasmImportArg) ([]int64, error) {
	imports := make([]wasm.Extern, len(m.Imports))
	link := func(i int, msg string) error {
		im := m.Imports[i]
		return &wasmError{"LinkError", "Import #" + strconv.Itoa(i) + " \"" + im.Module + "\" \"" + im.Name + "\": " + msg}
	}
	for i, im := range m.Imports {
		arg := args[i]
		switch im.Kind {
		case wasm.KindFunc:
			if arg.handle == 0 {
				imports[i] = wasm.NewHostFunc(im.Func, c.wasmHostFunc(s, arg.fn, &im.Func, arg.suspending))
				continue
			}
			f, _ := s.get(arg.handle).(*wasm.Func)
			if f == nil {
				return nil, link(i, "function import requires a callable")
			}
			imports[i] = f
		case wasm.KindMemory:
			mem, _ := s.get(arg.handle).(*wasm.Memory)
			if mem == nil {
				return nil, link(i, "memory import must be a WebAssembly.Memory object")
			}
			imports[i] = mem
		case wasm.KindTable:
			tb, _ := s.get(arg.handle).(*wasm.Table)
			if tb == nil {
				return nil, link(i, "table import requires a WebAssembly.Table")
			}
			imports[i] = tb
		case wasm.KindGlobal:
			g, _ := s.get(arg.handle).(*wasm.Global)
			if g == nil {
				return nil, link(i, "global import must be a number, valid Wasm reference, or WebAssembly.Global object")
			}
			imports[i] = g
		case wasm.KindTag:
			tg, _ := s.get(arg.handle).(*wasm.Tag)
			if tg == nil {
				return nil, link(i, "tag import requires a WebAssembly.Tag")
			}
			imports[i] = tg
		}
	}
	inst, err := m.Instantiate(imports, c.wasmThread())
	c.wasmRefreshBuffers()
	if err != nil {
		var le *wasm.LinkError
		if errors.As(err, &le) {
			if le.Index >= 0 {
				return nil, link(le.Index, le.Msg)
			}
			return nil, &wasmError{"LinkError", le.Msg}
		}
		return nil, err
	}
	c.wasm.instances = append(c.wasm.instances, inst)
	out := make([]int64, len(m.Exports))
	for i, ex := range inst.Exports() {
		if f, ok := ex.(*wasm.Func); ok && f.Index() < 0 {
			s.mu.Lock()
			if _, named := s.names[f]; !named {
				s.names[f] = int(m.Exports[i].Index)
			}
			s.mu.Unlock()
		}
		if mem, ok := ex.(*wasm.Memory); ok && mem.Shared() {
			out[i] = s.handle(mem) // other agents may use it
			continue
		}
		out[i] = c.wasmOwn(s, ex)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Memories

// wasmBuffer is a Memory's buffer in a realm, valid while the memory keeps
// its size.
type wasmBuffer struct {
	c    *Context
	mem  *wasm.Memory
	ab   *js.Object
	size int
}

// wasmMemoryBuffer is the realm's buffer of a memory: an ArrayBuffer over
// the memory's bytes (a SharedArrayBuffer for a shared memory).
func (c *Context) wasmMemoryBuffer(m *wasm.Memory) *js.Object {
	p := c.page
	data := m.Bytes()
	for _, b := range p.wasmBuffers {
		if b.c == c && b.mem == m && b.size == len(data) && !b.ab.IsDetached() {
			return b.ab
		}
	}
	c.wasmRefreshBuffers()
	var ab *js.Object
	if m.Shared() {
		ab = c.realm.NewSharedArrayBuffer(data[:len(data):len(data)])
	} else {
		ab = c.realm.NewArrayBuffer(data[:len(data):len(data)])
	}
	p.wasmBuffers = append(p.wasmBuffers, &wasmBuffer{c: c, mem: m, ab: ab, size: len(data)})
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
		if len(b.mem.Bytes()) != b.size {
			if !b.mem.Shared() {
				_ = b.ab.Detach()
			}
			continue
		}
		kept = append(kept, b)
	}
	p.wasmBuffers = kept
}

// wasmDispose lets go of what the realm instantiated and made (a module
// or a shared memory, which another agent may use, stays).
func (c *Context) wasmDispose() {
	for _, in := range c.wasm.instances {
		in.Close()
	}
	c.wasm.instances = nil
	c.page.b.wasmStore().drop(c.wasm.handles)
	c.wasm.handles = nil
}

// ---------------------------------------------------------------------------
// JavaScript Promise Integration
//
// A promising export runs on a thread of its own. When a Suspending import
// returns a promise, the thread suspends: the call returns, the loop goes
// on, and the promise's settling resumes the thread. A Suspending import
// called with JavaScript frames between it and the promising export (or
// outside one) cannot suspend: SuspendError.

type jspiRun struct {
	c       *Context
	s       *wasmStore
	t       *wasm.Thread
	results []wasm.ValType
	resolve func(js.Value)
	reject  func(js.Value)
	pending js.Value // the promise the suspending import returned
}

// wasmSuspendingCall calls a Suspending import: its results, or, if it
// returns a promise, the thread's suspension until the promise settles.
func (c *Context) wasmSuspendingCall(s *wasmStore, t *wasm.Thread, fn js.Value, ft *wasm.FuncType, stack []uint64, args []js.Value) error {
	helper, _ := assertFunction(jsGet(c.native, "wasmSuspendingCall"))
	out, err := helper(js.Undefined, fn, js.Str(typeString(ft.Params)), js.Str(typeString(ft.Results)), newArray(c.realm, args).Value())
	if err != nil {
		return c.wasmFromJS(err)
	}
	o, _ := asObj(out)
	if p := jsGet(o, "promise"); !p.IsUndefined() {
		run, _ := t.Data.(*jspiRun)
		if run == nil || !t.CanSuspend() {
			return c.wasmFromJS(c.wasmJSError(&wasmError{"SuspendError", "trying to suspend JS frames"}))
		}
		run.pending = p
		return wasm.ErrSuspend
	}
	if err := c.wasmSetRaw(s, ft.Results, stack, jsGet(o, "raw")); err != nil {
		return c.wasmFromJS(c.wasmJSError(err))
	}
	return nil
}

// step goes on after the thread returned res, err: it waits for the
// promise of a suspension, or settles the call's promise.
func (run *jspiRun) step(res []uint64, err error) {
	c, s := run.c, run.s
	c.wasmRefreshBuffers()
	if err == wasm.ErrSuspended {
		p := run.pending
		run.pending = js.Undefined
		po, _ := asObj(p)
		then, _ := assertFunction(jsGet(po, "then"))
		onValue := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
			// the raw results of the import (wasm.js resolved them)
			if c.disposed {
				return js.Undefined, nil
			}
			ft := run.pendingTypes()
			bits := make([]uint64, len(ft))
			if err := c.wasmSetRaw(s, ft, bits, call.Arg(0)); err != nil {
				run.step(run.t.Resume(nil, c.wasmFromJS(c.wasmJSError(err))))
				return js.Undefined, nil
			}
			run.step(run.t.Resume(wasmSlots(ft, bits), nil))
			return js.Undefined, nil
		})
		onError := newFn(c.realm, "", func(call *js.Call) (js.Value, error) {
			if c.disposed {
				return js.Undefined, nil
			}
			run.step(run.t.Resume(nil, c.wasmFromJSValue(call.Arg(0))))
			return js.Undefined, nil
		})
		_, _ = then(p, onValue, onError)
		return
	}
	if err != nil {
		jerr := c.wasmJSErr(err)
		run.reject(jsErrorValue(c.realm, jerr))
		return
	}
	out, cerr := c.wasmResults(s, run.results, res)
	if cerr != nil {
		run.reject(c.wasmErrorValue(cerr))
		return
	}
	run.resolve(newArray(c.realm, out).Value())
}

// pendingTypes are the results of the import the thread waits for.
func (run *jspiRun) pendingTypes() []wasm.ValType {
	if run.t.Suspended() {
		return run.t.SuspendedResults()
	}
	return nil
}

// wasmSlots spreads values of types over their slots (a v128 takes two).
func wasmSlots(types []wasm.ValType, vals []uint64) []uint64 {
	out := make([]uint64, 0, len(vals))
	for i, t := range types {
		out = append(out, vals[i])
		if t == wasm.V128 {
			out = append(out, 0)
		}
	}
	return out
}

// wasmFromJSValue is wasmFromJS for a value a promise was rejected with.
func (c *Context) wasmFromJSValue(v js.Value) error { return c.wasmFromJS(js.Throw(v)) }

// wasmCallPromising starts a promising call of f: a promise of its raw
// results.
func (c *Context) wasmCallPromising(s *wasmStore, f *wasm.Func, args []js.Value) (js.Value, error) {
	if f.Instance() == nil {
		return js.Undefined, &wasmError{"TypeError", "WebAssembly.promising(): Argument 0 must be a WebAssembly exported function"}
	}
	ft := f.Type()
	params, err := c.wasmArgs(s, ft.Params, args)
	if err != nil {
		return js.Undefined, err
	}
	p, resolve, reject := c.realm.NewPromise()
	t := wasm.NewThread()
	rt := c.rt
	t.Interrupt = func() error { return rt.CheckInterrupt() }
	run := &jspiRun{c: c, s: s, t: t, results: ft.Results, resolve: resolve, reject: reject}
	t.Data = run
	run.step(t.Start(f, params...))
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
