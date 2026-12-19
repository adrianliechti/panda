//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"testing"
	"time"
)

// TestNativeRandom runs random functions, with more integers than there
// are registers, loops, branches that carry values and calls, compiled
// and interpreted, and compares their results and their memory.
func TestNativeRandom(t *testing.T) {
	n := 300
	if testing.Short() {
		n = 50
	}
	for seed := range uint64(n) {
		mod := randomModule(seed)
		run := func(interp bool) ([]uint64, []byte) {
			saved := Interpret
			Interpret = interp
			defer func() { Interpret = saved }()
			m, err := Compile(mod)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			in, err := m.Instantiate(nil, nil)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			f := in.Export("main").(*Func)
			if !interp && f.native == 0 {
				t.Fatalf("seed %d: main is not compiled", seed)
			}
			th := NewThread()
			deadline := time.Now().Add(5 * time.Second)
			th.Interrupt = func() error {
				if time.Now().After(deadline) {
					return errors.New("too long")
				}
				return nil
			}
			r, err := th.Call(f, 0x12345678, 0xfffffff0, 7, 0x0123456789abcdef)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			return r, bytes.Clone(in.Export("mem").(*Memory).Bytes()[:4096])
		}
		got, gotMem := run(false)
		want, wantMem := run(true)
		if got[0] != want[0] || !bytes.Equal(gotMem, wantMem) {
			t.Errorf("seed %d: compiled %#x, interpreted %#x (memory the same: %v)", seed, got[0], want[0], bytes.Equal(gotMem, wantMem))
		}
	}
}

// A function's locals: 0-2 i32 and 3 i64 parameters, then nI32 i32s, nI64
// i64s and the loops' counters.
const (
	rParams  = 4
	rI32     = 8
	rI64     = 5
	rLoops   = 3
	rCounter = rParams + rI32 + rI64
)

type randGen struct {
	r     *rand.Rand
	b     []byte
	depth int // of loops
	main  bool
}

func (g *randGen) emit(b ...byte) { g.b = append(g.b, b...) }

func (g *randGen) sleb(v int64) {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 && c&0x40 == 0 || v == -1 && c&0x40 != 0 {
			g.b = append(g.b, c)
			return
		}
		g.b = append(g.b, c|0x80)
	}
}

func (g *randGen) uleb(v uint32) { g.b = append(g.b, leb(v)...) }

// local is a random local of type i64 (wide) or i32.
func (g *randGen) local(wide bool) uint32 {
	if !g.main { // the helper's: (i32, i64), and an i64
		if wide {
			return 1 + uint32(g.r.IntN(2))
		}
		return 0
	}
	if wide {
		if g.r.IntN(4) == 0 {
			return 3
		}
		return rParams + rI32 + uint32(g.r.IntN(rI64))
	}
	if g.r.IntN(4) == 0 {
		return uint32(g.r.IntN(3))
	}
	return rParams + uint32(g.r.IntN(rI32))
}

func (g *randGen) constant(wide bool) {
	vals := []int64{0, 1, -1, 2, 7, 31, 63, 64, 255, 1 << 31, -1 << 31, 1<<32 + 5, int64(g.r.Uint64())}
	v := vals[g.r.IntN(len(vals))]
	if wide {
		g.emit(0x42)
		g.sleb(v)
	} else {
		g.emit(0x41)
		g.sleb(int64(int32(v)))
	}
}

