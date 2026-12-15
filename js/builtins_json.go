package js

import (
	"math"
	"strconv"
)

// JSON object (§25.5).

func (r *Runtime) initJSON() {
	j := r.newObjectProto(r.objectProto, classObject)
	r.setOwn(r.global, r.atoms.internGo("JSON"), objVal(j), propHidden)
	r.setOwn(j, symToStringTag, StringValue("JSON"), propConfigurable)
	r.defineFunc(j, "parse", 2, func(r *Runtime, this Value, args []Value) Value {
		text := r.toString(arg(args, 0))
		p := &jsonParser{r: r, s: text.U16()}
		p.skipWS()
		v := p.parseValue()
		p.skipWS()
		if p.i < len(p.s) {
			p.fail()
		}
		reviver := arg(args, 1)
		if reviver.isCallable() {
			root := r.NewObject()
			r.createDataPropertyOrThrow(root, r.atoms.internGo(""), v)
			return r.internalizeJSONProperty(root, r.atoms.internGo(""), reviver)
		}
		return v
	})
	r.defineFunc(j, "stringify", 3, func(r *Runtime, this Value, args []Value) Value {
		s, ok := r.jsonStringify(arg(args, 0), arg(args, 1), arg(args, 2))
		if !ok {
			return Undefined
		}
		return strVal(s)
	})
	r.defineFunc(j, "isRawJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.k == KindObject && v.obj().internal == rawJSONTag)
	})
	r.defineFunc(j, "rawJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		s := r.toString(arg(args, 0))
		if s.Len() == 0 {
			panic(r.newSyntaxError("invalid raw JSON text"))
		}
		c0, c1 := s.At(0), s.At(s.Len()-1)
		if c0 == 9 || c0 == 10 || c0 == 13 || c0 == 32 || c1 == 9 || c1 == 10 || c1 == 13 || c1 == 32 {
			panic(r.newSyntaxError("invalid raw JSON text"))
		}
		p := &jsonParser{r: r, s: s.U16()}
		v := p.parseValue()
		if p.i < len(p.s) || v.k == KindObject {
			panic(r.newSyntaxError("invalid raw JSON text"))
		}
		o := r.newObjectProto(nil, classObject)
		o.internal = rawJSONTag
		r.createDataPropertyOrThrow(o, r.atoms.internGo("rawJSON"), strVal(s))
		r.setIntegrityLevel(o, true)
		return objVal(o)
	})
}

type rawJSONMarker struct{}

var rawJSONTag = &rawJSONMarker{}

type jsonParser struct {
	r     *Runtime
	s     []uint16
	i     int
	depth int
}

func (p *jsonParser) fail() {
	if p.i >= len(p.s) {
		panic(p.r.newSyntaxError("Unexpected end of JSON input"))
	}
	c := p.s[p.i]
	tok := string(rune(c))
	if c == '"' {
		panic(p.r.newSyntaxError("Unexpected string in JSON at position %d", p.i))
	}
	if c >= '0' && c <= '9' || c == '-' {
		panic(p.r.newSyntaxError("Unexpected number in JSON at position %d", p.i))
	}
	panic(p.r.newSyntaxError("Unexpected token %s in JSON at position %d", tok, p.i))
}

func (p *jsonParser) skipWS() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *jsonParser) parseValue() Value {
	if p.i >= len(p.s) {
		p.fail()
	}
	switch c := p.s[p.i]; {
	case c == '{':
		p.depth++
		if p.depth > 1000 {
			panic(p.r.newRangeError("Maximum call stack size exceeded"))
		}
		p.i++
		o := p.r.NewObject()
		p.skipWS()
		if p.i < len(p.s) && p.s[p.i] == '}' {
			p.i++
			p.depth--
			return objVal(o)
		}
		for {
			p.skipWS()
			if p.i >= len(p.s) || p.s[p.i] != '"' {
				p.fail()
			}
			k := p.parseString()
			p.skipWS()
			if p.i >= len(p.s) || p.s[p.i] != ':' {
				p.fail()
			}
			p.i++
			p.skipWS()
			v := p.parseValue()
			key := p.r.atoms.intern(k)
			if key == atomProto {
				p.r.createDataProperty(o, key, v)
			} else {
				p.r.createDataProperty(o, key, v)
			}
			p.skipWS()
			if p.i >= len(p.s) {
				p.fail()
			}
			if p.s[p.i] == ',' {
				p.i++
				continue
			}
			if p.s[p.i] == '}' {
				p.i++
				p.depth--
				return objVal(o)
			}
			p.fail()
		}
	case c == '[':
		p.depth++
		if p.depth > 1000 {
			panic(p.r.newRangeError("Maximum call stack size exceeded"))
		}
		p.i++
		var vals []Value
		p.skipWS()
		if p.i < len(p.s) && p.s[p.i] == ']' {
			p.i++
			p.depth--
			return objVal(p.r.newArrayFrom([]Value{}))
		}
		for {
			p.skipWS()
			vals = append(vals, p.parseValue())
			p.skipWS()
			if p.i >= len(p.s) {
				p.fail()
			}
			if p.s[p.i] == ',' {
				p.i++
				continue
			}
			if p.s[p.i] == ']' {
				p.i++
				p.depth--
				return objVal(p.r.newArrayFrom(vals))
			}
			p.fail()
		}
	case c == '"':
		return strVal(p.parseString())
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	case c == 't':
		if p.match("true") {
			return True
		}
	case c == 'f':
		if p.match("false") {
			return False
		}
	case c == 'n':
		if p.match("null") {
			return Null
		}
	}
	p.fail()
	return Undefined
}

