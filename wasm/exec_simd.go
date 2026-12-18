package wasm

import (
	"encoding/binary"
	"math"
	"math/bits"
)

// The vector instructions (prefix 0xfd). A v128 takes two slots, its low
// half first; here it is 16 bytes in the memory's order.

type vec [16]byte

var le = binary.LittleEndian

func vget(r []uint64, i uint32) (v vec) {
	le.PutUint64(v[:8], r[i])
	le.PutUint64(v[8:], r[i+1])
	return
}

func vset(r []uint64, i uint32, v vec) {
	r[i], r[i+1] = le.Uint64(v[:8]), le.Uint64(v[8:])
}

func (v *vec) u16(i int) uint16        { return le.Uint16(v[2*i:]) }
func (v *vec) u32(i int) uint32        { return le.Uint32(v[4*i:]) }
func (v *vec) u64(i int) uint64        { return le.Uint64(v[8*i:]) }
func (v *vec) set16(i int, x uint16)   { le.PutUint16(v[2*i:], x) }
func (v *vec) set32(i int, x uint32)   { le.PutUint32(v[4*i:], x) }
func (v *vec) set64(i int, x uint64)   { le.PutUint64(v[8*i:], x) }
func (v *vec) f32(i int) float32       { return math.Float32frombits(v.u32(i)) }
func (v *vec) f64(i int) float64       { return math.Float64frombits(v.u64(i)) }
func (v *vec) setf32(i int, x float32) { v.set32(i, math.Float32bits(x)) }
func (v *vec) setf64(i int, x float64) { v.set64(i, math.Float64bits(x)) }

func mask8(b bool) uint8 {
	if b {
		return 0xff
	}
	return 0
}

func mask16(b bool) uint16 {
	if b {
		return 0xffff
	}
	return 0
}

func mask32(b bool) uint32 {
	if b {
		return 0xffffffff
	}
	return 0
}

func mask64(b bool) uint64 {
	if b {
		return ^uint64(0)
	}
	return 0
}

func bin8(a, b vec, f func(x, y uint8) uint8) (o vec) {
	for i := range 16 {
		o[i] = f(a[i], b[i])
	}
	return
}

func bin16(a, b vec, f func(x, y uint16) uint16) (o vec) {
	for i := range 8 {
		o.set16(i, f(a.u16(i), b.u16(i)))
	}
	return
}

func bin32(a, b vec, f func(x, y uint32) uint32) (o vec) {
	for i := range 4 {
		o.set32(i, f(a.u32(i), b.u32(i)))
	}
	return
}

func bin64(a, b vec, f func(x, y uint64) uint64) (o vec) {
	for i := range 2 {
		o.set64(i, f(a.u64(i), b.u64(i)))
	}
	return
}

func binF32(a, b vec, f func(x, y float32) float32) (o vec) {
	for i := range 4 {
		o.setf32(i, f(a.f32(i), b.f32(i)))
	}
	return
}

func binF64(a, b vec, f func(x, y float64) float64) (o vec) {
	for i := range 2 {
		o.setf64(i, f(a.f64(i), b.f64(i)))
	}
	return
}

func cmpF32(a, b vec, f func(x, y float32) bool) (o vec) {
	for i := range 4 {
		o.set32(i, mask32(f(a.f32(i), b.f32(i))))
	}
	return
}

func cmpF64(a, b vec, f func(x, y float64) bool) (o vec) {
	for i := range 2 {
		o.set64(i, mask64(f(a.f64(i), b.f64(i))))
	}
	return
}

func unF32(a vec, f func(x float32) float32) (o vec) {
	for i := range 4 {
		o.setf32(i, f(a.f32(i)))
	}
	return
}

func unF64(a vec, f func(x float64) float64) (o vec) {
	for i := range 2 {
		o.setf64(i, f(a.f64(i)))
	}
	return
}

func sat8s(x int32) uint8 {
	return uint8(int8(max(min(x, 127), -128)))
}

func sat8u(x int32) uint8 { return uint8(max(min(x, 255), 0)) }

func sat16s(x int32) uint16 { return uint16(int16(max(min(x, 32767), -32768))) }

func sat16u(x int32) uint16 { return uint16(max(min(x, 65535), 0)) }

func f32round(f func(float64) float64) func(float32) float32 {
	return func(x float32) float32 { return float32(f(float64(x))) }
}

