package js

import (
	"strconv"
)

// Atom is an interned property key: a string, a symbol or an array index.
// Atoms with the high bit set encode array indices 0..2^31-1 directly.
type Atom uint32

const atomIndexBit Atom = 1 << 31

// Predefined atoms. Their numbering is identical in every Runtime.
const (
	atomInvalid Atom = iota
	atomEmpty
	atomLength
	atomPrototype
	atomConstructor
	atomName
	atomMessage
	atomStack
	atomCause
	atomErrors
	atomToString
	atomValueOf
	atomValue
	atomWritable
	atomEnumerable
	atomConfigurable
	atomGet
	atomSet
	atomDone
	atomNext
	atomReturn
	atomThrow
	atomThen
	atomCatch
	atomFinally
	atomResolve
	atomReject
	atomCall
	atomApply
	atomArguments
	atomCaller
	atomCallee
	atomUndefined
	atomNaN
	atomInfinity
	atomIndex
	atomInput
	atomGroups
	atomIndices
	atomLastIndex
	atomSource
	atomFlags
	atomRaw
	atomJoin
	atomSize
	atomAdd
	atomHas
	atomDelete
	atomKeys
	atomProto
	atomToJSON
	atomEval
	atomDefault
	atomGlobalThis
	atomAnonymous
	atomExec
	atomObject
	atomFunction
	atomArray
	atomString
	atomNumber
	atomBoolean
	atomSymbol
	atomBigInt
	atomError
	atomPromise
	atomLineNumber
	atomColumnNumber
	atomFileName
	atomPrepareStackTrace
	atomStackTraceLimit
	atomGlobal
	atomUnicode
	atomUnicodeSets
	atomIgnoreCase
	atomMultiline
	atomDotAll
	atomSticky
	atomHasIndices
	atomError2 // "error"
	atomSuppressed
	atomFulfilled
	atomRejected
	atomStatus
	atomReason
	atomNamespace // "*namespace*"
	atomThis
	atomNewTarget
	atomHome
	atomFuncSelf
	atomVarObj
	atomSpecies2
	atomUse
	atomDisposed
	atomLastString

	// well-known symbols (created in this order by newAtomTable)
	symAsyncIterator
	symHasInstance
	symIsConcatSpreadable
	symIterator
	symMatch
	symMatchAll
	symReplace
	symSearch
	symSpecies
	symSplit
	symToPrimitive
	symToStringTag
	symUnscopables
	symDispose
	symAsyncDispose
	atomFirstDynamic
)

var predefinedAtomNames = [...]string{
	atomInvalid: "", atomEmpty: "", atomLength: "length", atomPrototype: "prototype",
	atomConstructor: "constructor", atomName: "name", atomMessage: "message", atomStack: "stack",
	atomCause: "cause", atomErrors: "errors", atomToString: "toString", atomValueOf: "valueOf",
	atomValue: "value", atomWritable: "writable", atomEnumerable: "enumerable",
	atomConfigurable: "configurable", atomGet: "get", atomSet: "set", atomDone: "done",
	atomNext: "next", atomReturn: "return", atomThrow: "throw", atomThen: "then",
	atomCatch: "catch", atomFinally: "finally", atomResolve: "resolve", atomReject: "reject",
	atomCall: "call", atomApply: "apply", atomArguments: "arguments", atomCaller: "caller",
	atomCallee: "callee", atomUndefined: "undefined", atomNaN: "NaN", atomInfinity: "Infinity",
	atomIndex: "index", atomInput: "input", atomGroups: "groups", atomIndices: "indices",
	atomLastIndex: "lastIndex", atomSource: "source", atomFlags: "flags", atomRaw: "raw",
	atomJoin: "join", atomSize: "size", atomAdd: "add", atomHas: "has", atomDelete: "delete",
	atomKeys: "keys", atomProto: "__proto__", atomToJSON: "toJSON", atomEval: "eval",
	atomDefault: "default", atomGlobalThis: "globalThis", atomAnonymous: "anonymous",
	atomExec: "exec", atomObject: "Object", atomFunction: "Function", atomArray: "Array",
	atomString: "String", atomNumber: "Number", atomBoolean: "Boolean", atomSymbol: "Symbol",
	atomBigInt: "BigInt", atomError: "Error", atomPromise: "Promise",
	atomLineNumber: "lineNumber", atomColumnNumber: "columnNumber", atomFileName: "fileName",
	atomPrepareStackTrace: "prepareStackTrace", atomStackTraceLimit: "stackTraceLimit",
	atomGlobal: "global", atomUnicode: "unicode", atomUnicodeSets: "unicodeSets",
	atomIgnoreCase: "ignoreCase", atomMultiline: "multiline", atomDotAll: "dotAll",
	atomSticky: "sticky", atomHasIndices: "hasIndices", atomError2: "error",
	atomSuppressed: "suppressed", atomFulfilled: "fulfilled", atomRejected: "rejected",
	atomStatus: "status", atomReason: "reason", atomNamespace: "*namespace*",
	atomThis: "this", atomNewTarget: "new.target", atomHome: "<home>", atomFuncSelf: "<func>",
	atomVarObj: "<varobj>", atomSpecies2: "species", atomUse: "use", atomDisposed: "disposed",
	atomLastString: "",
}

var wellKnownSymbolNames = []string{
	"Symbol.asyncIterator", "Symbol.hasInstance", "Symbol.isConcatSpreadable", "Symbol.iterator",
	"Symbol.match", "Symbol.matchAll", "Symbol.replace", "Symbol.search", "Symbol.species",
	"Symbol.split", "Symbol.toPrimitive", "Symbol.toStringTag", "Symbol.unscopables",
	"Symbol.dispose", "Symbol.asyncDispose",
}