func (p *jsonParser) match(w string) bool {
	if p.i+len(w) > len(p.s) {
		return false
	}
	for j := 0; j < len(w); j++ {
		if p.s[p.i+j] != uint16(w[j]) {
			return false
		}
	}
	p.i += len(w)
	return true
}

func (p *jsonParser) parseNumber() Value {
	start := p.i
	if p.s[p.i] == '-' {
		p.i++
	}
	digits := func() int {
		n := 0
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			n++
		}
		return n
	}
	if p.i < len(p.s) && p.s[p.i] == '0' {
		p.i++
	} else if digits() == 0 {
		p.fail()
	}
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		if digits() == 0 {
			p.fail()
		}
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		p.i++
		if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
			p.i++
		}
		if digits() == 0 {
			p.fail()
		}
	}
	b := make([]byte, p.i-start)
	for j := range b {
		b[j] = byte(p.s[start+j])
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			p.fail()
		}
	}
	return Number(f)
}

func (p *jsonParser) parseString() *String {
	p.i++ // opening quote
	start := p.i
	// fast path: no escapes
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '"' {
			s := newStringU16(append([]uint16(nil), p.s[start:p.i]...))
			p.i++
			return s
		}
		if c == '\\' || c < 0x20 {
			break
		}
		p.i++
	}
	u := append([]uint16(nil), p.s[start:p.i]...)
	for {
		if p.i >= len(p.s) {
			panic(p.r.newSyntaxError("Unterminated string in JSON at position %d", p.i))
		}
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return newStringU16(u)
		case c < 0x20:
			panic(p.r.newSyntaxError("Bad control character in string literal in JSON at position %d", p.i))
		case c == '\\':
			p.i++
			if p.i >= len(p.s) {
				p.fail()
			}
			e := p.s[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				u = append(u, e)
			case 'b':
				u = append(u, 8)
			case 'f':
				u = append(u, 12)
			case 'n':
				u = append(u, 10)
			case 'r':
				u = append(u, 13)
			case 't':
				u = append(u, 9)
			case 'u':
				if p.i+4 > len(p.s) {
					p.fail()
				}
				var v uint16
				for j := 0; j < 4; j++ {
					c := p.s[p.i+j]
					d := 99
					if c < 128 {
						d = digitVal(byte(c))
					}
					if d >= 16 {
						p.i += j
						panic(p.r.newSyntaxError("Bad Unicode escape in JSON at position %d", p.i))
					}
					v = v<<4 | uint16(d)
				}
				p.i += 4
				u = append(u, v)
			default:
				p.i--
				panic(p.r.newSyntaxError("Bad escaped character in JSON at position %d", p.i))
			}
		default:
			u = append(u, c)
			p.i++
		}
	}
}

// internalizeJSONProperty implements §25.5.1.1 InternalizeJSONProperty.
func (r *Runtime) internalizeJSONProperty(holder *Object, name Atom, reviver Value) Value {
	val := r.get(holder, name, objVal(holder))
	if val.k == KindObject {
		o := val.obj()
		if r.isArray(val) {
			n := r.lengthOf(o)
			for i := int64(0); i < n; i++ {
				k := r.keyOf(i)
				nv := r.internalizeJSONProperty(o, k, reviver)
				if nv.k == KindUndefined {
					r.deleteProperty(o, k)
				} else {
					r.createDataProperty(o, k, nv)
				}
			}
		} else {
			for _, k := range r.enumerableOwnKeys(o) {
				nv := r.internalizeJSONProperty(o, k, reviver)
				if nv.k == KindUndefined {
					r.deleteProperty(o, k)
				} else {
					r.createDataProperty(o, k, nv)
				}
			}
		}
	}
	return r.call(reviver, objVal(holder), r.atoms.toValue(name), val)
}

