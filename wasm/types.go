package wasm

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
)

// A ValType is the type of a value.
type ValType byte

const (
	I32       ValType = 0x7f
	I64       ValType = 0x7e
	F32       ValType = 0x7d
	F64       ValType = 0x7c
	V128      ValType = 0x7b
	FuncRef   ValType = 0x70
	ExternRef ValType = 0x6f
	ExnRef    ValType = 0x69
)

// IsRef reports whether t is a reference type.
func (t ValType) IsRef() bool { return t == FuncRef || t == ExternRef || t == ExnRef }

// slots is how many 64-bit slots a value of type t takes.
func (t ValType) slots() int {
	if t == V128 {
		return 2
	}
	return 1
}

func (t ValType) String() string {
	switch t {
	case I32:
		return "i32"
	case I64:
		return "i64"
	case F32:
		return "f32"
	case F64:
		return "f64"
	case V128:
		return "v128"
	case FuncRef:
		return "funcref"
	case ExternRef:
		return "externref"
	case ExnRef:
		return "exnref"
	case 0:
		return "<unknown>"
	}
	return fmt.Sprintf("<type 0x%02x>", byte(t))
}

// A FuncType is the signature of a function (and the parameters of a tag).
type FuncType struct {
	Params, Results []ValType
}

func (t FuncType) String() string {
	var b strings.Builder
	b.WriteByte('[')
	for i, p := range t.Params {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(p.String())
	}
	b.WriteString("] -> [")
	for i, r := range t.Results {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(r.String())
	}
	b.WriteByte(']')
	return b.String()
}

// key is t as a string, the number of its parameters first (a separator
// would be some type's byte).
func (t FuncType) key() string {
	b := binary.AppendUvarint(nil, uint64(len(t.Params)))
	return string(b) + string(typeBytes(t.Params)) + string(typeBytes(t.Results))
}

func typeBytes(ts []ValType) []byte {
	b := make([]byte, len(ts))
	for i, t := range ts {
		b[i] = byte(t)
	}
	return b
}

func slotCount(ts []ValType) int {
	n := 0
	for _, t := range ts {
		n += t.slots()
	}
	return n
}

// Function types are interned process-wide: equal signatures have the same
// id, which is what call_indirect compares.
var typeIDs struct {
	sync.Mutex
	m    map[string]uint32
	list []FuncType
}

func typeID(t FuncType) uint32 {
	k := t.key()
	typeIDs.Lock()
	defer typeIDs.Unlock()
	if id, ok := typeIDs.m[k]; ok {
		return id
	}
	if typeIDs.m == nil {
		typeIDs.m = map[string]uint32{}
	}
	id := uint32(len(typeIDs.list))
	typeIDs.m[k] = id
	typeIDs.list = append(typeIDs.list, t)
	return id
}

// typeOf is the type of an id.
func typeOf(id uint32) FuncType {
	typeIDs.Lock()
	defer typeIDs.Unlock()
	return typeIDs.list[id]
}

// ExternKind is the kind of an import or export.
type ExternKind byte

const (
	KindFunc   ExternKind = 0
	KindTable  ExternKind = 1
	KindMemory ExternKind = 2
	KindGlobal ExternKind = 3
	KindTag    ExternKind = 4
)

func (k ExternKind) String() string {
	switch k {
	case KindFunc:
		return "function"
	case KindTable:
		return "table"
	case KindMemory:
		return "memory"
	case KindGlobal:
		return "global"
	case KindTag:
		return "tag"
	}
	return "unknown"
}

// Limits are the size of a memory in pages or of a table in elements.
type Limits struct {
	Min, Max uint64
	HasMax   bool
	Shared   bool
}

// A TableType is the element type and the limits of a table.
type TableType struct {
	Elem ValType
	Limits
}

// A GlobalType is the type and the mutability of a global.
type GlobalType struct {
	Type    ValType
	Mutable bool
}

// An Import is something a module needs from its embedder.
type Import struct {
	Module, Name string
	Kind         ExternKind
	Func         FuncType   // KindFunc; KindTag: the tag's parameters
	Table        TableType  // KindTable
	Memory       Limits     // KindMemory
	Global       GlobalType // KindGlobal
	typeIdx      uint32
}

// An Export is something a module offers by name.
type Export struct {
	Name  string
	Kind  ExternKind
	Index uint32
}

// A Custom is a custom section.
type Custom struct {
	Name string
	Data []byte
}

// A CompileError says that a module is malformed or invalid.
type CompileError struct {
	Msg    string
	Offset int // in the module's bytes, -1 if unknown
}

func (e *CompileError) Error() string {
	if e.Offset >= 0 {
		return fmt.Sprintf("%s @+%d", e.Msg, e.Offset)
	}
	return e.Msg
}

// A LinkError says that an import does not match what the module needs.
// Index is the import's, or -1.
type LinkError struct {
	Index int
	Msg   string
}

func (e *LinkError) Error() string {
	if e.Index >= 0 {
		return fmt.Sprintf("import #%d: %s", e.Index, e.Msg)
	}
	return e.Msg
}

// A TrapCode says why code trapped.
type TrapCode int

const (
	TrapUnreachable TrapCode = iota
	TrapMemoryOutOfBounds
	TrapDivByZero
	TrapRemByZero
	TrapIntOverflow
	TrapInvalidConversion
	TrapTableOutOfBounds
	TrapIndirectCallNull
	TrapIndirectCallType
	TrapStackExhausted
	TrapUnalignedAtomic
	TrapNullReference
	TrapDataSegmentOutOfBounds
	TrapElemSegmentOutOfBounds
	TrapWaitNotAllowed
	TrapExpectedSharedMemory
	TrapRethrowNull
)

// Trap messages, as V8 has them.
var trapMessages = [...]string{
	TrapUnreachable:            "unreachable",
	TrapMemoryOutOfBounds:      "memory access out of bounds",
	TrapDivByZero:              "divide by zero",
	TrapRemByZero:              "remainder by zero",
	TrapIntOverflow:            "divide result unrepresentable",
	TrapInvalidConversion:      "float unrepresentable in integer range",
	TrapTableOutOfBounds:       "table index is out of bounds",
	TrapIndirectCallNull:       "null function or function signature mismatch",
	TrapIndirectCallType:       "null function or function signature mismatch",
	TrapStackExhausted:         "call stack exhausted",
	TrapUnalignedAtomic:        "operation does not support unaligned accesses",
	TrapNullReference:          "dereferencing a null pointer",
	TrapDataSegmentOutOfBounds: "data segment out of bounds",
	TrapElemSegmentOutOfBounds: "element segment out of bounds",
	TrapWaitNotAllowed:         "Atomics.wait cannot be called in this context",
	TrapExpectedSharedMemory:   "expected shared memory",
	TrapRethrowNull:            "rethrowing null value",
}

// A Trap is a failure of running code that the code cannot catch.
type Trap struct{ Code TrapCode }

func (t *Trap) Error() string { return trapMessages[t.Code] }

var traps [len(trapMessages)]*Trap

func init() {
	for i := range traps {
		traps[i] = &Trap{Code: TrapCode(i)}
	}
}

func trap(c TrapCode) *Trap { return traps[c] }
