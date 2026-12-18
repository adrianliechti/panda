package browser

import (
	"encoding/binary"
	"errors"
	"math"
)

// The parts of WebAssembly binaries the JavaScript API reads (a module's
// imports, exports and custom sections, its function types) and the small
// modules it generates: a standalone Memory, Table or Global, the proxies
// that link an instance's imports, and helpers for tables and funcrefs.
// The runtime (wazero) validates and runs the modules.

// Value types.
const (
	wasmI32       = 0x7f
	wasmI64       = 0x7e
	wasmF32       = 0x7d
	wasmF64       = 0x7c
	wasmV128      = 0x7b
	wasmFuncref   = 0x70
	wasmExternref = 0x6f
)

// External kinds.
const (
	wasmKindFunc   = 0
	wasmKindTable  = 1
	wasmKindMemory = 2
	wasmKindGlobal = 3
	wasmKindTag    = 4
)

var wasmKindNames = [...]string{"function", "table", "memory", "global", "tag"}

type wasmFuncType struct{ params, results []byte }

func (t wasmFuncType) key() string { return string(t.params) + "|" + string(t.results) }

type wasmLimits struct {
	min, max       uint64
	hasMax, shared bool
}

type wasmTableType struct {
	elem   byte
	limits wasmLimits
}

type wasmGlobalType struct {
	val     byte
	mutable bool
}

// wasmImport is an import: its function type index, table, memory or
// global type by kind.
type wasmImport struct {
	module, name string
	kind         byte
	typeIdx      uint32
	table        wasmTableType
	mem          wasmLimits
	global       wasmGlobalType
}

type wasmExport struct {
	name  string
	kind  byte
	index uint32
}

type wasmCustom struct {
	name string
	data []byte
}

// wasmInfo is what a module's sections declare.
type wasmInfo struct {
	types   []wasmFuncType
	imports []wasmImport
	funcs   []uint32 // the type of each defined function
	tables  []wasmTableType
	mems    []wasmLimits
	globals []wasmGlobalType
	exports []wasmExport
	customs []wasmCustom
}

// imported counts the imports of a kind (they come first in its index
// space).
func (m *wasmInfo) imported(kind byte) int {
	n := 0
	for _, im := range m.imports {
		if im.kind == kind {
			n++
		}
	}
	return n
}

// funcType is the type of function index i.
func (m *wasmInfo) funcType(i uint32) (wasmFuncType, bool) {
	n := uint32(0)
	for _, im := range m.imports {
		if im.kind == wasmKindFunc {
			if n == i {
				return m.typeAt(im.typeIdx)
			}
			n++
		}
	}
	if j := i - n; j < uint32(len(m.funcs)) {
		return m.typeAt(m.funcs[j])
	}
	return wasmFuncType{}, false
}

func (m *wasmInfo) typeAt(i uint32) (wasmFuncType, bool) {
	if i < uint32(len(m.types)) {
		return m.types[i], true
	}
	return wasmFuncType{}, false
}

var errWasmEOF = errors.New("unexpected end")

type wasmReader struct {
	b   []byte
	pos int
	err error
}

