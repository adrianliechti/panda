package wasm

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"
)

// An Extern is a function, table, memory, global or tag: what an instance
// imports and exports.
type Extern interface {
	Kind() ExternKind
}

// A HostFunc is a function of the embedder. stack holds its arguments
// when it is called, and it leaves its results there: stack has room for
// whichever are more. An i32 or f32 is in the low 32 bits of its word, a
// v128 takes two words, a reference is its handle (Func.Ref, Exception.Ref,
// or the embedder's own for an externref; 0 is null).
//
// The error it returns: an *Exception is thrown in the calling code, which
// may catch it; ErrSuspend suspends the thread (Thread.CanSuspend); any
// other error unwinds the code to the embedder that called it.
type HostFunc func(t *Thread, stack []uint64) error

// ErrSuspend, returned by a HostFunc, suspends a suspendable thread
// (Thread.Start) until it is resumed with the function's results.
var ErrSuspend = errors.New("wasm: suspend")

// ---------------------------------------------------------------------------
// Functions

// A Func is a function of an instance or of the embedder.
type Func struct {
	typ  *FuncType
	tid  uint32
	inst *Instance // nil for a host function
	code *funcCode
	host HostFunc
	ref  atomic.Uint64
	// Compiled code: where the function begins, and its instance's
	// context (native.go); 0 for a function that is interpreted.
	native uintptr
	nctx   uintptr
}

func (*Func) Kind() ExternKind { return KindFunc }

// Type is the function's signature.
func (f *Func) Type() *FuncType { return f.typ }

// Index is the function's index in its module, or -1 for a host function.
func (f *Func) Index() int {
	if f.code == nil {
		return -1
	}
	return int(f.code.index)
}

// Instance is the instance that the function is of (nil for a host
// function).
func (f *Func) Instance() *Instance { return f.inst }

// NewHostFunc makes a function of the embedder.
func NewHostFunc(t FuncType, fn HostFunc) *Func {
	t2 := t
	return &Func{typ: &t2, tid: typeID(t), host: fn}
}

// The references of functions: a function gets a number the first time
// something needs its reference, and keeps it until its instance closes.
var funcRefs struct {
	mu   sync.Mutex
	list atomic.Pointer[[]atomic.Pointer[Func]] // by reference; 0 is null
	free []uint64
}

func init() {
	l := make([]atomic.Pointer[Func], 1, 1024)
	funcRefs.list.Store(&l)
}

// Ref is the function's reference, its funcref value.
func (f *Func) Ref() uint64 {
	if r := f.ref.Load(); r != 0 {
		return r
	}
	funcRefs.mu.Lock()
	defer funcRefs.mu.Unlock()
	if r := f.ref.Load(); r != 0 {
		return r
	}
	l := *funcRefs.list.Load()
	var r uint64
	if n := len(funcRefs.free); n > 0 {
		r = funcRefs.free[n-1]
		funcRefs.free = funcRefs.free[:n-1]
		l[r].Store(f)
	} else {
		r = uint64(len(l))
		if len(l) == cap(l) {
			// a new array: readers of the old one see what it had
			nl := make([]atomic.Pointer[Func], len(l), 2*cap(l))
			for i := range l {
				nl[i].Store(l[i].Load())
			}
			l = nl
		}
		l = l[:r+1]
		l[r].Store(f)
		funcRefs.list.Store(&l)
	}
	f.ref.Store(r)
	return r
}

// FuncOf is the function of a reference (nil for null or a reference that
// is none).
func FuncOf(ref uint64) *Func {
	l := *funcRefs.list.Load()
	if ref < uint64(len(l)) {
		return l[ref].Load()
	}
	return nil
}

func releaseRef(f *Func) {
	r := f.ref.Load()
	if r == 0 {
		return
	}
	funcRefs.mu.Lock()
	defer funcRefs.mu.Unlock()
	l := *funcRefs.list.Load()
	if l[r].CompareAndSwap(f, nil) {
		funcRefs.free = append(funcRefs.free, r)
	}
	f.ref.Store(0)
}

// ---------------------------------------------------------------------------
// Memories

const pageSize = 65536

// A Memory is a linear memory. A shared memory never moves: it takes the
// address space of its maximum at once, and may be used from several
// goroutines.
type Memory struct {
	mu     sync.Mutex
	buf    []byte // not shared: its bytes
	all    []byte // shared: the bytes it may grow to
	size   atomic.Uint64
	limits Limits
	// What compiled code reads of it: the address of its bytes and their
	// length, which another goroutine may change for a shared memory.
	nat [2]uint64
}