// expr puts a value of type i64 (wide) or i32 on the stack.
func (g *randGen) expr(wide bool, d int) {
	k := g.r.IntN(14)
	if d <= 0 {
		k %= 2
	}
	switch k {
	case 0:
		g.constant(wide)
	case 1:
		g.emit(0x20)
		g.uleb(g.local(wide))
	case 2, 3, 4: // binary
		ops32 := []byte{0x6a, 0x6b, 0x6c, 0x71, 0x72, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78}
		ops64 := []byte{0x7c, 0x7d, 0x7e, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x8a}
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		if wide {
			g.emit(ops64[g.r.IntN(len(ops64))])
		} else {
			g.emit(ops32[g.r.IntN(len(ops32))])
		}
	case 5: // div_u or rem_u by a divisor that is not 0
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		if wide {
			g.emit(0x42, 1, 0x84, []byte{0x80, 0x82}[g.r.IntN(2)])
		} else {
			g.emit(0x41, 1, 0x72, []byte{0x6e, 0x70}[g.r.IntN(2)])
		}
	case 6: // a comparison, extended
		cw := g.r.IntN(2) == 0
		g.expr(cw, d-1)
		if g.r.IntN(5) == 0 {
			if cw {
				g.emit(0x50)
			} else {
				g.emit(0x45)
			}
		} else {
			g.expr(cw, d-1)
			if cw {
				g.emit(0x51 + byte(g.r.IntN(10)))
			} else {
				g.emit(0x46 + byte(g.r.IntN(10)))
			}
		}
		if wide {
			g.emit(0xad)
		}
	case 7: // conversions, counts
		if wide {
			g.expr(false, d-1)
			g.emit([]byte{0xac, 0xad}[g.r.IntN(2)])
			if g.r.IntN(2) == 0 {
				g.emit([]byte{0x79, 0x7a, 0x7b}[g.r.IntN(3)])
			}
		} else {
			g.expr(true, d-1)
			g.emit(0xa7)
			if g.r.IntN(2) == 0 {
				g.emit([]byte{0x67, 0x68, 0x69}[g.r.IntN(3)])
			}
		}
	case 8: // a load
		g.addr(d)
		if wide {
			if g.r.IntN(2) == 0 {
				g.emit(0x29, 3, 0)
			} else {
				g.emit(0x34, 2, 4)
			}
		} else if g.r.IntN(2) == 0 {
			g.emit(0x28, 2, 0)
		} else {
			g.emit(0x2d, 0, 3)
		}
	case 9: // select
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		g.expr(false, d-1)
		g.emit(0x1b)
	case 10: // local.tee
		g.expr(wide, d-1)
		g.emit(0x22)
		g.uleb(g.local(wide))
	case 11: // if with a result
		g.expr(false, d-1)
		g.emit(0x04, vt(wide))
		g.expr(wide, d-1)
		g.emit(0x05)
		g.expr(wide, d-1)
		g.emit(0x0b)
	case 12: // a block left early with its value
		g.emit(0x02, vt(wide))
		g.expr(wide, d-1)
		g.expr(false, d-1)
		g.emit(0x0d, 0) // br_if 0
		g.emit(0x1a)    // drop
		g.expr(wide, d-1)
		g.emit(0x0b)
	case 13: // a call, or the global
		if g.main {
			g.expr(false, d-1)
			g.expr(true, d-1)
			g.emit(0x10, 0)
		} else {
			g.emit(0x23, 0)
		}
		if !wide {
			g.emit(0xa7)
		}
	}
}

func vt(wide bool) byte {
	if wide {
		return 0x7e
	}
	return 0x7f
}

// addr puts an address of 8 bytes in the first 4 KiB on the stack.
func (g *randGen) addr(d int) {
	g.expr(false, d-1)
	g.emit(0x41)
	g.sleb(0xff0)
	g.emit(0x71)
}

func (g *randGen) stmts(n, d int) {
	for range n {
		g.stmt(d)
	}
}

