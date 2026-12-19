// Package wasm is a WebAssembly runtime in pure Go: it decodes and
// validates modules, compiles their functions to bytecode and interprets
// it.
//
// It has WebAssembly 2.0 (multi-value, reference types, bulk memory,
// SIMD, saturating conversions, sign extension), threads (shared memories
// and atomics), tail calls, extended constant expressions and exception
// handling: both the exnref proposal (try_table, throw_ref) and the legacy
// one (try, catch, delegate, rethrow).
//
// # Compiling
//
// Compile decodes a module, validates it and compiles each function in one
// pass. The compiled code works on the slots of a function's frame: its
// locals, then one slot for each position of its operand stack. Like the
// compiler of roomette's kernel, the pass keeps a local or a constant on
// the operand stack as such until something needs it in its slot, so that
// local.get costs nothing, an instruction reads a local or takes a
// constant directly, and the instruction that computes a value for
// local.set writes the local. A comparison followed by br_if or if becomes
// one compare-and-branch instruction.
//
// # Machine code
//
// On x86-64 and ARM64, under Linux, macOS and Windows, Compile goes on to
// compile the module's functions to machine code (native.go,
// native_amd64.go, native_arm64.go), as roomette does its kernel: from the
// instructions above, each to a few machine instructions on the same
// frames, in code that runs on a stack of its own and leaves for the host
// through the thread's state block, with a word that says why and from
// where (exitWord). It compiles a large module in pieces on all CPUs and
// joins them. Each function keeps the slots it uses most in registers,
// integers in general ones and floats in vector ones, and the floats of
// its operand stack in a few more until they are needed in the frame
// (regs.go). It calls compiled functions directly, those of other
// instances too, checks every access of the memory, and has the vector
// instructions as SSE (up to 4.2) and NEON (native_simd_*.go). It leaves
// for the host to call anything else, for the rare instructions (atomics,
// tables, bulk memory but memory.copy and fill on x86-64), to throw and to
// trap. The host finds the frames of compiled code from their return
// addresses, to unwind exceptions through them. Where code cannot be
// compiled, or Interpret is set (SCOUT_WASM_INTERPRET), the interpreter
// runs it.
//
// # Running
//
// A Module is instantiated with its imports as objects (Func, Table,
// Memory, Global, Tag), not by name. A Thread runs code: its frames and
// values live on its own stacks, so a call of code from code does not use
// the Go stack, and a thread can be suspended in a host function and
// resumed later (Thread.Start, ErrSuspend, Thread.Resume), which is what
// JavaScript Promise Integration needs. A host function may call into code
// again on the thread it was called on.
//
// Traps are *Trap errors. Exceptions are *Exception errors: a host
// function returns one to throw it into code, which may catch it, and an
// exception that code does not catch is the error of the call.
//
// References are numbers: a function's is Func.Ref, an exception's
// Exception.Ref, and an externref is whatever the embedder makes of it; 0
// is null.
package wasm
