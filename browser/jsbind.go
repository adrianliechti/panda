package browser

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"panda/js"
)

// Helpers between the browser and the JavaScript engine (panda/js). See
// ENGINE.md for the design. Most of them keep the shape the bindings had on
// the previous engine, so that tools/gojaport can translate code
// mechanically.

// callable is a JavaScript function seen from Go.
type callable func(this js.Value, args ...js.Value) (js.Value, error)

// assertFunction returns v as a callable when it is a function.
func assertFunction(v js.Value) (callable, bool) {
	o := v.Object()
	if o == nil || !o.IsCallable() {
		return nil, false
	}
	return o.Call, true
}

// assertConstructor returns a function constructing v when it is a
// constructor.
func assertConstructor(v js.Value) (func(args ...js.Value) (*js.Object, error), bool) {
	o := v.Object()
	if o == nil || !o.IsConstructor() {
		return nil, false
	}
	return o.Construct, true
}

// construct implements `new ctor(...args)`.
func construct(ctor js.Value, args ...js.Value) (*js.Object, error) {
	o := ctor.Object()
	if o == nil || !o.IsConstructor() {
		return nil, js.TypeError("%s is not a constructor", describe(ctor))
	}
	return o.Construct(args...)
}

func describe(v js.Value) string {
	if s, ok := v.AsString(); ok {
		return strconv.Quote(s)
	}
	return v.String()
}

// ---------------------------------------------------------------------------
// Throwing from deep inside a binding
//
// Natives return errors. Helpers that detect an error deep in the call tree
// of a native (thisNode, validateName, a property read that throws, ...)
// may instead panic with a *hostThrow; the binding boundary (catchThrow,
// installed by the class layer and newFn) turns it into the native's error
// result. Never let a *hostThrow escape a binding: Exotic hooks and Go code
// that runs outside JavaScript must use the error-returning APIs.

type hostThrow struct{ err error }

func (t *hostThrow) Error() string { return t.err.Error() }
func (t *hostThrow) Unwrap() error { return t.err }

// throwErr throws err (a js.TypeError, js.DOMException, *js.Exception, ...).
func throwErr(err error) { panic(&hostThrow{err}) }

// throwValue throws a JavaScript value.
func throwValue(v js.Value) { panic(&hostThrow{js.Throw(v)}) }

// throwPanic throws what a goja-era binding passed to panic(): a value, an
// error or a message.
func throwPanic(x any) {
	switch t := x.(type) {
	case *hostThrow:
		panic(t)
	case js.Value:
		throwValue(t)
	case *js.Object:
		throwValue(t.Value())
	case error:
		throwErr(t)
	case string:
		throwErr(js.Errorf("%s", t))
	}
	throwErr(fmt.Errorf("%v", x))
}

// catchThrow is deferred by binding boundaries: it converts a *hostThrow
// panic into the error result. Other panics (the engine's exceptions, Go
// bugs) continue unchanged.
func catchThrow(err *error) {
	if r := recover(); r != nil {
		if t, ok := r.(*hostThrow); ok {
			*err = t.err
			return
		}
		panic(r)
	}
}

// guardFn installs the binding boundary around a native function.
func guardFn(f js.Func) js.Func {
	return func(call *js.Call) (v js.Value, err error) {
		defer catchThrow(&err)
		return f(call)
	}
}

// must returns v, throwing err from the enclosing binding.
func must[T any](v T, err error) T {
	if err != nil {
		throwErr(err)
	}
	return v
}

// ---------------------------------------------------------------------------
// Conversions (WebIDL / ECMAScript; object conversions may run user code and
// throw from the enclosing binding)

// toStr implements ToString.
func toStr(v js.Value) string {
	if s, ok := v.AsString(); ok {
		return s
	}
	if o := v.Object(); o != nil {
		return must(o.Runtime().ToString(v))
	}
	return v.String()
}

// toNum implements ToNumber.
func toNum(v js.Value) float64 {
	switch v.Kind() {
	case js.KindNumber:
		return v.Float()
	case js.KindUndefined:
		return math.NaN()
	case js.KindNull:
		return 0
	case js.KindBool:
		if v.BoolValue() {
			return 1
		}
		return 0
	case js.KindString:
		s, _ := v.AsString()
		return stringToNumber(s)
	case js.KindObject:
		o := v.Object()
		return must(o.Runtime().ToNumber(v))
	}
	throwErr(js.TypeError("Cannot convert a %s value to a number", strings.ToLower(kindName(v.Kind()))))
	return 0
}