func (r *wasmReader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

func (r *wasmReader) byte() byte {
	if r.pos >= len(r.b) {
		r.fail(errWasmEOF)
		return 0
	}
	c := r.b[r.pos]
	r.pos++
	return c
}

func (r *wasmReader) u64() uint64 {
	var v uint64
	for shift := uint(0); shift < 64; shift += 7 {
		c := r.byte()
		v |= uint64(c&0x7f) << shift
		if c&0x80 == 0 || r.err != nil {
			return v
		}
	}
	r.fail(errors.New("invalid LEB128"))
	return v
}

func (r *wasmReader) u32() uint32 { return uint32(r.u64()) }

func (r *wasmReader) bytes(n int) []byte {
	if n < 0 || r.pos+n > len(r.b) {
		r.fail(errWasmEOF)
		r.pos = len(r.b)
		return nil
	}
	s := r.b[r.pos : r.pos+n]
	r.pos += n
	return s
}

func (r *wasmReader) name() string { return string(r.bytes(int(r.u32()))) }

func (r *wasmReader) limits() wasmLimits {
	flags := r.byte()
	l := wasmLimits{min: r.u64(), shared: flags&2 != 0}
	if flags&1 != 0 {
		l.hasMax, l.max = true, r.u64()
	}
	return l
}

func (r *wasmReader) valType() byte {
	t := r.byte()
	if t == 0x63 || t == 0x64 { // (ref null ht), (ref ht): typed references
		r.u64()
	}
	return t
}

// skipConstExpr reads past a constant expression (a global's initializer).
func (r *wasmReader) skipConstExpr() {
	for r.err == nil {
		switch op := r.byte(); op {
		case 0x0b: // end
			return
		case 0x41, 0x42: // i32.const, i64.const
			r.u64()
		case 0x43: // f32.const
			r.bytes(4)
		case 0x44: // f64.const
			r.bytes(8)
		case 0x23, 0xd2: // global.get, ref.func
			r.u32()
		case 0xd0: // ref.null
			r.valType()
		case 0x6a, 0x6b, 0x6c, 0x7c, 0x7d, 0x7e: // extended constants: add, sub, mul
		case 0xfd: // v128.const
			r.u32()
			r.bytes(16)
		case 0xfb: // GC constants: struct.new and the like
			r.u32()
			r.u32()
		default:
			r.fail(errors.New("unknown constant instruction"))
		}
	}
}

// parseWasm reads the sections of a valid module.
func parseWasm(b []byte) (*wasmInfo, error) {
	if len(b) < 8 || string(b[:4]) != "\x00asm" {
		return nil, errors.New("not a WebAssembly module")
	}
	m := &wasmInfo{}
	r := &wasmReader{b: b, pos: 8}
	for r.pos < len(b) && r.err == nil {
		id := r.byte()
		size := int(r.u32())
		body := r.bytes(size)
		if r.err != nil {
			break
		}
		s := &wasmReader{b: body}
		switch id {
		case 0:
			name := s.name()
			m.customs = append(m.customs, wasmCustom{name: name, data: body[s.pos:]})
		case 1:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				form := s.byte()
				if form == 0x4e || form == 0x4f || form == 0x50 { // rec, sub: GC types (not run)
					return m, errors.New("GC types")
				}
				var t wasmFuncType
				for k := s.u32(); k > 0 && s.err == nil; k-- {
					t.params = append(t.params, s.valType())
				}
				for k := s.u32(); k > 0 && s.err == nil; k-- {
					t.results = append(t.results, s.valType())
				}
				m.types = append(m.types, t)
			}
		case 2:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				im := wasmImport{module: s.name(), name: s.name(), kind: s.byte()}
				switch im.kind {
				case wasmKindFunc:
					im.typeIdx = s.u32()
				case wasmKindTable:
					im.table = wasmTableType{elem: s.valType(), limits: s.limits()}
				case wasmKindMemory:
					im.mem = s.limits()
				case wasmKindGlobal:
					im.global = wasmGlobalType{val: s.valType(), mutable: s.byte() == 1}
				case wasmKindTag:
					s.byte()
					im.typeIdx = s.u32()
				}
				m.imports = append(m.imports, im)
			}
		case 3:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				m.funcs = append(m.funcs, s.u32())
			}
		case 4:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				m.tables = append(m.tables, wasmTableType{elem: s.valType(), limits: s.limits()})
			}
		case 5:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				m.mems = append(m.mems, s.limits())
			}
		case 6:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				g := wasmGlobalType{val: s.valType(), mutable: s.byte() == 1}
				s.skipConstExpr()
				m.globals = append(m.globals, g)
			}
		case 7:
			for n := s.u32(); n > 0 && s.err == nil; n-- {
				m.exports = append(m.exports, wasmExport{name: s.name(), kind: s.byte(), index: s.u32()})
			}
		}
		if s.err != nil {
			return m, s.err
		}
	}
	return m, r.err
}

// ---------------------------------------------------------------------------
// Writing modules

type wasmWriter struct{ b []byte }

func (w *wasmWriter) byte(c ...byte) { w.b = append(w.b, c...) }

func (w *wasmWriter) u64(v uint64) {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			c |= 0x80
		}
		w.b = append(w.b, c)
		if v == 0 {
			return
		}
	}
}

func (w *wasmWriter) s64(v int64) {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		done := (v == 0 && c&0x40 == 0) || (v == -1 && c&0x40 != 0)
		if !done {
			c |= 0x80
		}
		w.b = append(w.b, c)
		if done {
			return
		}
	}
}

func (w *wasmWriter) name(s string) {
	w.u64(uint64(len(s)))
	w.b = append(w.b, s...)
}

func (w *wasmWriter) limits(l wasmLimits) {
	flags := byte(0)
	if l.hasMax {
		flags |= 1
	}
	if l.shared {
		flags |= 2
	}
	w.byte(flags)
	w.u64(l.min)
	if l.hasMax {
		w.u64(l.max)
	}
}