func (*Memory) Kind() ExternKind { return KindMemory }

// NewMemory makes a memory of l.Min pages that grows to l.Max.
func NewMemory(l Limits) (*Memory, error) {
	if l.Min > maxPages || l.HasMax && (l.Max > maxPages || l.Max < l.Min) {
		return nil, errors.New("wasm: invalid memory limits")
	}
	if l.Shared && !l.HasMax {
		return nil, errors.New("wasm: shared memory must have a maximum")
	}
	m := &Memory{limits: l}
	size := l.Min * pageSize
	if l.Shared {
		if l.Max*pageSize > uint64(math.MaxInt) {
			return nil, errors.New("wasm: could not allocate memory")
		}
		m.all = make([]byte, l.Max*pageSize)
	} else {
		if size > uint64(math.MaxInt) {
			return nil, errors.New("wasm: could not allocate memory")
		}
		m.buf = make([]byte, size)
	}
	m.size.Store(size)
	m.setNat()
	return m, nil
}

func (m *Memory) setNat() {
	b := m.buf
	if m.all != nil {
		b = m.all
	}
	if cap(b) > 0 {
		m.nat[0] = uint64(uintptr(unsafe.Pointer(&b[:1][0])))
	}
	atomic.StoreUint64(&m.nat[1], m.size.Load())
}

// Type is the memory's limits (Min as declared).
func (m *Memory) Type() Limits { return m.limits }

// Shared reports whether the memory is shared.
func (m *Memory) Shared() bool { return m.limits.Shared }

// Bytes is the memory. Those of a memory that is not shared move when it
// grows.
func (m *Memory) Bytes() []byte {
	if m.all != nil {
		return m.all[:m.size.Load()]
	}
	return m.buf
}

// Pages is the memory's size in pages.
func (m *Memory) Pages() uint64 { return m.size.Load() / pageSize }

// Grow adds delta pages: it returns the size before, or false if the
// memory cannot grow that much.
func (m *Memory) Grow(delta uint64) (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	size := m.size.Load()
	prev := size / pageSize
	max := uint64(maxPages)
	if m.limits.HasMax {
		max = m.limits.Max
	}
	if delta > max || prev+delta > max {
		return prev, false
	}
	if delta == 0 {
		return prev, true
	}
	n := (prev + delta) * pageSize
	if n > uint64(math.MaxInt) {
		return prev, false
	}
	if m.all == nil {
		if n <= uint64(cap(m.buf)) {
			m.buf = m.buf[:n]
		} else {
			c := uint64(cap(m.buf)) * 2
			if c < n {
				c = n
			}
			if c > max*pageSize {
				c = max * pageSize
			}
			if c > uint64(math.MaxInt) {
				c = n
			}
			nb := make([]byte, n, c)
			copy(nb, m.buf)
			m.buf = nb
		}
	}
	m.size.Store(n)
	m.setNat()
	return prev, true
}

// ---------------------------------------------------------------------------
// Tables

// maxTableSize is the most elements a table may have (V8's limit).
const maxTableSize = 10000000

// A Table is a table of references.
type Table struct {
	typ   TableType
	elems []uint64
	// The functions of a table of funcref, element by element, which
	// compiled code calls through (nil for null).
	funcs []*Func
}

func (*Table) Kind() ExternKind { return KindTable }

// NewTable makes a table of t.Min elements init.
func NewTable(t TableType, init uint64) (*Table, error) {
	if t.Min > maxTableSize || t.HasMax && t.Max < t.Min {
		return nil, errors.New("wasm: invalid table limits")
	}
	tb := &Table{typ: t, elems: make([]uint64, t.Min)}
	if t.Elem == FuncRef {
		tb.funcs = make([]*Func, t.Min)
	}
	tb.fill(0, t.Min, init)
	return tb, nil
}

// fill sets elements [i, i+n) to v.
func (t *Table) fill(i, n, v uint64) {
	for j := i; j < i+n; j++ {
		t.elems[j] = v
	}
	if t.funcs != nil {
		f := FuncOf(v)
		for j := i; j < i+n; j++ {
			t.funcs[j] = f
		}
	}
}

// copyFrom copies n elements of src from s on to d on.
func (t *Table) copyFrom(d uint64, src *Table, s, n uint64) {
	copy(t.elems[d:d+n], src.elems[s:s+n])
	if t.funcs != nil {
		copy(t.funcs[d:d+n], src.funcs[s:s+n])
	}
}