func kindName(k js.Kind) string {
	switch k {
	case js.KindSymbol:
		return "Symbol"
	case js.KindBigInt:
		return "BigInt"
	}
	return "value"
}

// toInt converts like the old engine's ToInteger: ToNumber, truncated,
// NaN as 0, saturating at the int64 range.
func toInt(v js.Value) int64 {
	f := toNum(v)
	switch {
	case f != f:
		return 0
	case f >= math.MaxInt64:
		return math.MaxInt64
	case f <= math.MinInt64:
		return math.MinInt64
	}
	return int64(f)
}

// toObj implements ToObject.
func toObj(v js.Value) *js.Object {
	if o := v.Object(); o != nil {
		return o
	}
	throwErr(js.TypeError("Cannot convert undefined or null to object"))
	return nil
}

// isJSWhite reports ECMAScript WhiteSpace and LineTerminator characters.
func isJSWhite(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// stringToNumber implements StringToNumber (ECMA-262 §7.1.4.1.1).
func stringToNumber(s string) float64 {
	s = strings.TrimFunc(s, isJSWhite)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			f := 0.0
			for _, ch := range s[2:] {
				d := digitVal(ch)
				if d < 0 || d >= base {
					return math.NaN()
				}
				f = f*float64(base) + float64(d)
			}
			return f
		}
	}
	body := s
	if body[0] == '+' || body[0] == '-' {
		body = body[1:]
	}
	if body == "Infinity" {
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	for _, ch := range body {
		if !(ch >= '0' && ch <= '9' || ch == '.' || ch == 'e' || ch == 'E' || ch == '+' || ch == '-') {
			return math.NaN()
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f
		}
		return math.NaN()
	}
	return f
}

func digitVal(ch rune) int {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0')
	case ch >= 'a' && ch <= 'z':
		return int(ch-'a') + 10
	case ch >= 'A' && ch <= 'Z':
		return int(ch-'A') + 10
	}
	return -1
}

// ---------------------------------------------------------------------------
// Objects

// get reads o[name]; an exception thrown by a getter is thrown from the
// enclosing binding. A nil object reads as undefined.
func get(o *js.Object, name string) js.Value {
	if o == nil {
		return js.Undefined
	}
	return must(o.Get(name))
}

// getv reads v[name] for an object value (undefined otherwise).
func getv(v js.Value, name string) js.Value { return get(v.Object(), name) }

// protoOf returns [[GetPrototypeOf]]() (nil for null).
func protoOf(o *js.Object) *js.Object { return must(o.Prototype()) }

// keysOf returns Object.keys(o).
func keysOf(o *js.Object) []string { return must(o.Keys()) }

func propFlags(writable, configurable, enumerable bool) js.PropFlags {
	var f js.PropFlags
	if writable {
		f |= js.Writable
	}
	if configurable {
		f |= js.Configurable
	}
	if enumerable {
		f |= js.Enumerable
	}
	return f
}

// defineData defines an own data property.
func defineData(o *js.Object, name string, v js.Value, writable, configurable, enumerable bool) error {
	return o.DefineValue(o.Runtime().Atom(name), v, propFlags(writable, configurable, enumerable))
}

// defineDataAtom defines an own data property with an atom (symbol) key.
func defineDataAtom(o *js.Object, key js.Atom, v js.Value, writable, configurable, enumerable bool) error {
	return o.DefineValue(key, v, propFlags(writable, configurable, enumerable))
}

// defineAccessorProp defines an own accessor property from function values
// (undefined/null: absent).
func defineAccessorProp(o *js.Object, name string, getter, setter js.Value, configurable, enumerable bool) error {
	return o.DefineAccessor(o.Runtime().Atom(name), getter.Object(), setter.Object(), propFlags(false, configurable, enumerable))
}

// sameObj reports whether v is the object o.
func sameObj(v js.Value, o *js.Object) bool { return o != nil && v.Object() == o }

// isNullish reports undefined or null.
func isNullish(v js.Value) bool { return v.IsNullish() }

// ---------------------------------------------------------------------------
// Creating values

// newFn creates a native function in realm re; *hostThrow panics inside f
// become exceptions.
func newFn(re *js.Realm, name string, f js.Func) js.Value {
	return re.NewFunction(name, 0, guardFn(f)).Value()
}

// newArray creates an array of values.
func newArray(re *js.Realm, vals []js.Value) *js.Object { return re.NewArray(vals...) }

// strArray creates an array of strings.
func strArray(re *js.Realm, items []string) *js.Object {
	vals := make([]js.Value, len(items))
	for i, s := range items {
		vals[i] = js.Str(s)
	}
	return re.NewArrayOf(vals)
}