// simdLoadSize is how many bytes each load reads.
func simdLoad(sub uint16, mem []byte, ea uint64) (vec, bool) {
	var v vec
	switch sub {
	case 0x00:
		if ea+16 > uint64(len(mem)) {
			return v, false
		}
		copy(v[:], mem[ea:ea+16])
	case 0x01, 0x02, 0x03, 0x04, 0x05, 0x06:
		if ea+8 > uint64(len(mem)) {
			return v, false
		}
		src := mem[ea : ea+8]
		switch sub {
		case 0x01:
			for i := range 8 {
				v.set16(i, uint16(int16(int8(src[i]))))
			}
		case 0x02:
			for i := range 8 {
				v.set16(i, uint16(src[i]))
			}
		case 0x03:
			for i := range 4 {
				v.set32(i, uint32(int32(int16(le.Uint16(src[2*i:])))))
			}
		case 0x04:
			for i := range 4 {
				v.set32(i, uint32(le.Uint16(src[2*i:])))
			}
		case 0x05:
			for i := range 2 {
				v.set64(i, uint64(int64(int32(le.Uint32(src[4*i:])))))
			}
		case 0x06:
			for i := range 2 {
				v.set64(i, uint64(le.Uint32(src[4*i:])))
			}
		}
	case 0x07:
		if ea >= uint64(len(mem)) {
			return v, false
		}
		for i := range 16 {
			v[i] = mem[ea]
		}
	case 0x08:
		if ea+2 > uint64(len(mem)) {
			return v, false
		}
		x := le.Uint16(mem[ea:])
		for i := range 8 {
			v.set16(i, x)
		}
	case 0x09, 0x5c:
		if ea+4 > uint64(len(mem)) {
			return v, false
		}
		x := le.Uint32(mem[ea:])
		if sub == 0x5c {
			v.set32(0, x)
		} else {
			for i := range 4 {
				v.set32(i, x)
			}
		}
	case 0x0a, 0x5d:
		if ea+8 > uint64(len(mem)) {
			return v, false
		}
		x := le.Uint64(mem[ea:])
		v.set64(0, x)
		if sub == 0x0a {
			v.set64(1, x)
		}
	}
	return v, true
}

