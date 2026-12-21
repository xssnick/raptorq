//go:build amd64 && !purego
#include "textflag.h"

// AVX2 handles full blocks. SSE2 (SSSE3 for multiply-add) handles
// remaining 16-byte chunks and CPUs without AVX2. The Go wrappers
// handle the final bytes and CPUs without SSSE3 for multiply-add.

// func octAddRowsAsm(dst, init, base *byte, stride, n int, idx *uint32, k int)
// n is a positive multiple of 16. dst = init ^ row(idx[0]) ^ ... ^ row(idx[k-1])
// where row(i) = base + i*stride; a nil init counts as zero, init may be dst.
TEXT ·octAddRowsAsm(SB), NOSPLIT, $0-56
    MOVQ  dst+0(FP), DI
    MOVQ  init+8(FP), SI
    MOVQ  base+16(FP), BX
    MOVQ  stride+24(FP), R8
    MOVQ  n+32(FP), CX
    MOVQ  idx+40(FP), R9
    MOVQ  k+48(FP), R10
    XORQ  AX, AX                  // AX = offset of the current block
    MOVQ  CX, R11
    ANDQ  $-128, R11              // R11 = end of the 128B blocks

    // Each block stays in registers until all k rows have been added.
    CMPB ·hasAVX2(SB), $0
    JE add128
    MOVQ CX, DX
    ANDQ $-256, DX              // end of the 256B blocks
avxAdd:
    CMPQ AX, DX
    JE avxEnd
    TESTQ SI, SI
    JE avxZero
    VMOVDQU 0(SI)(AX*1), Y0
    VMOVDQU 32(SI)(AX*1), Y1
    VMOVDQU 64(SI)(AX*1), Y2
    VMOVDQU 96(SI)(AX*1), Y3
    VMOVDQU 128(SI)(AX*1), Y4
    VMOVDQU 160(SI)(AX*1), Y5
    VMOVDQU 192(SI)(AX*1), Y6
    VMOVDQU 224(SI)(AX*1), Y7
    JMP avxReady
avxZero:
    VPXOR Y0, Y0, Y0
    VPXOR Y1, Y1, Y1
    VPXOR Y2, Y2, Y2
    VPXOR Y3, Y3, Y3
    VPXOR Y4, Y4, Y4
    VPXOR Y5, Y5, Y5
    VPXOR Y6, Y6, Y6
    VPXOR Y7, Y7, Y7
avxReady:
    XORQ R12, R12
    TESTQ R10, R10
    JZ avxStore