// toValue converts a Go value: primitives, values, objects, native
// functions, slices and string-keyed maps of those (recursively). Other
// types panic, so that a missed conversion fails loudly.
func toValue(re *js.Realm, x any) js.Value {
	switch v := x.(type) {
	case nil:
		return js.Null
	case js.Value:
		return v
	case *js.Object:
		return js.ObjectValue(v)
	case string:
		return js.Str(v)
	case bool:
		return js.Bool(v)
	case int:
		return js.Int(int64(v))
	case int32:
		return js.Int(int64(v))
	case int64:
		return js.Int(v)
	case uint32:
		return js.Int(int64(v))
	case uint64:
		return js.Number(float64(v))
	case float32:
		return js.Number(float64(v))
	case float64:
		return js.Number(v)
	case js.Func:
		return newFn(re, "", v)
	case func(*js.Call) (js.Value, error):
		return newFn(re, "", v)
	case []js.Value:
		return re.NewArray(v...).Value()
	case []string:
		return strArray(re, v).Value()
	case []int:
		vals := make([]js.Value, len(v))
		for i, n := range v {
			vals[i] = js.Int(int64(n))
		}
		return re.NewArrayOf(vals).Value()
	case []float64:
		vals := make([]js.Value, len(v))
		for i, n := range v {
			vals[i] = js.Number(n)
		}
		return re.NewArrayOf(vals).Value()
	case []any:
		vals := make([]js.Value, len(v))
		for i, e := range v {
			vals[i] = toValue(re, e)
		}
		return re.NewArrayOf(vals).Value()
	case []map[string]any:
		vals := make([]js.Value, len(v))
		for i, e := range v {
			vals[i] = toValue(re, e)
		}
		return re.NewArrayOf(vals).Value()
	case map[string]any:
		o := re.NewObject()
		for _, k := range sortedKeys(v) {
			_ = o.Set(k, toValue(re, v[k]))
		}
		return o.Value()
	case map[string]string:
		o := re.NewObject()
		for _, k := range sortedKeys(v) {
			_ = o.Set(k, js.Str(v[k]))
		}
		return o.Value()
	case error:
		return re.NewError(js.KindError, v.Error()).Value()
	}
	panic(fmt.Sprintf("toValue: unsupported Go type %T", x))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// insertion order is lost in Go maps; sort for determinism
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// exportValue converts a value to Go like the old engine's Export: nil,
// bool, int64 (integral numbers), float64, string, []any (arrays),
// map[string]any (other objects, enumerable own properties), or the
// *js.Object for functions.
func exportValue(v js.Value) any {
	switch v.Kind() {
	case js.KindUndefined, js.KindNull:
		return nil
	case js.KindBool:
		return v.BoolValue()
	case js.KindNumber:
		f := v.Float()
		if f == math.Trunc(f) && math.Abs(f) < 1<<53 && !(f == 0 && math.Signbit(f)) {
			return int64(f)
		}
		return f
	case js.KindString:
		s, _ := v.AsString()
		return s
	case js.KindObject:
		o := v.Object()
		if o.IsCallable() {
			return o
		}
		if o.IsArray() {
			els := must(o.Elements())
			out := make([]any, len(els))
			for i, e := range els {
				out[i] = exportValue(e)
			}
			return out
		}
		m := map[string]any{}
		for _, k := range keysOf(o) {
			m[k] = exportValue(get(o, k))
		}
		return m
	}
	return v.String()
}

// exportStrings converts an array-like of strings (ToString of each item).
func exportStrings(v js.Value) []string {
	o := v.Object()
	if o == nil {
		return nil
	}
	els := must(o.Elements())
	out := make([]string, len(els))
	for i, e := range els {
		out[i] = toStr(e)
	}
	return out
}

// asObj returns v as an object (the old `v.(*goja.Object)` with ok).
func asObj(v js.Value) (*js.Object, bool) {
	o := v.Object()
	return o, o != nil
}

// newTypeError creates a TypeError object of realm re.
func newTypeError(re *js.Realm, format string, args ...any) js.Value {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	return re.NewError(js.KindTypeError, msg).Value()
}

// promiseState returns the state of a promise object.
func promiseState(p *js.Object) js.PromiseState {
	s, _ := p.PromiseState()
	return s
}

// promiseResult returns the fulfillment value or rejection reason.
func promiseResult(p *js.Object) js.Value {
	_, v := p.PromiseState()
	return v
}