func simd(in *instr, r []uint64, mem []byte, fn *funcCode) TrapCode {
	sub := in.op - opSIMD
	switch {
	case sub <= 0x0a || sub == 0x5c || sub == 0x5d:
		v, ok := simdLoad(sub, mem, uint64(uint32(r[in.b]))+in.imm)
		if !ok {
			return TrapMemoryOutOfBounds
		}
		vset(r, in.a, v)
		return noTrap
	case sub == 0x0b:
		ea := uint64(uint32(r[in.b])) + in.imm
		if ea+16 > uint64(len(mem)) {
			return TrapMemoryOutOfBounds
		}
		v := vget(r, in.c)
		copy(mem[ea:], v[:])
		return noTrap
	case sub >= 0x54 && sub <= 0x5b:
		size := uint64(1) << ((sub - 0x54) & 3)
		lane := int(in.imm >> 32)
		ea := uint64(uint32(r[in.b])) + uint64(uint32(in.imm))
		if ea+size > uint64(len(mem)) {
			return TrapMemoryOutOfBounds
		}
		v := vget(r, in.c)
		at := lane * int(size)
		if sub <= 0x57 {
			copy(v[at:at+int(size)], mem[ea:])
			vset(r, in.a, v)
		} else {
			copy(mem[ea:ea+size], v[at:at+int(size)])
		}
		return noTrap
	}
	switch sub {
	case 0x0d: // i8x16.shuffle
		a, b := vget(r, in.b), vget(r, in.c)
		var lanes vec
		le.PutUint64(lanes[:8], fn.consts[in.imm])
		le.PutUint64(lanes[8:], fn.consts[in.imm+1])
		var o vec
		for i, l := range lanes {
			if l < 16 {
				o[i] = a[l]
			} else {
				o[i] = b[l-16]
			}
		}
		vset(r, in.a, o)
	case 0x0e: // i8x16.swizzle
		a, b := vget(r, in.b), vget(r, in.c)
		var o vec
		for i, l := range b {
			if l < 16 {
				o[i] = a[l]
			}
		}
		vset(r, in.a, o)
	case 0x0f:
		var o vec
		for i := range o {
			o[i] = byte(r[in.b])
		}
		vset(r, in.a, o)
	case 0x10:
		var o vec
		for i := range 8 {
			o.set16(i, uint16(r[in.b]))
		}
		vset(r, in.a, o)
	case 0x11, 0x13:
		var o vec
		for i := range 4 {
			o.set32(i, uint32(r[in.b]))
		}
		vset(r, in.a, o)
	case 0x12, 0x14:
		r[in.a], r[in.a+1] = r[in.b], r[in.b]
	case 0x15: // i8x16.extract_lane_s
		v := vget(r, in.b)
		r[in.a] = uint64(uint32(int32(int8(v[in.imm]))))
	case 0x16:
		v := vget(r, in.b)
		r[in.a] = uint64(v[in.imm])
	case 0x17:
		v := vget(r, in.b)
		v[in.imm] = byte(r[in.c])
		vset(r, in.a, v)
	case 0x18:
		v := vget(r, in.b)
		r[in.a] = uint64(uint32(int32(int16(v.u16(int(in.imm))))))
	case 0x19:
		v := vget(r, in.b)
		r[in.a] = uint64(v.u16(int(in.imm)))
	case 0x1a:
		v := vget(r, in.b)
		v.set16(int(in.imm), uint16(r[in.c]))
		vset(r, in.a, v)
	case 0x1b, 0x1f:
		v := vget(r, in.b)
		r[in.a] = uint64(v.u32(int(in.imm)))
	case 0x1c, 0x20:
		v := vget(r, in.b)
		v.set32(int(in.imm), uint32(r[in.c]))
		vset(r, in.a, v)
	case 0x1d, 0x21:
		r[in.a] = r[in.b+uint32(in.imm)]
	case 0x1e, 0x22:
		lo, hi := r[in.b], r[in.b+1]
		if in.imm == 0 {
			lo = r[in.c]
		} else {
			hi = r[in.c]
		}
		r[in.a], r[in.a+1] = lo, hi
	case 0x4d: // v128.not
		r[in.a], r[in.a+1] = ^r[in.b], ^r[in.b+1]
	case 0x4e:
		r[in.a], r[in.a+1] = r[in.b]&r[in.c], r[in.b+1]&r[in.c+1]
	case 0x4f:
		r[in.a], r[in.a+1] = r[in.b]&^r[in.c], r[in.b+1]&^r[in.c+1]
	case 0x50:
		r[in.a], r[in.a+1] = r[in.b]|r[in.c], r[in.b+1]|r[in.c+1]
	case 0x51:
		r[in.a], r[in.a+1] = r[in.b]^r[in.c], r[in.b+1]^r[in.c+1]
	case 0x52: // v128.bitselect
		m := uint32(in.imm)
		lo := r[in.b]&r[m] | r[in.c]&^r[m]
		hi := r[in.b+1]&r[m+1] | r[in.c+1]&^r[m+1]
		r[in.a], r[in.a+1] = lo, hi
	case 0x53: // v128.any_true
		r[in.a] = b2u(r[in.b]|r[in.b+1] != 0)
	case 0x5e: // f32x4.demote_f64x2_zero
		a := vget(r, in.b)
		var o vec
		o.setf32(0, float32(a.f64(0)))
		o.setf32(1, float32(a.f64(1)))
		vset(r, in.a, o)
	case 0x5f: // f64x2.promote_low_f32x4
		a := vget(r, in.b)
		var o vec
		o.setf64(0, float64(a.f32(0)))
		o.setf64(1, float64(a.f32(1)))
		vset(r, in.a, o)
	default:
		o, test, isTest := simdLanes(sub, vget(r, in.b), r, in)
		if isTest {
			r[in.a] = test
		} else {
			vset(r, in.a, o)
		}
	}
	return noTrap
}