// put sets elements from d on to refs.
func (t *Table) put(d uint64, refs []uint64) {
	copy(t.elems[d:], refs)
	if t.funcs != nil {
		for i, r := range refs {
			t.funcs[d+uint64(i)] = FuncOf(r)
		}
	}
}

// Type is the table's type (Min as declared).
func (t *Table) Type() TableType { return t.typ }

// Size is how many elements the table has.
func (t *Table) Size() uint32 { return uint32(len(t.elems)) }

// Get is element i.
func (t *Table) Get(i uint32) (uint64, bool) {
	if uint64(i) >= uint64(len(t.elems)) {
		return 0, false
	}
	return t.elems[i], true
}

// Set sets element i.
func (t *Table) Set(i uint32, v uint64) bool {
	if uint64(i) >= uint64(len(t.elems)) {
		return false
	}
	t.fill(uint64(i), 1, v)
	return true
}

// Grow adds n elements init: it returns the size before, or false if the
// table cannot grow that much.
func (t *Table) Grow(n uint32, init uint64) (uint32, bool) {
	prev := uint64(len(t.elems))
	max := uint64(maxTableSize)
	if t.typ.HasMax && t.typ.Max < max {
		max = t.typ.Max
	}
	if prev+uint64(n) > max {
		return uint32(prev), false
	}
	for range n {
		t.elems = append(t.elems, init)
	}
	if t.funcs != nil {
		f := FuncOf(init)
		for range n {
			t.funcs = append(t.funcs, f)
		}
	}
	return uint32(prev), true
}

// ---------------------------------------------------------------------------
// Globals and tags

// A Global is a global variable.
type Global struct {
	typ     GlobalType
	val, hi uint64
}

func (*Global) Kind() ExternKind { return KindGlobal }

// NewGlobal makes a global of value v.
func NewGlobal(t GlobalType, v uint64) *Global { return &Global{typ: t, val: v} }

// Type is the global's type.
func (g *Global) Type() GlobalType { return g.typ }

// Get is the global's value (a v128's low half).
func (g *Global) Get() uint64 { return g.val }

// Set sets the global's value.
func (g *Global) Set(v uint64) { g.val = v }

// A Tag is the tag of exceptions.
type Tag struct {
	typ FuncType
	tid uint32
}

func (*Tag) Kind() ExternKind { return KindTag }

// NewTag makes a tag of exceptions with these values.
func NewTag(params []ValType) *Tag {
	t := FuncType{Params: append([]ValType{}, params...)}
	return &Tag{typ: t, tid: typeID(t)}
}

// Params are the types of the values of the tag's exceptions.
func (t *Tag) Params() []ValType { return t.typ.Params }

// An Exception is a WebAssembly exception: its tag and its values. Data is
// the embedder's (the JavaScript value it stands for).
type Exception struct {
	Tag     *Tag
	Payload []uint64
	Data    any
	ref     atomic.Uint64
}

func (e *Exception) Error() string { return "wasm: uncaught exception" }

// The references of exceptions (exnref).
var exnRefs struct {
	mu   sync.Mutex
	list []*Exception
}

// Ref is the exception's reference, its exnref value.
func (e *Exception) Ref() uint64 {
	if r := e.ref.Load(); r != 0 {
		return r
	}
	exnRefs.mu.Lock()
	defer exnRefs.mu.Unlock()
	if exnRefs.list == nil {
		exnRefs.list = []*Exception{nil}
	}
	r := uint64(len(exnRefs.list))
	exnRefs.list = append(exnRefs.list, e)
	e.ref.Store(r)
	return r
}

// ExceptionOf is the exception of a reference.
func ExceptionOf(ref uint64) *Exception {
	exnRefs.mu.Lock()
	defer exnRefs.mu.Unlock()
	if ref < uint64(len(exnRefs.list)) {
		return exnRefs.list[ref]
	}
	return nil
}

// ---------------------------------------------------------------------------
// Instances

// An Instance is a module's functions with their state.
type Instance struct {
	Module  *Module
	funcs   []*Func
	tables  []*Table
	mems    []*Memory
	globals []*Global
	tags    []*Tag
	elems   [][]uint64 // passive element segments (nil when dropped)
	datas   [][]byte   // passive data segments (nil when dropped)
	exports []Extern
	mem     *Memory  // memory 0
	ctx     []uint64 // what compiled code reaches of the instance (native.go)
}

// Exports are the instance's exports, in the order of the module's.
func (in *Instance) Exports() []Extern { return in.exports }

