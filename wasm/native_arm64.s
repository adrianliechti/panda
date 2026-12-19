//go:build linux || darwin || windows

#include "textflag.h"

// func swap(stub uintptr, ts *uint64)
//
// Runs compiled code at stub, with R19 at the thread's state block, until
// it leaves for the host. The code has its own stack; it keeps R18 and R28
// (g) as they are and puts the stack pointer and the link register back.
TEXT ·swap(SB),NOSPLIT,$16-16
	MOVD	stub+0(FP), R16
	MOVD	ts+8(FP), R19
	CALL	(R16)
	RET