// simdLanes runs the lane-wise instructions; isTest for those whose result
// is an i32 (test).
func simdLanes(sub uint16, a vec, r []uint64, in *instr) (o vec, test uint64, isTest bool) {
	b := func() vec { return vget(r, in.c) }
	shift := func(n uint64) uint64 { return r[in.c] & (n - 1) }
	switch sub {
	// comparisons
	case 0x23:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x == y) }), 0, false
	case 0x24:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x != y) }), 0, false
	case 0x25:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(int8(x) < int8(y)) }), 0, false
	case 0x26:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x < y) }), 0, false
	case 0x27:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(int8(x) > int8(y)) }), 0, false
	case 0x28:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x > y) }), 0, false
	case 0x29:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(int8(x) <= int8(y)) }), 0, false
	case 0x2a:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x <= y) }), 0, false
	case 0x2b:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(int8(x) >= int8(y)) }), 0, false
	case 0x2c:
		return bin8(a, b(), func(x, y uint8) uint8 { return mask8(x >= y) }), 0, false
	case 0x2d:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x == y) }), 0, false
	case 0x2e:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x != y) }), 0, false
	case 0x2f:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(int16(x) < int16(y)) }), 0, false
	case 0x30:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x < y) }), 0, false
	case 0x31:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(int16(x) > int16(y)) }), 0, false
	case 0x32:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x > y) }), 0, false
	case 0x33:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(int16(x) <= int16(y)) }), 0, false
	case 0x34:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x <= y) }), 0, false
	case 0x35:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(int16(x) >= int16(y)) }), 0, false
	case 0x36:
		return bin16(a, b(), func(x, y uint16) uint16 { return mask16(x >= y) }), 0, false
	case 0x37:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x == y) }), 0, false
	case 0x38:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x != y) }), 0, false
	case 0x39:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(int32(x) < int32(y)) }), 0, false
	case 0x3a:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x < y) }), 0, false
	case 0x3b:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(int32(x) > int32(y)) }), 0, false
	case 0x3c:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x > y) }), 0, false
	case 0x3d:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(int32(x) <= int32(y)) }), 0, false
	case 0x3e:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x <= y) }), 0, false
	case 0x3f:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(int32(x) >= int32(y)) }), 0, false
	case 0x40:
		return bin32(a, b(), func(x, y uint32) uint32 { return mask32(x >= y) }), 0, false
	case 0x41:
		return cmpF32(a, b(), func(x, y float32) bool { return x == y }), 0, false
	case 0x42:
		return cmpF32(a, b(), func(x, y float32) bool { return x != y }), 0, false
	case 0x43:
		return cmpF32(a, b(), func(x, y float32) bool { return x < y }), 0, false
	case 0x44:
		return cmpF32(a, b(), func(x, y float32) bool { return x > y }), 0, false
	case 0x45:
		return cmpF32(a, b(), func(x, y float32) bool { return x <= y }), 0, false
	case 0x46:
		return cmpF32(a, b(), func(x, y float32) bool { return x >= y }), 0, false
	case 0x47:
		return cmpF64(a, b(), func(x, y float64) bool { return x == y }), 0, false
	case 0x48:
		return cmpF64(a, b(), func(x, y float64) bool { return x != y }), 0, false
	case 0x49:
		return cmpF64(a, b(), func(x, y float64) bool { return x < y }), 0, false
	case 0x4a:
		return cmpF64(a, b(), func(x, y float64) bool { return x > y }), 0, false
	case 0x4b:
		return cmpF64(a, b(), func(x, y float64) bool { return x <= y }), 0, false
	case 0x4c:
		return cmpF64(a, b(), func(x, y float64) bool { return x >= y }), 0, false

	// i8x16
	case 0x60:
		for i := range 16 {
			x := int8(a[i])
			if x < 0 {
				x = -x
			}
			o[i] = uint8(x)
		}
	case 0x61:
		for i := range 16 {
			o[i] = -a[i]
		}
	case 0x62:
		for i := range 16 {
			o[i] = uint8(bits.OnesCount8(a[i]))
		}
	case 0x63:
		t := uint64(1)
		for i := range 16 {
			if a[i] == 0 {
				t = 0
			}
		}
		return o, t, true
	case 0x64:
		var m uint64
		for i := range 16 {
			m |= uint64(a[i]>>7) << i
		}
		return o, m, true
	case 0x65, 0x66:
		bb := b()
		for i := range 8 {
			x, y := int32(int16(a.u16(i))), int32(int16(bb.u16(i)))
			if sub == 0x65 {
				o[i], o[i+8] = sat8s(x), sat8s(y)
			} else {
				o[i], o[i+8] = sat8u(x), sat8u(y)
			}
		}
	case 0x67:
		return unF32(a, f32round(math.Ceil)), 0, false
	case 0x68:
		return unF32(a, f32round(math.Floor)), 0, false
	case 0x69:
		return unF32(a, f32round(math.Trunc)), 0, false
	case 0x6a:
		return unF32(a, f32round(math.RoundToEven)), 0, false
	case 0x6b:
		n := shift(8)
		for i := range 16 {
			o[i] = a[i] << n
		}
	case 0x6c:
		n := shift(8)
		for i := range 16 {
			o[i] = uint8(int8(a[i]) >> n)
		}
	case 0x6d:
		n := shift(8)
		for i := range 16 {
			o[i] = a[i] >> n
		}
	case 0x6e:
		return bin8(a, b(), func(x, y uint8) uint8 { return x + y }), 0, false
	case 0x6f:
		return bin8(a, b(), func(x, y uint8) uint8 { return sat8s(int32(int8(x)) + int32(int8(y))) }), 0, false
	case 0x70:
		return bin8(a, b(), func(x, y uint8) uint8 { return sat8u(int32(x) + int32(y)) }), 0, false
	case 0x71:
		return bin8(a, b(), func(x, y uint8) uint8 { return x - y }), 0, false
	case 0x72:
		return bin8(a, b(), func(x, y uint8) uint8 { return sat8s(int32(int8(x)) - int32(int8(y))) }), 0, false
	case 0x73:
		return bin8(a, b(), func(x, y uint8) uint8 { return sat8u(int32(x) - int32(y)) }), 0, false
	case 0x74:
		return unF64(a, func(x float64) float64 { return round64(math.Ceil, x) }), 0, false
	case 0x75:
		return unF64(a, func(x float64) float64 { return round64(math.Floor, x) }), 0, false
	case 0x76:
		return bin8(a, b(), func(x, y uint8) uint8 { return uint8(min(int8(x), int8(y))) }), 0, false
	case 0x77:
		return bin8(a, b(), func(x, y uint8) uint8 { return min(x, y) }), 0, false
	case 0x78:
		return bin8(a, b(), func(x, y uint8) uint8 { return uint8(max(int8(x), int8(y))) }), 0, false
	case 0x79:
		return bin8(a, b(), func(x, y uint8) uint8 { return max(x, y) }), 0, false
	case 0x7a:
		return unF64(a, func(x float64) float64 { return round64(math.Trunc, x) }), 0, false
	case 0x7b:
		return bin8(a, b(), func(x, y uint8) uint8 { return uint8((uint16(x) + uint16(y) + 1) >> 1) }), 0, false
	case 0x7c, 0x7d: // i16x8.extadd_pairwise_i8x16_s/u
		for i := range 8 {
			if sub == 0x7c {
				o.set16(i, uint16(int16(int8(a[2*i]))+int16(int8(a[2*i+1]))))
			} else {
				o.set16(i, uint16(a[2*i])+uint16(a[2*i+1]))
			}
		}
	case 0x7e, 0x7f: // i32x4.extadd_pairwise_i16x8_s/u
		for i := range 4 {
			if sub == 0x7e {
				o.set32(i, uint32(int32(int16(a.u16(2*i)))+int32(int16(a.u16(2*i+1)))))
			} else {
				o.set32(i, uint32(a.u16(2*i))+uint32(a.u16(2*i+1)))
			}
		}

	// i16x8
	case 0x80:
		for i := range 8 {
			x := int16(a.u16(i))
			if x < 0 {
				x = -x
			}
			o.set16(i, uint16(x))
		}
	case 0x81:
		for i := range 8 {
			o.set16(i, -a.u16(i))
		}
	case 0x82: // q15mulr_sat_s
		return bin16(a, b(), func(x, y uint16) uint16 {
			return sat16s((int32(int16(x))*int32(int16(y)) + 0x4000) >> 15)
		}), 0, false
	case 0x83:
		t := uint64(1)
		for i := range 8 {
			if a.u16(i) == 0 {
				t = 0
			}
		}
		return o, t, true
	case 0x84:
		var m uint64
		for i := range 8 {
			m |= uint64(a.u16(i)>>15) << i
		}
		return o, m, true
	case 0x85, 0x86:
		bb := b()
		for i := range 4 {
			x, y := int32(a.u32(i)), int32(bb.u32(i))
			if sub == 0x85 {
				o.set16(i, sat16s(x))
				o.set16(i+4, sat16s(y))
			} else {
				o.set16(i, sat16u(x))
				o.set16(i+4, sat16u(y))
			}
		}
	case 0x87, 0x88, 0x89, 0x8a: // extend_low/high_i8x16_s/u
		off := 0
		if sub == 0x88 || sub == 0x8a {
			off = 8
		}
		for i := range 8 {
			if sub <= 0x88 {
				o.set16(i, uint16(int16(int8(a[off+i]))))
			} else {
				o.set16(i, uint16(a[off+i]))
			}
		}
	case 0x8b:
		n := shift(16)
		for i := range 8 {
			o.set16(i, a.u16(i)<<n)
		}
	case 0x8c:
		n := shift(16)
		for i := range 8 {
			o.set16(i, uint16(int16(a.u16(i))>>n))
		}
	case 0x8d:
		n := shift(16)
		for i := range 8 {
			o.set16(i, a.u16(i)>>n)
		}
	case 0x8e:
		return bin16(a, b(), func(x, y uint16) uint16 { return x + y }), 0, false
	case 0x8f:
		return bin16(a, b(), func(x, y uint16) uint16 { return sat16s(int32(int16(x)) + int32(int16(y))) }), 0, false
	case 0x90:
		return bin16(a, b(), func(x, y uint16) uint16 { return sat16u(int32(x) + int32(y)) }), 0, false
	case 0x91:
		return bin16(a, b(), func(x, y uint16) uint16 { return x - y }), 0, false
	case 0x92:
		return bin16(a, b(), func(x, y uint16) uint16 { return sat16s(int32(int16(x)) - int32(int16(y))) }), 0, false
	case 0x93:
		return bin16(a, b(), func(x, y uint16) uint16 { return sat16u(int32(x) - int32(y)) }), 0, false
	case 0x94:
		return unF64(a, func(x float64) float64 { return round64(math.RoundToEven, x) }), 0, false
	case 0x95:
		return bin16(a, b(), func(x, y uint16) uint16 { return x * y }), 0, false
	case 0x96:
		return bin16(a, b(), func(x, y uint16) uint16 { return uint16(min(int16(x), int16(y))) }), 0, false
	case 0x97:
		return bin16(a, b(), func(x, y uint16) uint16 { return min(x, y) }), 0, false
	case 0x98:
		return bin16(a, b(), func(x, y uint16) uint16 { return uint16(max(int16(x), int16(y))) }), 0, false
	case 0x99:
		return bin16(a, b(), func(x, y uint16) uint16 { return max(x, y) }), 0, false
	case 0x9b:
		return bin16(a, b(), func(x, y uint16) uint16 { return uint16((uint32(x) + uint32(y) + 1) >> 1) }), 0, false
	case 0x9c, 0x9d, 0x9e, 0x9f: // extmul_low/high_i8x16_s/u
		bb := b()
		off := 0
		if sub == 0x9d || sub == 0x9f {
			off = 8
		}
		for i := range 8 {
			if sub <= 0x9d {
				o.set16(i, uint16(int16(int8(a[off+i]))*int16(int8(bb[off+i]))))
			} else {
				o.set16(i, uint16(a[off+i])*uint16(bb[off+i]))
			}
		}

	// i32x4
	case 0xa0:
		for i := range 4 {
			x := int32(a.u32(i))
			if x < 0 {
				x = -x
			}
			o.set32(i, uint32(x))
		}
	case 0xa1:
		for i := range 4 {
			o.set32(i, -a.u32(i))
		}
	case 0xa3:
		t := uint64(1)
		for i := range 4 {
			if a.u32(i) == 0 {
				t = 0
			}
		}
		return o, t, true
	case 0xa4:
		var m uint64
		for i := range 4 {
			m |= uint64(a.u32(i)>>31) << i
		}
		return o, m, true
	case 0xa7, 0xa8, 0xa9, 0xaa:
		off := 0
		if sub == 0xa8 || sub == 0xaa {
			off = 4
		}
		for i := range 4 {
			if sub <= 0xa8 {
				o.set32(i, uint32(int32(int16(a.u16(off+i)))))
			} else {
				o.set32(i, uint32(a.u16(off+i)))
			}
		}
	case 0xab:
		n := shift(32)
		for i := range 4 {
			o.set32(i, a.u32(i)<<n)
		}
	case 0xac:
		n := shift(32)
		for i := range 4 {
			o.set32(i, uint32(int32(a.u32(i))>>n))
		}
	case 0xad:
		n := shift(32)
		for i := range 4 {
			o.set32(i, a.u32(i)>>n)
		}
	case 0xae:
		return bin32(a, b(), func(x, y uint32) uint32 { return x + y }), 0, false
	case 0xb1:
		return bin32(a, b(), func(x, y uint32) uint32 { return x - y }), 0, false
	case 0xb5:
		return bin32(a, b(), func(x, y uint32) uint32 { return x * y }), 0, false
	case 0xb6:
		return bin32(a, b(), func(x, y uint32) uint32 { return uint32(min(int32(x), int32(y))) }), 0, false
	case 0xb7:
		return bin32(a, b(), func(x, y uint32) uint32 { return min(x, y) }), 0, false
	case 0xb8:
		return bin32(a, b(), func(x, y uint32) uint32 { return uint32(max(int32(x), int32(y))) }), 0, false
	case 0xb9:
		return bin32(a, b(), func(x, y uint32) uint32 { return max(x, y) }), 0, false
	case 0xba: // i32x4.dot_i16x8_s
		bb := b()
		for i := range 4 {
			p := int32(int16(a.u16(2*i)))*int32(int16(bb.u16(2*i))) + int32(int16(a.u16(2*i+1)))*int32(int16(bb.u16(2*i+1)))
			o.set32(i, uint32(p))
		}
	case 0xbc, 0xbd, 0xbe, 0xbf: // i32x4.extmul_low/high_i16x8_s/u
		bb := b()
		off := 0
		if sub == 0xbd || sub == 0xbf {
			off = 4
		}
		for i := range 4 {
			if sub <= 0xbd {
				o.set32(i, uint32(int32(int16(a.u16(off+i)))*int32(int16(bb.u16(off+i)))))
			} else {
				o.set32(i, uint32(a.u16(off+i))*uint32(bb.u16(off+i)))
			}
		}

	// i64x2
	case 0xc0:
		for i := range 2 {
			x := int64(a.u64(i))
			if x < 0 {
				x = -x
			}
			o.set64(i, uint64(x))
		}
	case 0xc1:
		for i := range 2 {
			o.set64(i, -a.u64(i))
		}
	case 0xc3:
		return o, b2u(a.u64(0) != 0 && a.u64(1) != 0), true
	case 0xc4:
		return o, a.u64(0)>>63 | a.u64(1)>>63<<1, true
	case 0xc7, 0xc8, 0xc9, 0xca:
		off := 0
		if sub == 0xc8 || sub == 0xca {
			off = 2
		}
		for i := range 2 {
			if sub <= 0xc8 {
				o.set64(i, uint64(int64(int32(a.u32(off+i)))))
			} else {
				o.set64(i, uint64(a.u32(off+i)))
			}
		}
	case 0xcb:
		n := shift(64)
		for i := range 2 {
			o.set64(i, a.u64(i)<<n)
		}
	case 0xcc:
		n := shift(64)
		for i := range 2 {
			o.set64(i, uint64(int64(a.u64(i))>>n))
		}
	case 0xcd:
		n := shift(64)
		for i := range 2 {
			o.set64(i, a.u64(i)>>n)
		}
	case 0xce:
		return bin64(a, b(), func(x, y uint64) uint64 { return x + y }), 0, false
	case 0xd1:
		return bin64(a, b(), func(x, y uint64) uint64 { return x - y }), 0, false
	case 0xd5:
		return bin64(a, b(), func(x, y uint64) uint64 { return x * y }), 0, false
	case 0xd6:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(x == y) }), 0, false
	case 0xd7:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(x != y) }), 0, false
	case 0xd8:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(int64(x) < int64(y)) }), 0, false
	case 0xd9:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(int64(x) > int64(y)) }), 0, false
	case 0xda:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(int64(x) <= int64(y)) }), 0, false
	case 0xdb:
		return bin64(a, b(), func(x, y uint64) uint64 { return mask64(int64(x) >= int64(y)) }), 0, false
	case 0xdc, 0xdd, 0xde, 0xdf:
		bb := b()
		off := 0
		if sub == 0xdd || sub == 0xdf {
			off = 2
		}
		for i := range 2 {
			if sub <= 0xdd {
				o.set64(i, uint64(int64(int32(a.u32(off+i)))*int64(int32(bb.u32(off+i)))))
			} else {
				o.set64(i, uint64(a.u32(off+i))*uint64(bb.u32(off+i)))
			}
		}

	// f32x4
	case 0xe0:
		for i := range 4 {
			o.set32(i, a.u32(i)&^(1<<31))
		}
	case 0xe1:
		for i := range 4 {
			o.set32(i, a.u32(i)^(1<<31))
		}
	case 0xe3:
		return unF32(a, f32round(math.Sqrt)), 0, false
	case 0xe4:
		return binF32(a, b(), func(x, y float32) float32 { return x + y }), 0, false
	case 0xe5:
		return binF32(a, b(), func(x, y float32) float32 { return x - y }), 0, false
	case 0xe6:
		return binF32(a, b(), func(x, y float32) float32 { return x * y }), 0, false
	case 0xe7:
		return binF32(a, b(), func(x, y float32) float32 { return x / y }), 0, false
	case 0xe8:
		return binF32(a, b(), fmin32), 0, false
	case 0xe9:
		return binF32(a, b(), fmax32), 0, false
	case 0xea: // pmin
		bb := b()
		for i := range 4 {
			if bb.f32(i) < a.f32(i) {
				o.set32(i, bb.u32(i))
			} else {
				o.set32(i, a.u32(i))
			}
		}
	case 0xeb: // pmax
		bb := b()
		for i := range 4 {
			if a.f32(i) < bb.f32(i) {
				o.set32(i, bb.u32(i))
			} else {
				o.set32(i, a.u32(i))
			}
		}

	// f64x2
	case 0xec:
		for i := range 2 {
			o.set64(i, a.u64(i)&^(1<<63))
		}
	case 0xed:
		for i := range 2 {
			o.set64(i, a.u64(i)^(1<<63))
		}
	case 0xef:
		return unF64(a, math.Sqrt), 0, false
	case 0xf0:
		return binF64(a, b(), func(x, y float64) float64 { return x + y }), 0, false
	case 0xf1:
		return binF64(a, b(), func(x, y float64) float64 { return x - y }), 0, false
	case 0xf2:
		return binF64(a, b(), func(x, y float64) float64 { return x * y }), 0, false
	case 0xf3:
		return binF64(a, b(), func(x, y float64) float64 { return x / y }), 0, false
	case 0xf4:
		return binF64(a, b(), fmin64), 0, false
	case 0xf5:
		return binF64(a, b(), fmax64), 0, false
	case 0xf6:
		bb := b()
		for i := range 2 {
			if bb.f64(i) < a.f64(i) {
				o.set64(i, bb.u64(i))
			} else {
				o.set64(i, a.u64(i))
			}
		}
	case 0xf7:
		bb := b()
		for i := range 2 {
			if a.f64(i) < bb.f64(i) {
				o.set64(i, bb.u64(i))
			} else {
				o.set64(i, a.u64(i))
			}
		}

	// conversions
	case 0xf8: // i32x4.trunc_sat_f32x4_s
		for i := range 4 {
			o.set32(i, uint32(truncSat(0, uint64(a.u32(i)))))
		}
	case 0xf9:
		for i := range 4 {
			o.set32(i, uint32(truncSat(1, uint64(a.u32(i)))))
		}
	case 0xfa: // f32x4.convert_i32x4_s
		for i := range 4 {
			o.setf32(i, float32(int32(a.u32(i))))
		}
	case 0xfb:
		for i := range 4 {
			o.setf32(i, float32(a.u32(i)))
		}
	case 0xfc: // i32x4.trunc_sat_f64x2_s_zero
		for i := range 2 {
			o.set32(i, uint32(truncSat(2, a.u64(i))))
		}
	case 0xfd:
		for i := range 2 {
			o.set32(i, uint32(truncSat(3, a.u64(i))))
		}
	case 0xfe: // f64x2.convert_low_i32x4_s
		for i := range 2 {
			o.setf64(i, float64(int32(a.u32(i))))
		}
	case 0xff:
		for i := range 2 {
			o.setf64(i, float64(a.u32(i)))
		}
	}
	return o, 0, false
}