func (w *wasmWriter) vec(items [][]byte) {
	w.u64(uint64(len(items)))
	for _, it := range items {
		w.b = append(w.b, it...)
	}
}

// wasmModuleBuilder assembles a module from sections.
type wasmModuleBuilder struct {
	types   [][]byte
	imports [][]byte
	funcs   [][]byte
	tables  [][]byte
	mems    [][]byte
	globals [][]byte
	exports [][]byte
	elems   [][]byte
	codes   [][]byte
}

func (mb *wasmModuleBuilder) typeIndex(t wasmFuncType) uint32 {
	w := &wasmWriter{}
	w.byte(0x60)
	w.u64(uint64(len(t.params)))
	w.byte(t.params...)
	w.u64(uint64(len(t.results)))
	w.byte(t.results...)
	for i, have := range mb.types {
		if string(have) == string(w.b) {
			return uint32(i)
		}
	}
	mb.types = append(mb.types, w.b)
	return uint32(len(mb.types) - 1)
}

// importDesc imports (module, name) as im describes it.
func (mb *wasmModuleBuilder) importDesc(module, name string, kind byte, ft wasmFuncType, tt wasmTableType, ml wasmLimits, gt wasmGlobalType) {
	w := &wasmWriter{}
	w.name(module)
	w.name(name)
	w.byte(kind)
	switch kind {
	case wasmKindFunc:
		w.u64(uint64(mb.typeIndex(ft)))
	case wasmKindTable:
		w.byte(tt.elem)
		w.limits(tt.limits)
	case wasmKindMemory:
		w.limits(ml)
	case wasmKindGlobal:
		w.byte(gt.val)
		if gt.mutable {
			w.byte(1)
		} else {
			w.byte(0)
		}
	}
	mb.imports = append(mb.imports, w.b)
}

func (mb *wasmModuleBuilder) export(name string, kind byte, index uint32) {
	w := &wasmWriter{}
	w.name(name)
	w.byte(kind)
	w.u64(uint64(index))
	mb.exports = append(mb.exports, w.b)
}

// function adds a function of type t with body (locals declaration and
// code, without the trailing end).
func (mb *wasmModuleBuilder) function(t wasmFuncType, body []byte) {
	w := &wasmWriter{}
	w.u64(uint64(mb.typeIndex(t)))
	mb.funcs = append(mb.funcs, w.b)
	code := append([]byte{0}, body...) // no locals
	code = append(code, 0x0b)
	cw := &wasmWriter{}
	cw.u64(uint64(len(code)))
	cw.byte(code...)
	mb.codes = append(mb.codes, cw.b)
}

func (mb *wasmModuleBuilder) bytes() []byte {
	out := &wasmWriter{b: []byte("\x00asm\x01\x00\x00\x00")}
	section := func(id byte, items [][]byte) {
		if len(items) == 0 {
			return
		}
		w := &wasmWriter{}
		w.vec(items)
		out.byte(id)
		out.u64(uint64(len(w.b)))
		out.byte(w.b...)
	}
	section(1, mb.types)
	section(2, mb.imports)
	section(3, mb.funcs)
	section(4, mb.tables)
	section(5, mb.mems)
	section(6, mb.globals)
	section(7, mb.exports)
	section(9, mb.elems)
	section(10, mb.codes)
	return out.b
}

// wasmConstExpr is a constant expression for a value of type t (its bits as
// the runtime keeps them; references are null).
func wasmConstExpr(t byte, bits uint64) []byte {
	w := &wasmWriter{}
	switch t {
	case wasmI32:
		w.byte(0x41)
		w.s64(int64(int32(uint32(bits))))
	case wasmI64:
		w.byte(0x42)
		w.s64(int64(bits))
	case wasmF32:
		w.byte(0x43)
		w.b = binary.LittleEndian.AppendUint32(w.b, uint32(bits))
	case wasmF64:
		w.byte(0x44)
		w.b = binary.LittleEndian.AppendUint64(w.b, bits)
	default:
		w.byte(0xd0, t) // ref.null
	}
	w.byte(0x0b)
	return w.b
}

// wasmMemoryModule defines and exports memory "m".
func wasmMemoryModule(l wasmLimits) []byte {
	mb := &wasmModuleBuilder{}
	w := &wasmWriter{}
	w.limits(l)
	mb.mems = append(mb.mems, w.b)
	mb.export("m", wasmKindMemory, 0)
	return mb.bytes()
}