// Symbol is a JavaScript symbol value.
type Symbol struct {
	desc    *String // nil when undefined
	atom    Atom
	key     *String // registry key for Symbol.for symbols
	private bool    // private name (#x)
	// private methods / accessors attached to a private name
	privMethod *Object
	privGet    *Object
	privSet    *Object
}

type atomEntry struct {
	str *String
	sym *Symbol
	// index holds the array index for string atoms that are canonical
	// array indices >= 2^31 (index atoms below that are encoded directly).
	index    uint32
	hasIndex bool
}

type atomTable struct {
	m       map[string]Atom
	entries []atomEntry
}

func newAtomTable() *atomTable {
	t := &atomTable{m: make(map[string]Atom, 1024)}
	t.entries = make([]atomEntry, 0, 1024)
	for i := Atom(0); i < atomLastString; i++ {
		s := NewString(predefinedAtomNames[i])
		t.entries = append(t.entries, atomEntry{str: s})
		if i >= atomLength {
			if _, dup := t.m[predefinedAtomNames[i]]; !dup {
				t.m[predefinedAtomNames[i]] = i
				s.atom = i
			}
		}
	}
	t.m[""] = atomEmpty
	t.entries = append(t.entries, atomEntry{str: emptyString}) // atomLastString placeholder
	for _, name := range wellKnownSymbolNames {
		t.newSymbol(NewString(name))
	}
	if Atom(len(t.entries)) != atomFirstDynamic {
		panic("atom table mismatch")
	}
	return t
}

func (t *atomTable) newSymbol(desc *String) *Symbol {
	s := &Symbol{desc: desc}
	s.atom = Atom(len(t.entries))
	t.entries = append(t.entries, atomEntry{sym: s})
	return s
}

// isArrayIndexString parses a canonical array index (0..2^32-2).
func isArrayIndexString(s string) (uint32, bool) {
	n := len(s)
	if n == 0 || n > 10 {
		return 0, false
	}
	if s[0] == '0' {
		return 0, n == 1
	}
	var v uint64
	for i := 0; i < n; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + uint64(c-'0')
	}
	if v >= 0xffffffff {
		return 0, false
	}
	return uint32(v), true
}

// intern returns the atom for a string.
func (t *atomTable) intern(s *String) Atom {
	if s.atom != 0 {
		return s.atom
	}
	s.flatten()
	var key string
	if s.u == nil {
		key = s.a
		if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
			return Atom(idx) | atomIndexBit
		}
	} else {
		key = s.WTF8()
	}
	if a, ok := t.m[key]; ok {
		if !s.shared {
			s.atom = a
		}
		return a
	}
	a := Atom(len(t.entries))
	e := atomEntry{str: s}
	if s.u == nil {
		if idx, ok := isArrayIndexString(key); ok {
			e.index, e.hasIndex = idx, true
		}
	}
	t.entries = append(t.entries, e)
	t.m[key] = a
	if !s.shared {
		s.atom = a
	}
	return a
}

// lookup returns the atom for s if it already exists.
func (t *atomTable) lookup(s *String) (Atom, bool) {
	if s.atom != 0 {
		return s.atom, true
	}
	s.flatten()
	var key string
	if s.u == nil {
		key = s.a
		if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
			return Atom(idx) | atomIndexBit, true
		}
	} else {
		key = s.WTF8()
	}
	a, ok := t.m[key]
	if ok && !s.shared {
		s.atom = a
	}
	return a, ok
}

func (t *atomTable) internGo(s string) Atom {
	if a, ok := t.m[s]; ok {
		return a
	}
	return t.intern(NewString(s))
}

func indexAtom(i uint32) Atom { return Atom(i) | atomIndexBit }

func (a Atom) isIndex() bool { return a&atomIndexBit != 0 }

func (a Atom) index() uint32 { return uint32(a &^ atomIndexBit) }

// arrayIndex reports whether a is an array index and returns it.
func (t *atomTable) arrayIndex(a Atom) (uint32, bool) {
	if a&atomIndexBit != 0 {
		return uint32(a &^ atomIndexBit), true
	}
	e := &t.entries[a]
	return e.index, e.hasIndex
}

func (t *atomTable) isSymbol(a Atom) bool {
	return a&atomIndexBit == 0 && t.entries[a].sym != nil
}

// toString returns the string form of a (symbols return their description).
func (t *atomTable) toString(a Atom) *String {
	if a&atomIndexBit != 0 {
		return asciiString(strconv.FormatUint(uint64(a&^atomIndexBit), 10))
	}
	e := &t.entries[a]
	if e.sym != nil {
		if e.sym.desc == nil {
			return emptyString
		}
		return e.sym.desc
	}
	return e.str
}

// toValue converts an atom to a string or symbol value.
func (t *atomTable) toValue(a Atom) Value {
	if a&atomIndexBit != 0 {
		return strVal(asciiString(strconv.FormatUint(uint64(a&^atomIndexBit), 10)))
	}
	e := &t.entries[a]
	if e.sym != nil {
		return symVal(e.sym)
	}
	return strVal(e.str)
}

func (t *atomTable) symbol(a Atom) *Symbol {
	if a&atomIndexBit != 0 {
		return nil
	}
	return t.entries[a].sym
}

// goString returns a printable Go string for an atom.
func (t *atomTable) goString(a Atom) string {
	if a&atomIndexBit != 0 {
		return strconv.FormatUint(uint64(a&^atomIndexBit), 10)
	}
	e := &t.entries[a]
	if e.sym != nil {
		if e.sym.desc == nil {
			return "Symbol()"
		}
		return "Symbol(" + e.sym.desc.String() + ")"
	}
	return e.str.String()
}
