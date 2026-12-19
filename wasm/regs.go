//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"cmp"
	"errors"
	"math/bits"
	"slices"
)

// Registers. Compiled code keeps the integer slots that a function uses
// most, more those in loops, in registers (regSlots). An instruction reads
// such a slot from its register and writes its register alone: the frame
// has the value only once the register is stored there (flush). The code
// generators store the registers that may differ from the frame (dirty)
// before what reads the frame: a call, an exit to the host, a throw. After
// a call or an exit, whose callee or host may have written the frame and
// used the registers, they load them again (reload); so too where a caught
// exception goes on, which every other way into stores them before.
//
// At a label, which branches from anywhere reach, any register that some
// instruction writes may differ from the frame (maybe). Each generator
// reads a held slot only through its register: a float or a vector in the
// frame it reads through fslot or vlane, which make sure that no register
// holds it.

// A heldReg is a slot in a register.
type heldReg struct{ s, r uint32 }

const noReg = 0xff

type regs struct {
	held    []heldReg
	idxOf   []uint8 // each slot's index in held, or noReg
	dirty   uint32  // the held slots whose register may differ from the frame
	maybe   uint32  // the held slots that instructions write
	ever    uint32  // the held slots that the code wrote to registers alone
	through bool    // write the frame as well: it is read before the next flush
	targets []bool  // the instructions that branches go to
	catches []bool  // the instructions that caught exceptions go on at
}

var errHeld = errors.New("wasm: compile: a slot in a register read in the frame")

// assign chooses the slots of fc to keep in the registers of pool.
func (r *regs) assign(fc *funcCode, pool []uint32) {
	r.held = r.held[:0]
	r.idxOf = slices.Grow(r.idxOf[:0], fc.frameSize)[:fc.frameSize]
	for i := range r.idxOf {
		r.idxOf[i] = noReg
	}
	for i, s := range regSlots(fc, len(pool)) {
		r.idxOf[s] = uint8(i)
		r.held = append(r.held, heldReg{s, pool[i]})
	}
	r.dirty, r.maybe, r.ever, r.through = 0, 0, 0, false
	r.targets = slices.Grow(r.targets[:0], len(fc.ins)+1)[:len(fc.ins)+1]
	r.catches = slices.Grow(r.catches[:0], len(fc.ins)+1)[:len(fc.ins)+1]
	clear(r.targets)
	clear(r.catches)
	for _, in := range fc.ins {
		if i, ok := r.idx(in.a); ok && writesA(in.op) {
			r.maybe |= 1 << i
		}
		switch op := in.op; {
		case op == opJmp, op == opBrIf, op == opBrIfNot, op == opBrIfZero64, op == opBrIfNonZero64,
			op >= opBrCmp && op < opBrCmp+10, op >= opBrCmpI && op < opBrCmpI+10:
			r.targets[in.imm] = true
		case op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				r.targets[t] = true
			}
		}
	}
	for _, h := range fc.handlers {
		for _, c := range h.catches {
			r.targets[c.target] = true
			r.catches[c.target] = true
		}
	}
}

func (r *regs) idx(s uint32) (int, bool) {
	if int(s) < len(r.idxOf) && r.idxOf[s] != noReg {
		return int(r.idxOf[s]), true
	}
	return 0, false
}

// reg is the register that holds slot s.
func (r *regs) reg(s uint32) (uint32, bool) {
	if i, ok := r.idx(s); ok {
		return r.held[i].r, true
	}
	return 0, false
}

// wrote records that code wrote the register of held slot s; true if it
// must write the frame too.
func (r *regs) wrote(s uint32) bool {
	i, _ := r.idx(s)
	if r.through {
		r.dirty &^= 1 << i
		return true
	}
	r.dirty |= 1 << i
	r.ever |= 1 << i
	return false
}

// noReg panics if a register holds slot s.
func (r *regs) noReg(s uint32) {
	if _, ok := r.idx(s); ok {
		panic(errHeld)
	}
}

// atLabel sets what may be dirty at instruction pc, which branches reach.
func (r *regs) atLabel(pc int) {
	if r.targets[pc] {
		r.dirty = r.maybe
	}
}

// check makes sure that the code wrote no register that a label did not
// count on.
func (r *regs) check() {
	if r.ever&^r.maybe != 0 {
		panic(errors.New("wasm: compile: a register written that labels do not know of"))
	}
}

// each calls f for the held slots in mask.
func (r *regs) each(mask uint32, f func(h heldReg)) {
	for mask != 0 {
		i := bits.TrailingZeros32(mask)
		mask &^= 1 << i
		f(r.held[i])
	}
}

// writesA says whether compiled code may write the result of op, at its
// slot a, to a register (the host's results it loads again).
func writesA(op uint16) bool {
	switch {
	case op < opLast:
		switch op {
		case opConst, opConst128, opCopy, opCopy2, opSelect, opSelect2, opGlobalGet, opGlobalGet2,
			opRefIsNull, opWrap:
			return true
		}
		return false
	case op >= opBrCmp && op < opBrCmpI+10:
		return false
	case op >= opNum+0x36 && op <= opNum+0x3e: // stores
		return false
	case op == opSIMD+0x0b, op >= opSIMD+0x58 && op <= opSIMD+0x5b: // vector stores
		return false
	case op >= opAtomic:
		return false
	}
	return true
}

// regSlots chooses up to n slots of fc to keep in registers: integers,
// by how often instructions use them, eight times as much in each loop.
func regSlots(fc *funcCode, n int) []uint32 {
	if n == 0 || len(fc.ins) == 0 {
		return nil
	}
	limit := min(len(fc.classes), fc.hiddenBase)
	// the loop depth of each instruction: a backward branch closes a loop
	depth := make([]int32, len(fc.ins)+1)
	loop := func(from, to int) {
		if to <= from {
			depth[to]++
			depth[from+1]--
		}
	}
	for pc, in := range fc.ins {
		switch op := in.op; {
		case op == opJmp, op == opBrIf, op == opBrIfNot, op == opBrIfZero64, op == opBrIfNonZero64,
			op >= opBrCmp && op < opBrCmp+10, op >= opBrCmpI && op < opBrCmpI+10:
			loop(pc, int(in.imm))
		case op == opBrTable:
			for _, t := range fc.brTables[in.imm] {
				loop(pc, int(t))
			}
		}
	}
	weight := make([]uint64, limit)
	d := int32(0)
	for pc, in := range fc.ins {
		d += depth[pc]
		w := uint64(1) << (3 * min(d, 6))
		for _, s := range [...]uint32{in.a, in.b, in.c} {
			if int(s) < limit {
				weight[s] += w
			}
		}
	}
	var cands []uint32
	for s, cl := range fc.classes[:limit] {
		if cl == clInt && weight[s] > 1 {
			cands = append(cands, uint32(s))
		}
	}
	slices.SortStableFunc(cands, func(x, y uint32) int { return cmp.Compare(weight[y], weight[x]) })
	return cands[:min(n, len(cands))]
}