avxLoop:
    MOVL (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ BX, R13
    VPXOR 0(R13)(AX*1), Y0, Y0
    VPXOR 32(R13)(AX*1), Y1, Y1
    VPXOR 64(R13)(AX*1), Y2, Y2
    VPXOR 96(R13)(AX*1), Y3, Y3
    VPXOR 128(R13)(AX*1), Y4, Y4
    VPXOR 160(R13)(AX*1), Y5, Y5
    VPXOR 192(R13)(AX*1), Y6, Y6
    VPXOR 224(R13)(AX*1), Y7, Y7
    INCQ R12
    CMPQ R12, R10
    JNE avxLoop
avxStore:
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    VMOVDQU Y2, 64(DI)(AX*1)
    VMOVDQU Y3, 96(DI)(AX*1)
    VMOVDQU Y4, 128(DI)(AX*1)
    VMOVDQU Y5, 160(DI)(AX*1)
    VMOVDQU Y6, 192(DI)(AX*1)
    VMOVDQU Y7, 224(DI)(AX*1)
    ADDQ $256, AX
    JMP avxAdd
avxEnd:
    VZEROUPPER
add128:
    CMPQ  AX, R11
    JEQ   add16
    TESTQ SI, SI
    JZ    zero128
    MOVOU 0(SI)(AX*1), X0
    MOVOU 16(SI)(AX*1), X1
    MOVOU 32(SI)(AX*1), X2
    MOVOU 48(SI)(AX*1), X3
    MOVOU 64(SI)(AX*1), X4
    MOVOU 80(SI)(AX*1), X5
    MOVOU 96(SI)(AX*1), X6
    MOVOU 112(SI)(AX*1), X7
    JMP   src128
zero128:
    PXOR  X0, X0
    PXOR  X1, X1
    PXOR  X2, X2
    PXOR  X3, X3
    PXOR  X4, X4
    PXOR  X5, X5
    PXOR  X6, X6
    PXOR  X7, X7
src128:
    XORQ  R12, R12
    TESTQ R10, R10
    JZ    store128
srcloop128:
    MOVL  (R9)(R12*4), R13        // row index
    IMULQ R8, R13
    ADDQ  BX, R13
    MOVOU 0(R13)(AX*1), X8
    MOVOU 16(R13)(AX*1), X9
    MOVOU 32(R13)(AX*1), X10
    MOVOU 48(R13)(AX*1), X11
    MOVOU 64(R13)(AX*1), X12
    MOVOU 80(R13)(AX*1), X13
    MOVOU 96(R13)(AX*1), X14
    MOVOU 112(R13)(AX*1), X15
    PXOR  X8, X0
    PXOR  X9, X1
    PXOR  X10, X2
    PXOR  X11, X3
    PXOR  X12, X4
    PXOR  X13, X5
    PXOR  X14, X6
    PXOR  X15, X7
    INCQ  R12
    CMPQ  R12, R10
    JNE   srcloop128
store128:
    MOVOU X0, 0(DI)(AX*1)
    MOVOU X1, 16(DI)(AX*1)
    MOVOU X2, 32(DI)(AX*1)
    MOVOU X3, 48(DI)(AX*1)
    MOVOU X4, 64(DI)(AX*1)
    MOVOU X5, 80(DI)(AX*1)
    MOVOU X6, 96(DI)(AX*1)
    MOVOU X7, 112(DI)(AX*1)
    ADDQ  $128, AX
    JMP   add128

add16:
    CMPQ  AX, CX
    JEQ   addDone
    TESTQ SI, SI
    JZ    zero16
    MOVOU (SI)(AX*1), X0
    JMP   src16
zero16:
    PXOR  X0, X0
src16:
    XORQ  R12, R12
    TESTQ R10, R10
    JZ    store16
srcloop16:
    MOVL  (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ  BX, R13
    MOVOU (R13)(AX*1), X8
    PXOR  X8, X0
    INCQ  R12
    CMPQ  R12, R10
    JNE   srcloop16
store16:
    MOVOU X0, (DI)(AX*1)
    ADDQ  $16, AX
    JMP   add16
addDone:
    RET

// Multiply 32 source bytes by the current row's coefficient and XOR the
// products into acc. Both 128-bit lanes use the same low and high nibble
// tables (Y12, Y13). Mask after the word shift to discard adjacent bits.
#define MULADD32(off, acc) \
    VMOVDQU off(R13)(AX*1), Y9; \
    VPSRLW $4, Y9, Y10; \
    VPAND Y14, Y9, Y9; \
    VPAND Y14, Y10, Y10; \
    VPSHUFB Y9, Y12, Y9; \
    VPSHUFB Y10, Y13, Y10; \
    VPXOR Y9, Y10, Y10; \
    VPXOR Y10, acc, acc

// func octMulAddRowsAsm(dst, base *byte, stride, n int, idx *uint32, muls *byte, k int)
// n is a positive multiple of 16, k > 0.
// dst ^= muls[0]*row(idx[0]) ^ ... ^ muls[k-1]*row(idx[k-1]), row(i) = base + i*stride
TEXT ·octMulAddRowsAsm(SB), NOSPLIT, $0-56
    MOVQ  dst+0(FP), DI
    MOVQ  base+8(FP), BX
    MOVQ  stride+16(FP), R8
    MOVQ  n+24(FP), CX
    MOVQ  idx+32(FP), R9
    MOVQ  muls+40(FP), SI
    MOVQ  k+48(FP), R10
    LEAQ  ·_Mul4bitPreCalc(SB), DX  // [256][32]: 16 low then 16 high nibble products
    XORQ  AX, AX

    CMPB ·hasAVX2(SB), $0
    JE ssse3Mul
    // Accumulate 256 bytes at a time so each source row address and
    // table pair is loaded just once for all eight vectors.
    VBROADCASTI128 ·rowsNibbleMask<>(SB), Y14
    MOVQ CX, R11
    ANDQ $-256, R11
    CMPQ AX, R11
    JE avxMulTail
avxMul256:
    VMOVDQU 0(DI)(AX*1), Y0
    VMOVDQU 32(DI)(AX*1), Y1
    VMOVDQU 64(DI)(AX*1), Y2
    VMOVDQU 96(DI)(AX*1), Y3
    VMOVDQU 128(DI)(AX*1), Y4
    VMOVDQU 160(DI)(AX*1), Y5
    VMOVDQU 192(DI)(AX*1), Y6
    VMOVDQU 224(DI)(AX*1), Y7
    XORQ R12, R12
avxMsrc256:
    MOVBQZX (SI)(R12*1), R13
    SHLQ $5, R13
    VBROADCASTI128 (DX)(R13*1), Y12
    VBROADCASTI128 16(DX)(R13*1), Y13
    MOVL (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ BX, R13
    MULADD32(0, Y0)
    MULADD32(32, Y1)
    MULADD32(64, Y2)
    MULADD32(96, Y3)
    MULADD32(128, Y4)
    MULADD32(160, Y5)
    MULADD32(192, Y6)
    MULADD32(224, Y7)
    INCQ R12
    CMPQ R12, R10
    JNE avxMsrc256
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    VMOVDQU Y2, 64(DI)(AX*1)
    VMOVDQU Y3, 96(DI)(AX*1)
    VMOVDQU Y4, 128(DI)(AX*1)
    VMOVDQU Y5, 160(DI)(AX*1)
    VMOVDQU Y6, 192(DI)(AX*1)
    VMOVDQU Y7, 224(DI)(AX*1)
    ADDQ $256, AX
    CMPQ AX, R11
    JNE avxMul256
avxMulTail:
    MOVQ CX, R11
    ANDQ $-64, R11
avxMul64:
    CMPQ AX, R11
    JE avxMulDone
    VMOVDQU 0(DI)(AX*1), Y0
    VMOVDQU 32(DI)(AX*1), Y1
    XORQ R12, R12
avxMsrc64:
    MOVBQZX (SI)(R12*1), R13
    SHLQ $5, R13
    VBROADCASTI128 (DX)(R13*1), Y12
    VBROADCASTI128 16(DX)(R13*1), Y13
    MOVL (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ BX, R13
    MULADD32(0, Y0)
    MULADD32(32, Y1)
#undef MULADD32
    INCQ R12
    CMPQ R12, R10
    JNE avxMsrc64
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    ADDQ $64, AX
    JMP avxMul64
avxMulDone:
    VZEROUPPER
    JMP mul16                     // the mask in X14 remains valid
ssse3Mul:
    MOVQ  CX, R11
    ANDQ  $-64, R11
    MOVOU ·rowsNibbleMask<>(SB), X14
mul64:
    CMPQ  AX, R11
    JEQ   mul16
    MOVOU 0(DI)(AX*1), X0
    MOVOU 16(DI)(AX*1), X1
    MOVOU 32(DI)(AX*1), X2
    MOVOU 48(DI)(AX*1), X3
    XORQ  R12, R12
msrc64:
    MOVBQZX (SI)(R12*1), R13
    SHLQ  $5, R13
    MOVOU (DX)(R13*1), X12
    MOVOU 16(DX)(R13*1), X13
    MOVL  (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ  BX, R13
    MOVOU 0(R13)(AX*1), X4
    MOVOU X4, X5
    PSRLQ $4, X5
    PAND  X14, X4                 // low nibbles
    PAND  X14, X5                 // high nibbles
    MOVOU X12, X6
    PSHUFB X4, X6
    MOVOU X13, X7
    PSHUFB X5, X7
    PXOR  X6, X7
    PXOR  X7, X0
    MOVOU 16(R13)(AX*1), X4
    MOVOU X4, X5
    PSRLQ $4, X5
    PAND  X14, X4                 // low nibbles
    PAND  X14, X5                 // high nibbles
    MOVOU X12, X6
    PSHUFB X4, X6
    MOVOU X13, X7
    PSHUFB X5, X7
    PXOR  X6, X7
    PXOR  X7, X1
    MOVOU 32(R13)(AX*1), X4
    MOVOU X4, X5
    PSRLQ $4, X5
    PAND  X14, X4                 // low nibbles
    PAND  X14, X5                 // high nibbles
    MOVOU X12, X6
    PSHUFB X4, X6
    MOVOU X13, X7
    PSHUFB X5, X7
    PXOR  X6, X7
    PXOR  X7, X2
    MOVOU 48(R13)(AX*1), X4
    MOVOU X4, X5
    PSRLQ $4, X5
    PAND  X14, X4                 // low nibbles
    PAND  X14, X5                 // high nibbles
    MOVOU X12, X6
    PSHUFB X4, X6
    MOVOU X13, X7
    PSHUFB X5, X7
    PXOR  X6, X7
    PXOR  X7, X3
    INCQ  R12
    CMPQ  R12, R10
    JNE   msrc64
    MOVOU X0, 0(DI)(AX*1)
    MOVOU X1, 16(DI)(AX*1)
    MOVOU X2, 32(DI)(AX*1)
    MOVOU X3, 48(DI)(AX*1)
    ADDQ  $64, AX
    JMP   mul64

mul16:
    CMPQ  AX, CX
    JEQ   mulDone
    MOVOU (DI)(AX*1), X0
    XORQ  R12, R12
msrc16:
    MOVBQZX (SI)(R12*1), R13
    SHLQ  $5, R13
    MOVOU (DX)(R13*1), X12
    MOVOU 16(DX)(R13*1), X13
    MOVL  (R9)(R12*4), R13
    IMULQ R8, R13
    ADDQ  BX, R13
    MOVOU 0(R13)(AX*1), X4
    MOVOU X4, X5
    PSRLQ $4, X5
    PAND  X14, X4                 // low nibbles
    PAND  X14, X5                 // high nibbles
    MOVOU X12, X6
    PSHUFB X4, X6
    MOVOU X13, X7
    PSHUFB X5, X7
    PXOR  X6, X7
    PXOR  X7, X0
    INCQ  R12
    CMPQ  R12, R10
    JNE   msrc16
    MOVOU X0, (DI)(AX*1)
    ADDQ  $16, AX
    JMP   mul16
mulDone:
    RET

// func octHdpcStepAsm(acc, v, ua, ub *byte, n int)
// n is a positive multiple of 16, v may be nil (a zero row).
// acc = 2*acc ^ v; ua ^= acc; ub ^= acc, 2*x = x<<1 ^ (x&0x80 ? 0x1d : 0)
TEXT ·octHdpcStepAsm(SB), NOSPLIT, $0-40
    MOVQ  acc+0(FP), DI
    MOVQ  v+8(FP), SI
    MOVQ  ua+16(FP), BX
    MOVQ  ub+24(FP), R8
    MOVQ  n+32(FP), CX
    XORQ  AX, AX
    MOVQ  CX, R11
    ANDQ  $-64, R11
    CMPB ·hasAVX2(SB), $0
    JE sse2Step
    // Signed byte comparison against zero gives the reduction mask.
    VPXOR Y12, Y12, Y12
    VBROADCASTI128 ·rowsPoly<>(SB), Y15
    TESTQ SI, SI
    JZ avxZero
avxVec:
    CMPQ AX, R11
    JE avxVecDone
    VMOVDQU 0(DI)(AX*1), Y0
    VPCMPGTB Y0, Y12, Y4
    VPAND Y15, Y4, Y4
    VPADDB Y0, Y0, Y0
    VPXOR Y4, Y0, Y0
    VPXOR 0(SI)(AX*1), Y0, Y0
    VMOVDQU Y0, 0(DI)(AX*1)
    VPXOR 0(BX)(AX*1), Y0, Y4
    VMOVDQU Y4, 0(BX)(AX*1)
    VPXOR 0(R8)(AX*1), Y0, Y4
    VMOVDQU Y4, 0(R8)(AX*1)
    VMOVDQU 32(DI)(AX*1), Y0
    VPCMPGTB Y0, Y12, Y4
    VPAND Y15, Y4, Y4
    VPADDB Y0, Y0, Y0
    VPXOR Y4, Y0, Y0
    VPXOR 32(SI)(AX*1), Y0, Y0
    VMOVDQU Y0, 32(DI)(AX*1)
    VPXOR 32(BX)(AX*1), Y0, Y4
    VMOVDQU Y4, 32(BX)(AX*1)
    VPXOR 32(R8)(AX*1), Y0, Y4
    VMOVDQU Y4, 32(R8)(AX*1)
    ADDQ $64, AX
    JMP avxVec
avxVecDone:
    VZEROUPPER
    JMP vec16
avxZero:
    CMPQ AX, R11
    JE avxZeroDone
    VMOVDQU 0(DI)(AX*1), Y0
    VPCMPGTB Y0, Y12, Y4
    VPAND Y15, Y4, Y4
    VPADDB Y0, Y0, Y0
    VPXOR Y4, Y0, Y0
    VMOVDQU Y0, 0(DI)(AX*1)
    VPXOR 0(BX)(AX*1), Y0, Y4
    VMOVDQU Y4, 0(BX)(AX*1)
    VPXOR 0(R8)(AX*1), Y0, Y4
    VMOVDQU Y4, 0(R8)(AX*1)
    VMOVDQU 32(DI)(AX*1), Y0
    VPCMPGTB Y0, Y12, Y4
    VPAND Y15, Y4, Y4
    VPADDB Y0, Y0, Y0
    VPXOR Y4, Y0, Y0
    VMOVDQU Y0, 32(DI)(AX*1)
    VPXOR 32(BX)(AX*1), Y0, Y4
    VMOVDQU Y4, 32(BX)(AX*1)
    VPXOR 32(R8)(AX*1), Y0, Y4
    VMOVDQU Y4, 32(R8)(AX*1)
    ADDQ $64, AX
    JMP avxZero
avxZeroDone:
    VZEROUPPER
    JMP zero16
sse2Step:
    MOVOU ·rowsPoly<>(SB), X15
    TESTQ SI, SI
    JZ    zero64

vec64:
    CMPQ  AX, R11
    JEQ   vec16
    MOVOU 0(DI)(AX*1), X0
    PXOR  X4, X4
    PCMPGTB X0, X4            // 0xff where the top bit is set
    PAND  X15, X4
    PADDB X0, X0              // x<<1
    PXOR  X4, X0
    MOVOU 0(SI)(AX*1), X4
    PXOR  X4, X0
    MOVOU X0, 0(DI)(AX*1)
    MOVOU 0(BX)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(BX)(AX*1)
    MOVOU 0(R8)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(R8)(AX*1)
    MOVOU 16(DI)(AX*1), X1
    PXOR  X5, X5
    PCMPGTB X1, X5            // 0xff where the top bit is set
    PAND  X15, X5
    PADDB X1, X1              // x<<1
    PXOR  X5, X1
    MOVOU 16(SI)(AX*1), X5
    PXOR  X5, X1
    MOVOU X1, 16(DI)(AX*1)
    MOVOU 16(BX)(AX*1), X5
    PXOR  X1, X5
    MOVOU X5, 16(BX)(AX*1)
    MOVOU 16(R8)(AX*1), X5
    PXOR  X1, X5
    MOVOU X5, 16(R8)(AX*1)
    MOVOU 32(DI)(AX*1), X2
    PXOR  X6, X6
    PCMPGTB X2, X6            // 0xff where the top bit is set
    PAND  X15, X6
    PADDB X2, X2              // x<<1
    PXOR  X6, X2
    MOVOU 32(SI)(AX*1), X6
    PXOR  X6, X2
    MOVOU X2, 32(DI)(AX*1)
    MOVOU 32(BX)(AX*1), X6
    PXOR  X2, X6
    MOVOU X6, 32(BX)(AX*1)
    MOVOU 32(R8)(AX*1), X6
    PXOR  X2, X6
    MOVOU X6, 32(R8)(AX*1)
    MOVOU 48(DI)(AX*1), X3
    PXOR  X7, X7
    PCMPGTB X3, X7            // 0xff where the top bit is set
    PAND  X15, X7
    PADDB X3, X3              // x<<1
    PXOR  X7, X3
    MOVOU 48(SI)(AX*1), X7
    PXOR  X7, X3
    MOVOU X3, 48(DI)(AX*1)
    MOVOU 48(BX)(AX*1), X7
    PXOR  X3, X7
    MOVOU X7, 48(BX)(AX*1)
    MOVOU 48(R8)(AX*1), X7
    PXOR  X3, X7
    MOVOU X7, 48(R8)(AX*1)
    ADDQ  $64, AX
    JMP   vec64
vec16:
    CMPQ  AX, CX
    JEQ   stepDone
    MOVOU 0(DI)(AX*1), X0
    PXOR  X4, X4
    PCMPGTB X0, X4            // 0xff where the top bit is set
    PAND  X15, X4
    PADDB X0, X0              // x<<1
    PXOR  X4, X0
    MOVOU 0(SI)(AX*1), X4
    PXOR  X4, X0
    MOVOU X0, 0(DI)(AX*1)
    MOVOU 0(BX)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(BX)(AX*1)
    MOVOU 0(R8)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(R8)(AX*1)
    ADDQ  $16, AX
    JMP   vec16

zero64:
    CMPQ  AX, R11
    JEQ   zero16
    MOVOU 0(DI)(AX*1), X0
    PXOR  X4, X4
    PCMPGTB X0, X4            // 0xff where the top bit is set
    PAND  X15, X4
    PADDB X0, X0              // x<<1
    PXOR  X4, X0
    MOVOU X0, 0(DI)(AX*1)
    MOVOU 0(BX)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(BX)(AX*1)
    MOVOU 0(R8)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(R8)(AX*1)
    MOVOU 16(DI)(AX*1), X1
    PXOR  X5, X5
    PCMPGTB X1, X5            // 0xff where the top bit is set
    PAND  X15, X5
    PADDB X1, X1              // x<<1
    PXOR  X5, X1
    MOVOU X1, 16(DI)(AX*1)
    MOVOU 16(BX)(AX*1), X5
    PXOR  X1, X5
    MOVOU X5, 16(BX)(AX*1)
    MOVOU 16(R8)(AX*1), X5
    PXOR  X1, X5
    MOVOU X5, 16(R8)(AX*1)
    MOVOU 32(DI)(AX*1), X2
    PXOR  X6, X6
    PCMPGTB X2, X6            // 0xff where the top bit is set
    PAND  X15, X6
    PADDB X2, X2              // x<<1
    PXOR  X6, X2
    MOVOU X2, 32(DI)(AX*1)
    MOVOU 32(BX)(AX*1), X6
    PXOR  X2, X6
    MOVOU X6, 32(BX)(AX*1)
    MOVOU 32(R8)(AX*1), X6
    PXOR  X2, X6
    MOVOU X6, 32(R8)(AX*1)
    MOVOU 48(DI)(AX*1), X3
    PXOR  X7, X7
    PCMPGTB X3, X7            // 0xff where the top bit is set
    PAND  X15, X7
    PADDB X3, X3              // x<<1
    PXOR  X7, X3
    MOVOU X3, 48(DI)(AX*1)
    MOVOU 48(BX)(AX*1), X7
    PXOR  X3, X7
    MOVOU X7, 48(BX)(AX*1)
    MOVOU 48(R8)(AX*1), X7
    PXOR  X3, X7
    MOVOU X7, 48(R8)(AX*1)
    ADDQ  $64, AX
    JMP   zero64
zero16:
    CMPQ  AX, CX
    JEQ   stepDone
    MOVOU 0(DI)(AX*1), X0
    PXOR  X4, X4
    PCMPGTB X0, X4            // 0xff where the top bit is set
    PAND  X15, X4
    PADDB X0, X0              // x<<1
    PXOR  X4, X0
    MOVOU X0, 0(DI)(AX*1)
    MOVOU 0(BX)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(BX)(AX*1)
    MOVOU 0(R8)(AX*1), X4
    PXOR  X0, X4
    MOVOU X4, 0(R8)(AX*1)
    ADDQ  $16, AX
    JMP   zero16
stepDone:
    RET

DATA ·rowsNibbleMask<>+0(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·rowsNibbleMask<>+8(SB)/8, $0x0f0f0f0f0f0f0f0f
GLOBL ·rowsNibbleMask<>(SB), RODATA, $16

DATA ·rowsPoly<>+0(SB)/8, $0x1d1d1d1d1d1d1d1d
DATA ·rowsPoly<>+8(SB)/8, $0x1d1d1d1d1d1d1d1d
GLOBL ·rowsPoly<>(SB), RODATA, $16