func (g *randGen) stmt(d int) {
	k := g.r.IntN(10)
	if d <= 0 {
		k %= 3
	}
	switch k {
	case 0, 1: // local.set
		wide := g.r.IntN(2) == 0
		g.expr(wide, 3)
		g.emit(0x21)
		g.uleb(g.local(wide))
	case 2: // a store
		wide := g.r.IntN(2) == 0
		g.addr(2)
		g.expr(wide, 3)
		switch {
		case wide:
			g.emit(0x37, 3, 0)
		case g.r.IntN(2) == 0:
			g.emit(0x36, 2, 0)
		default:
			g.emit(0x3a, 0, 5)
		}
	case 3, 4: // if, else
		g.expr(false, 2)
		g.emit(0x04, 0x40)
		g.stmts(1+g.r.IntN(3), d-1)
		if g.r.IntN(2) == 0 {
			g.emit(0x05)
			g.stmts(1+g.r.IntN(3), d-1)
		}
		g.emit(0x0b)
	case 5, 6: // a loop, counted
		if g.depth >= rLoops {
			return
		}
		c := uint32(rCounter + g.depth)
		g.depth++
		g.emit(0x41, 0, 0x21)
		g.uleb(c)
		g.emit(0x02, 0x40, 0x03, 0x40) // block, loop
		g.emit(0x20)
		g.uleb(c)
		g.emit(0x41, byte(1+g.r.IntN(6)), 0x4f, 0x0d, 1) // br_if 1 if c >= n
		g.stmts(1+g.r.IntN(4), d-1)
		g.emit(0x20)
		g.uleb(c)
		g.emit(0x41, 1, 0x6a, 0x21)
		g.uleb(c)
		g.emit(0x0c, 0, 0x0b, 0x0b) // br 0, end, end
		g.depth--
	case 7: // a block left early
		g.emit(0x02, 0x40)
		g.stmts(1+g.r.IntN(2), d-1)
		g.expr(false, 2)
		g.emit(0x0d, 0)
		g.stmts(1+g.r.IntN(2), d-1)
		g.emit(0x0b)
	case 8: // the global
		g.expr(true, 3)
		g.emit(0x24, 0)
	case 9: // a call for its side effects
		if g.main {
			g.expr(false, 2)
			g.expr(true, 2)
			g.emit(0x10, 0, 0x1a)
		}
	}
}

// randomModule makes a module of a helper (i32, i64) -> i64 and main
// (i32, i32, i32, i64) -> i64, a memory and a global.
func randomModule(seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 99))
	helper := &randGen{r: r}
	helper.emit(1, 1, 0x7e) // locals: one i64
	helper.expr(true, 4)
	helper.emit(0x20, 1, 0x7c, 0x0b) // + y
	main := &randGen{r: r, main: true}
	main.emit(3)
	main.uleb(rI32)
	main.emit(0x7f)
	main.uleb(rI64)
	main.emit(0x7e)
	main.uleb(rLoops)
	main.emit(0x7f)
	main.stmts(6+r.IntN(10), 3)
	// the result: all the locals and the global, mixed
	main.emit(0x23, 0)
	for l := range uint32(rCounter) {
		main.emit(0x20)
		main.uleb(l)
		if l < 3 || l >= rParams && l < rParams+rI32 {
			main.emit(0xad)
		}
		main.emit(0x42, 31, 0x89, 0x85) // rotl 31, xor
	}
	main.emit(0x0b)

	var mod []byte
	section := func(id byte, b ...byte) {
		mod = append(mod, id)
		mod = append(mod, leb(uint32(len(b)))...)
		mod = append(mod, b...)
	}
	mod = append(mod, 0, 'a', 's', 'm', 1, 0, 0, 0)
	section(1, 2, 0x60, 2, 0x7f, 0x7e, 1, 0x7e, 0x60, 4, 0x7f, 0x7f, 0x7f, 0x7e, 1, 0x7e)
	section(3, 2, 0, 1)
	section(5, 1, 0, 1)
	section(6, 1, 0x7e, 1, 0x42, 5, 0x0b)
	section(7, 2, 4, 'm', 'a', 'i', 'n', 0, 1, 3, 'm', 'e', 'm', 2, 0)
	var code []byte
	for _, f := range []*randGen{helper, main} {
		code = append(code, leb(uint32(len(f.b)))...)
		code = append(code, f.b...)
	}
	section(10, append([]byte{2}, code...)...)
	return mod
}
