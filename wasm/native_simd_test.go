//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import "testing"

// TestNativeSIMD checks that compiled code has every vector instruction
// of its own, without the host.
func TestNativeSIMD(t *testing.T) {
	if !hasSIMD {
		t.Skip("the processor lacks the vector instructions the code needs")
	}
	for sub, sh := range simdShapes {
		if sh.kind == sNone || sh.kind == sConst {
			continue
		}
		if !simdCompiles(byte(sub)) {
			t.Errorf("0xfd %#x is left to the host", sub)
		}
	}
}

// TestNativeSIMDFarFrame runs vector instructions on locals far into a
// large frame, compiled and interpreted, and compares their results.
func TestNativeSIMDFarFrame(t *testing.T) {
	const v, w = 603, 604 // after the three parameters and 600 i64s
	simd := func(op uint32) []byte { return append([]byte{0xfd}, leb(op)...) }
	var body []byte
	add := func(b ...byte) { body = append(body, b...) }
	get := func(i uint32) { add(0x20); add(leb(i)...) }
	set := func(i uint32) { add(0x21); add(leb(i)...) }
	get(0)
	get(1)
	add(simd(0x6e)...) // i8x16.add
	set(v)
	get(v)
	get(2)
	add(simd(0x1c)...) // i32x4.replace_lane 1
	add(1)
	set(v)
	add(0x41, 0) // i32.const 0
	get(v)
	add(simd(0x58)...) // v128.store8_lane 5
	add(0, 0, 5)
	add(0x41, 16)
	get(v)
	add(simd(0x0b)...) // v128.store
	add(4, 0)
	add(0x41, 0)
	get(v)
	add(simd(0x55)...) // v128.load16_lane 2
	add(1, 0, 2)
	set(w)
	get(w)
	get(v)
	add(simd(0x95)...) // i16x8.mul
	set(w)
	get(v)
	add(simd(0x15)...) // i8x16.extract_lane_s 3
	add(3)
	add(simd(0x0f)...) // i8x16.splat
	get(w)
	add(simd(0x6e)...)
	set(w)
	get(w)
	add(0x41, 16)
	add(simd(0x00)...) // v128.load
	add(4, 0)
	add(simd(0xae)...) // i32x4.add
	get(v)
	add(simd(0x1d)...) // i64x2.extract_lane 1
	add(1)
	add(simd(0x1e)...) // i64x2.replace_lane 0
	add(0)
	add(0x0b)

	code := append([]byte{2}, leb(600)...)
	code = append(code, 0x7e, 2, 0x7b)
	code = append(code, body...)
	var mod []byte
	section := func(id byte, b ...byte) {
		mod = append(mod, id)
		mod = append(mod, leb(uint32(len(b)))...)
		mod = append(mod, b...)
	}
	mod = append(mod, 0, 'a', 's', 'm', 1, 0, 0, 0)
	section(1, 1, 0x60, 3, 0x7b, 0x7b, 0x7f, 1, 0x7b)
	section(3, 1, 0)
	section(5, 1, 0, 1)
	section(7, 1, 1, 'f', 0, 0)
	section(10, append(append([]byte{1}, leb(uint32(len(code)))...), code...)...)

	run := func(interp bool) []uint64 {
		saved := Interpret
		Interpret = interp
		defer func() { Interpret = saved }()
		m, err := Compile(mod)
		if err != nil {
			t.Fatal(err)
		}
		in, err := m.Instantiate(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		f := in.Export("f").(*Func)
		if !interp && f.native == 0 {
			t.Fatal("f is not compiled")
		}
		r, err := NewThread().Call(f, 0x0102030405060708, 0xf1f2f3f4f5f6f7f8, 0x1111111122222222, 0x8080808090909090, 0xdeadbeef)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got, want := run(false), run(true); got[0] != want[0] || got[1] != want[1] {
		t.Errorf("compiled %#x, interpreted %#x", got, want)
	}
}

func leb(v uint32) []byte {
	var b []byte
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}
