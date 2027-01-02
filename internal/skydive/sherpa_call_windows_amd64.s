//go:build windows && amd64

#include "textflag.h"

// callPtrFloat32Trampoline is invoked via syscall.SyscallN on Go's OS stack (g0)
// with Microsoft x64 integer arguments:
//   CX = target C function pointer (fn)
//   DX = arg0 (uintptr / pointer)
//   R8 = arg1 (math.Float32bits(float32))
// It moves arg0 into RCX and arg1 into XMM1 (per Windows x64 ABI for (ptr, float)),
// then tail-jumps to fn, preserving g0 stack alignment and shadow space.
TEXT ·callPtrFloat32Trampoline(SB),NOSPLIT|NOFRAME,$0
	MOVQ	CX, AX
	MOVQ	DX, CX
	MOVQ	R8, X1
	JMP	AX

TEXT ·callPtrFloat32TrampolineAddr(SB),NOSPLIT,$0-8
	LEAQ	·callPtrFloat32Trampoline(SB), AX
	MOVQ	AX, ret+0(FP)
	RET