// wasmTableModule defines and exports table "t".
func wasmTableModule(t wasmTableType) []byte {
	mb := &wasmModuleBuilder{}
	w := &wasmWriter{}
	w.byte(t.elem)
	w.limits(t.limits)
	mb.tables = append(mb.tables, w.b)
	mb.export("t", wasmKindTable, 0)
	return mb.bytes()
}

// wasmGlobalModule defines and exports global "g" with the value bits.
func wasmGlobalModule(t wasmGlobalType, bits uint64) []byte {
	mb := &wasmModuleBuilder{}
	w := &wasmWriter{}
	w.byte(t.val)
	if t.mutable {
		w.byte(1)
	} else {
		w.byte(0)
	}
	w.byte(wasmConstExpr(t.val, bits)...)
	mb.globals = append(mb.globals, w.b)
	mb.export("g", wasmKindGlobal, 0)
	return mb.bytes()
}

// wasmTableHelper imports a table and exports size, get, set and grow for
// it (table instructions the runtime has no host API for).
func wasmTableHelper(module, name string, t wasmTableType) []byte {
	mb := &wasmModuleBuilder{}
	mb.importDesc(module, name, wasmKindTable, wasmFuncType{}, wasmTableType{elem: t.elem}, wasmLimits{}, wasmGlobalType{})
	e := t.elem
	mb.function(wasmFuncType{results: []byte{wasmI32}}, []byte{0xfc, 16, 0})                                               // table.size 0
	mb.function(wasmFuncType{params: []byte{wasmI32}, results: []byte{e}}, []byte{0x20, 0, 0x25, 0})                       // table.get 0
	mb.function(wasmFuncType{params: []byte{wasmI32, e}}, []byte{0x20, 0, 0x20, 1, 0x26, 0})                               // table.set 0
	mb.function(wasmFuncType{params: []byte{wasmI32, e}, results: []byte{wasmI32}}, []byte{0x20, 1, 0x20, 0, 0xfc, 15, 0}) // table.grow 0
	for i, n := range []string{"size", "get", "set", "grow"} {
		mb.export(n, wasmKindFunc, uint32(i))
	}
	return mb.bytes()
}

// wasmRefHelper imports a function and exports "r", which returns a
// reference to it (the funcref a table holds).
func wasmRefHelper(module, name string, t wasmFuncType) []byte {
	mb := &wasmModuleBuilder{}
	mb.importDesc(module, name, wasmKindFunc, t, wasmTableType{}, wasmLimits{}, wasmGlobalType{})
	mb.function(wasmFuncType{results: []byte{wasmFuncref}}, []byte{0xd2, 0}) // ref.func 0
	mb.export("f", wasmKindFunc, 0)                                          // declares it for ref.func
	mb.export("r", wasmKindFunc, 1)
	return mb.bytes()
}

// wasmScratchModule has a one-element funcref table and "set" to put a
// reference in it: the runtime finds the function a reference stands for
// through a table.
func wasmScratchModule() []byte {
	mb := &wasmModuleBuilder{}
	w := &wasmWriter{}
	w.byte(wasmFuncref)
	w.limits(wasmLimits{min: 1, max: 1, hasMax: true})
	mb.tables = append(mb.tables, w.b)
	mb.function(wasmFuncType{params: []byte{wasmFuncref}}, []byte{0x41, 0, 0x20, 0, 0x26, 0}) // table.set 0 (i32.const 0) (local.get 0)
	mb.export("set", wasmKindFunc, 0)
	return mb.bytes()
}

// wasmProxyItem is one export of a proxy: name re-exports what (module,
// field) exports, of kind and type.
type wasmProxyItem struct {
	name, module, field string
	kind                byte
	ft                  wasmFuncType
	tt                  wasmTableType
	ml                  wasmLimits
	gt                  wasmGlobalType
}

// wasmProxyModule imports each item and exports it under its name: an
// instance's imports of one module name, which come from several modules.
func wasmProxyModule(items []wasmProxyItem) []byte {
	mb := &wasmModuleBuilder{}
	counts := map[byte]uint32{}
	for _, it := range items {
		tt := it.tt
		tt.limits = wasmLimits{} // any size
		ml := wasmLimits{shared: it.ml.shared}
		if ml.shared {
			ml.hasMax, ml.max = true, 65536
		}
		mb.importDesc(it.module, it.field, it.kind, it.ft, tt, ml, it.gt)
		mb.export(it.name, it.kind, counts[it.kind])
		counts[it.kind]++
	}
	return mb.bytes()
}

func wasmBitsOfF32(f float64) uint64 { return uint64(math.Float32bits(float32(f))) }