// Export is the export of that name, or nil.
func (in *Instance) Export(name string) Extern {
	for i, e := range in.Module.Exports {
		if e.Name == name {
			return in.exports[i]
		}
	}
	return nil
}

// Close lets the references of the instance's functions go to others.
func (in *Instance) Close() {
	for _, f := range in.funcs {
		if f.inst == in {
			releaseRef(f)
		}
	}
}

// linkErr is a LinkError of import i, its message as V8 has it.
func linkErr(i int, _ *Import, format string, args ...any) error {
	return &LinkError{Index: i, Msg: fmt.Sprintf(format, args...)}
}

// Instantiate makes an instance of the module with its imports, in the
// module's order of them, and runs its start function on t (a new thread
// if t is nil). Code that traps or throws while the instance is set up
// fails it with that error, after what it has done.
func (m *Module) Instantiate(imports []Extern, t *Thread) (*Instance, error) {
	if len(imports) != len(m.Imports) {
		return nil, &LinkError{Index: -1, Msg: fmt.Sprintf("module needs %d imports, got %d", len(m.Imports), len(imports))}
	}
	in := &Instance{Module: m}
	for i := range m.Imports {
		im := &m.Imports[i]
		ex := imports[i]
		if ex == nil || ex.Kind() != im.Kind {
			return nil, linkErr(i, im, "%s import requires a %s", im.Kind, im.Kind)
		}
		switch im.Kind {
		case KindFunc:
			f := ex.(*Func)
			if f.tid != m.typeIDs[im.typeIdx] {
				return nil, linkErr(i, im, "imported function does not match the expected type")
			}
			in.funcs = append(in.funcs, f)
		case KindTable:
			tb := ex.(*Table)
			if tb.typ.Elem != im.Table.Elem {
				return nil, linkErr(i, im, "imported table does not match the expected type")
			}
			if size := uint64(len(tb.elems)); size < im.Table.Min {
				return nil, linkErr(i, im, "table import has %d elements which is smaller than the declared initial of %d", size, im.Table.Min)
			}
			if im.Table.HasMax {
				if !tb.typ.HasMax {
					return nil, linkErr(i, im, "table import has no maximum length, expected %d", im.Table.Max)
				}
				if tb.typ.Max > im.Table.Max {
					return nil, linkErr(i, im, "table import has a larger maximum size %d than the module's declared maximum %d", tb.typ.Max, im.Table.Max)
				}
			}
			in.tables = append(in.tables, tb)
		case KindMemory:
			mem := ex.(*Memory)
			if mem.limits.Shared != im.Memory.Shared {
				return nil, linkErr(i, im, "mismatch in shared state of memory declaration and import")
			}
			if pages := mem.Pages(); pages < im.Memory.Min {
				return nil, linkErr(i, im, "memory import has %d pages which is smaller than the declared initial of %d", pages, im.Memory.Min)
			}
			if im.Memory.HasMax {
				if !mem.limits.HasMax {
					return nil, linkErr(i, im, "memory import has no maximum limit, expected at most %d", im.Memory.Max)
				}
				if mem.limits.Max > im.Memory.Max {
					return nil, linkErr(i, im, "memory import has a larger maximum size %d than the module's declared maximum %d", mem.limits.Max, im.Memory.Max)
				}
			}
			in.mems = append(in.mems, mem)
		case KindGlobal:
			g := ex.(*Global)
			if g.typ.Mutable != im.Global.Mutable {
				return nil, linkErr(i, im, "imported global does not match the expected mutability")
			}
			if g.typ.Type != im.Global.Type {
				return nil, linkErr(i, im, "imported global does not match the expected type")
			}
			in.globals = append(in.globals, g)
		case KindTag:
			tg := ex.(*Tag)
			if tg.tid != m.typeIDs[im.typeIdx] {
				return nil, linkErr(i, im, "imported tag does not match the expected signature")
			}
			in.tags = append(in.tags, tg)
		}
	}
	for i, code := range m.code {
		fi := m.importedFuncs + i
		in.funcs = append(in.funcs, &Func{typ: code.typ, tid: m.typeIDs[m.funcs[fi]], inst: in, code: code, native: code.native})
	}
	for _, tt := range m.tables[m.importedTables:] {
		tb, err := NewTable(tt, 0)
		if err != nil {
			return nil, &LinkError{Index: -1, Msg: "could not allocate table"}
		}
		in.tables = append(in.tables, tb)
	}
	for _, l := range m.mems[m.importedMems:] {
		mem, err := NewMemory(l)
		if err != nil {
			return nil, &LinkError{Index: -1, Msg: "could not allocate memory"}
		}
		in.mems = append(in.mems, mem)
	}
	if len(in.mems) > 0 {
		in.mem = in.mems[0]
	}
	for _, g := range m.globals[m.importedGlobals:] {
		v, hi := in.eval(g.init)
		in.globals = append(in.globals, &Global{typ: g.GlobalType, val: v, hi: hi})
	}
	for _, ti := range m.tags[m.importedTags:] {
		in.tags = append(in.tags, &Tag{typ: m.types[ti], tid: m.typeIDs[ti]})
	}
	in.setupNative()
	in.exports = make([]Extern, len(m.Exports))
	for i, e := range m.Exports {
		switch e.Kind {
		case KindFunc:
			in.exports[i] = in.funcs[e.Index]
		case KindTable:
			in.exports[i] = in.tables[e.Index]
		case KindMemory:
			in.exports[i] = in.mems[e.Index]
		case KindGlobal:
			in.exports[i] = in.globals[e.Index]
		case KindTag:
			in.exports[i] = in.tags[e.Index]
		}
	}
	in.elems = make([][]uint64, len(m.elems))
	for i, s := range m.elems {
		refs := make([]uint64, len(s.items))
		for j, e := range s.items {
			refs[j], _ = in.eval(e)
		}
		in.elems[i] = refs
	}
	in.datas = make([][]byte, len(m.datas))
	for i, s := range m.datas {
		in.datas[i] = s.bytes
	}
	for i, s := range m.elems {
		switch s.mode {
		case segActive:
			off, _ := in.eval(s.offset)
			if err := in.tableInit(s.table, uint32(i), uint32(off), 0, uint32(len(s.items))); err != nil {
				return nil, err
			}
			in.elems[i] = nil
		case segDeclarative:
			in.elems[i] = nil
		}
	}
	for i, s := range m.datas {
		if s.mode == segActive {
			off, _ := in.eval(s.offset)
			if err := in.memoryInit(uint32(i), uint32(off), 0, uint32(len(s.bytes))); err != nil {
				return nil, err
			}
			in.datas[i] = nil
		}
	}
	if m.start >= 0 {
		if t == nil {
			t = NewThread()
		}
		if _, err := t.Call(in.funcs[m.start]); err != nil {
			return nil, err
		}
	}
	return in, nil
}