// enumerableOwnKeys returns the enumerable own string keys of o.
func (r *Runtime) enumerableOwnKeys(o *Object) []Atom {
	var res []Atom
	for _, k := range r.ownPropertyKeys(o) {
		if r.atoms.isSymbol(k) {
			continue
		}
		d, ok := r.getOwnProperty(o, k)
		if ok && d.Enumerable {
			res = append(res, k)
		}
	}
	return res
}

type jsonState struct {
	replacer Value
	propList []Atom
	hasList  bool
	gap      *String
	indent   *String
	stack    []*Object
	b        stringBuilder
}

// jsonStringify implements §25.5.2 JSON.stringify.
func (r *Runtime) jsonStringify(value, replacer, space Value) (*String, bool) {
	st := &jsonState{gap: emptyString, indent: emptyString}
	if replacer.k == KindObject {
		if replacer.isCallable() {
			st.replacer = replacer
		} else if r.isArray(replacer) {
			st.hasList = true
			seen := map[Atom]bool{}
			ro := replacer.obj()
			n := r.lengthOf(ro)
			for i := int64(0); i < n; i++ {
				v := r.getIdx(ro, i)
				var item *String
				switch v.k {
				case KindString:
					item = v.str()
				case KindNumber:
					item = r.toString(v)
				case KindObject:
					if c := v.obj().class; c == classString || c == classNumber {
						item = r.toString(v)
					}
				}
				if item != nil {
					a := r.atoms.intern(item)
					if !seen[a] {
						seen[a] = true
						st.propList = append(st.propList, a)
					}
				}
			}
		}
	}
	if space.k == KindObject {
		switch space.obj().class {
		case classNumber:
			space = Number(r.toNumber(space))
		case classString:
			space = strVal(r.toString(space))
		}
	}
	switch space.k {
	case KindNumber:
		n := math.Min(10, r.toIntegerOrInfinity(space))
		if n >= 1 {
			st.gap = asciiString("          "[:int(n)])
		}
	case KindString:
		s := space.str()
		if s.Len() > 10 {
			s = s.Substring(0, 10)
		}
		s.flatten()
		st.gap = s
	}
	wrapper := r.NewObject()
	r.createDataPropertyOrThrow(wrapper, r.atoms.internGo(""), value)
	if !r.serializeJSONProperty(st, r.atoms.internGo(""), wrapper) {
		return nil, false
	}
	return st.b.String(), true
}

// serializeJSONProperty implements §25.5.2.2 SerializeJSONProperty; it
// returns false when the value is undefined (not serializable).
func (r *Runtime) serializeJSONProperty(st *jsonState, key Atom, holder *Object) bool {
	value := r.get(holder, key, objVal(holder))
	return r.serializeJSONValue(st, key, holder, value)
}

func (r *Runtime) serializeJSONValue(st *jsonState, key Atom, holder *Object, value Value) bool {
	if value.k == KindObject || value.k == KindBigInt {
		toJSON := r.getV(value, r.atoms.internGo("toJSON"))
		if toJSON.isCallable() {
			value = r.call(toJSON, value, r.atoms.toValue(key))
		}
	}
	if st.replacer.k != KindUndefined {
		value = r.call(st.replacer, objVal(holder), r.atoms.toValue(key), value)
	}
	if value.k == KindObject {
		o := value.obj()
		switch o.class {
		case classNumber:
			value = Number(r.toNumber(value))
		case classString:
			value = strVal(r.toString(value))
		case classBoolean:
			value = o.internal.(Value)
		case classBigInt:
			value = o.internal.(Value)
		}
		if o.internal == rawJSONTag {
			st.b.writeString(r.toString(r.get(o, r.atoms.internGo("rawJSON"), value)))
			return true
		}
	}
	switch value.k {
	case KindNull:
		st.b.writeASCII("null")
		return true
	case KindBool:
		if value.n != 0 {
			st.b.writeASCII("true")
		} else {
			st.b.writeASCII("false")
		}
		return true
	case KindString:
		quoteJSONString(&st.b, value.str())
		return true
	case KindNumber:
		if math.IsNaN(value.n) || math.IsInf(value.n, 0) {
			st.b.writeASCII("null")
		} else {
			st.b.writeString(r.numberToString(value.n))
		}
		return true
	case KindBigInt:
		panic(r.newTypeError("BigInt value can't be serialized in JSON"))
	case KindObject:
		if value.isCallable() {
			return false
		}
		if r.isArray(value) {
			r.serializeJSONArray(st, value.obj())
		} else {
			r.serializeJSONObject(st, value.obj())
		}
		return true
	}
	return false
}

