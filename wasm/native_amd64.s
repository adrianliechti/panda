//go:build linux || darwin || windows

#include "textflag.h"

// func swap(stub uintptr, ts *uint64)
//
// Runs compiled code at stub, with R12 at the thread's state block, until
// it leaves for the host. The code has its own stack and puts the stack
// pointer back; the frame makes the assembler save and restore BP, and Go's
// own callers reload what they keep in R14 and X15.
TEXT ·swap(SB),NOSPLIT,$8-16
	MOVQ	stub+0(FP), AX
	MOVQ	ts+8(FP), R12
	CALL	AX
	RET