// eval evaluates a constant expression.
func (in *Instance) eval(e constExpr) (uint64, uint64) {
	var stack [8]uint64
	var his [8]uint64
	n := 0
	for _, op := range e {
		switch op.op {
		case 0x41, 0x42, 0x43, 0x44:
			stack[n] = op.val
			n++
		case 0xfd:
			stack[n], his[n] = op.val, op.hi
			n++
		case 0x23:
			g := in.globals[op.val]
			stack[n], his[n] = g.val, g.hi
			n++
		case 0xd0:
			stack[n] = 0
			n++
		case 0xd2:
			stack[n] = in.funcs[op.val].Ref()
			n++
		case 0x6a:
			n--
			stack[n-1] = uint64(uint32(stack[n-1]) + uint32(stack[n]))
		case 0x6b:
			n--
			stack[n-1] = uint64(uint32(stack[n-1]) - uint32(stack[n]))
		case 0x6c:
			n--
			stack[n-1] = uint64(uint32(stack[n-1]) * uint32(stack[n]))
		case 0x7c:
			n--
			stack[n-1] += stack[n]
		case 0x7d:
			n--
			stack[n-1] -= stack[n]
		case 0x7e:
			n--
			stack[n-1] *= stack[n]
		}
		if n == len(stack) {
			break
		}
	}
	if n == 0 {
		return 0, 0
	}
	return stack[n-1], his[n-1]
}

func (in *Instance) tableInit(table, elem, d, s, n uint32) error {
	tb := in.tables[table]
	src := in.elems[elem]
	if uint64(s)+uint64(n) > uint64(len(src)) || uint64(d)+uint64(n) > uint64(len(tb.elems)) {
		return trap(TrapTableOutOfBounds)
	}
	tb.put(uint64(d), src[s:s+n])
	return nil
}

func (in *Instance) memoryInit(data, d, s, n uint32) error {
	src := in.datas[data]
	mem := in.mem.Bytes()
	if uint64(s)+uint64(n) > uint64(len(src)) || uint64(d)+uint64(n) > uint64(len(mem)) {
		return trap(TrapMemoryOutOfBounds)
	}
	copy(mem[d:uint64(d)+uint64(n)], src[s:s+n])
	return nil
}