func quoteJSONString(b *stringBuilder, s *String) {
	const hex = "0123456789abcdef"
	b.writeUnit('"')
	n := s.Len()
	s.flatten()
	for i := 0; i < n; i++ {
		c := s.At(i)
		switch c {
		case '"':
			b.writeASCII("\\\"")
		case '\\':
			b.writeASCII("\\\\")
		case '\b':
			b.writeASCII("\\b")
		case '\f':
			b.writeASCII("\\f")
		case '\n':
			b.writeASCII("\\n")
		case '\r':
			b.writeASCII("\\r")
		case '\t':
			b.writeASCII("\\t")
		default:
			if c < 0x20 {
				b.writeASCII("\\u00")
				b.writeUnit(uint16(hex[c>>4]))
				b.writeUnit(uint16(hex[c&15]))
			} else if c >= 0xd800 && c <= 0xdfff {
				// lone surrogates are escaped
				if c <= 0xdbff && i+1 < n && s.At(i+1) >= 0xdc00 && s.At(i+1) <= 0xdfff {
					b.writeUnit(c)
					b.writeUnit(s.At(i + 1))
					i++
				} else {
					b.writeASCII("\\u")
					for sh := 12; sh >= 0; sh -= 4 {
						b.writeUnit(uint16(hex[(c>>sh)&15]))
					}
				}
			} else {
				b.writeUnit(c)
			}
		}
	}
	b.writeUnit('"')
}

func (r *Runtime) jsonCheckCycle(st *jsonState, o *Object) {
	for _, x := range st.stack {
		if x == o {
			panic(r.newTypeError("circular reference"))
		}
	}
	if len(st.stack) > 1000 || len(r.frames)+len(st.stack) > r.maxDepth {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	st.stack = append(st.stack, o)
}

func (r *Runtime) serializeJSONObject(st *jsonState, o *Object) {
	r.jsonCheckCycle(st, o)
	stepback := st.indent
	st.indent = concatStrings(st.indent, st.gap)
	var keys []Atom
	if st.hasList {
		keys = st.propList
	} else {
		keys = r.enumerableOwnKeys(o)
	}
	st.b.writeUnit('{')
	first := true
	for _, k := range keys {
		mark := st.b.len()
		if !first {
			st.b.writeUnit(',')
		}
		if st.gap.Len() > 0 {
			st.b.writeUnit('\n')
			st.b.writeString(st.indent)
		}
		quoteJSONString(&st.b, r.atoms.toString(k))
		st.b.writeUnit(':')
		if st.gap.Len() > 0 {
			st.b.writeUnit(' ')
		}
		if !r.serializeJSONProperty(st, k, o) {
			st.b.truncate(mark)
			continue
		}
		first = false
	}
	if !first && st.gap.Len() > 0 {
		st.b.writeUnit('\n')
		st.b.writeString(stepback)
	}
	st.b.writeUnit('}')
	st.stack = st.stack[:len(st.stack)-1]
	st.indent = stepback
}

func (r *Runtime) serializeJSONArray(st *jsonState, o *Object) {
	r.jsonCheckCycle(st, o)
	stepback := st.indent
	st.indent = concatStrings(st.indent, st.gap)
	n := r.lengthOf(o)
	st.b.writeUnit('[')
	for i := int64(0); i < n; i++ {
		if i > 0 {
			st.b.writeUnit(',')
		}
		if st.gap.Len() > 0 {
			st.b.writeUnit('\n')
			st.b.writeString(st.indent)
		}
		if !r.serializeJSONProperty(st, r.keyOf(i), o) {
			st.b.writeASCII("null")
		}
	}
	if n > 0 && st.gap.Len() > 0 {
		st.b.writeUnit('\n')
		st.b.writeString(stepback)
	}
	st.b.writeUnit(']')
	st.stack = st.stack[:len(st.stack)-1]
	st.indent = stepback
}
