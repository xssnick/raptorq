//go:build amd64 && !purego
#include "go_asm.h"
#include "textflag.h"

// acc = 2*acc ^ v. A signed comparison identifies bytes whose high bit
// was set before doubling. These require reduction by 0x1d in GF(256).
#define DOUBLE_ADD(off, reg) \
    VPCMPGTB reg, Y12, Y8; \
    VPAND Y13, Y8, Y8; \
    VPADDB reg, reg, reg; \
    VPXOR Y8, reg, reg; \
    VPXOR off(SI), reg, reg

// Both MT destinations receive the same accumulator bytes.
#define UPDATE(off, reg) \
    VPXOR off(BX), reg, Y9; \
    VMOVDQU Y9, off(BX); \
    VPXOR off(R8), reg, Y9; \
    VMOVDQU Y9, off(R8)

#define STEP(off, reg) \
    DOUBLE_ADD(off, reg); \
    UPDATE(off, reg)

#define LOAD_ROWS \
    MOVQ hdpcOp_v(R11), SI; \
    MOVQ hdpcOp_a(R11), BX; \
    MOVQ hdpcOp_b(R11), R8; \
    ADDQ AX, SI; \
    ADDQ AX, BX; \
    ADDQ AX, R8; \
    ADDQ $hdpcOp__size, R11

// func hdpcAsm(acc *byte, ops *hdpcOp, k, t int)
// k = 1..16, t >= 256. AX is the current byte offset, CX the remaining
// width, R9 and R10 bound the array of k hdpcOp records. Y0..Y7 hold
// disjoint 32-byte sections of the accumulator across the whole group.
TEXT ·hdpcAsm(SB), NOSPLIT, $0-32
    MOVQ acc+0(FP), DI
    MOVQ ops+8(FP), R9
    MOVQ k+16(FP), R10
    IMULQ $hdpcOp__size, R10
    ADDQ R9, R10
    MOVQ t+24(FP), CX
    VPXOR Y12, Y12, Y12
    VBROADCASTI128 ·hdpcPoly<>(SB), Y13
    XORQ AX, AX

block256:
    CMPQ CX, $256
    JL block128
    VMOVDQU 0(DI)(AX*1), Y0
    VMOVDQU 32(DI)(AX*1), Y1
    VMOVDQU 64(DI)(AX*1), Y2
    VMOVDQU 96(DI)(AX*1), Y3
    VMOVDQU 128(DI)(AX*1), Y4
    VMOVDQU 160(DI)(AX*1), Y5
    VMOVDQU 192(DI)(AX*1), Y6
    VMOVDQU 224(DI)(AX*1), Y7
    MOVQ R9, R11
row256:
    LOAD_ROWS
    STEP(0, Y0)
    STEP(32, Y1)
    STEP(64, Y2)
    STEP(96, Y3)
    STEP(128, Y4)
    STEP(160, Y5)
    STEP(192, Y6)
    STEP(224, Y7)
    CMPQ R11, R10
    JNE row256
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    VMOVDQU Y2, 64(DI)(AX*1)
    VMOVDQU Y3, 96(DI)(AX*1)
    VMOVDQU Y4, 128(DI)(AX*1)
    VMOVDQU Y5, 160(DI)(AX*1)
    VMOVDQU Y6, 192(DI)(AX*1)
    VMOVDQU Y7, 224(DI)(AX*1)
    ADDQ $256, AX
    SUBQ $256, CX
    JMP block256

block128:
    CMPQ CX, $128
    JL block64
    VMOVDQU 0(DI)(AX*1), Y0
    VMOVDQU 32(DI)(AX*1), Y1
    VMOVDQU 64(DI)(AX*1), Y2
    VMOVDQU 96(DI)(AX*1), Y3
    MOVQ R9, R11
row128:
    LOAD_ROWS
    STEP(0, Y0)
    STEP(32, Y1)
    STEP(64, Y2)
    STEP(96, Y3)
    CMPQ R11, R10
    JNE row128
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    VMOVDQU Y2, 64(DI)(AX*1)
    VMOVDQU Y3, 96(DI)(AX*1)
    ADDQ $128, AX
    SUBQ $128, CX

block64:
    CMPQ CX, $64
    JL block32
    VMOVDQU 0(DI)(AX*1), Y0
    VMOVDQU 32(DI)(AX*1), Y1
    MOVQ R9, R11
row64:
    LOAD_ROWS
    STEP(0, Y0)
    STEP(32, Y1)
    CMPQ R11, R10
    JNE row64
    VMOVDQU Y0, 0(DI)(AX*1)
    VMOVDQU Y1, 32(DI)(AX*1)
    ADDQ $64, AX
    SUBQ $64, CX

block32:
    CMPQ CX, $32
    JL partial
    VMOVDQU 0(DI)(AX*1), Y0
    MOVQ R9, R11
row32:
    LOAD_ROWS
    STEP(0, Y0)
    CMPQ R11, R10
    JNE row32
    VMOVDQU Y0, 0(DI)(AX*1)
    ADDQ $32, AX
    SUBQ $32, CX

partial:
    // For r = 1..31 remaining bytes, reuse the last in-bounds 32-byte
    // window. Mask out the previously processed prefix when updating the
    // two destinations and retain the original accumulator in that prefix.
    TESTQ CX, CX
    JE done
    LEAQ ·hdpcTail<>(SB), R11
    VMOVDQU (R11)(CX*1), Y14
    LEAQ -32(AX)(CX*1), AX
    VMOVDQU (DI)(AX*1), Y0
    MOVQ R9, R11
tail:
    LOAD_ROWS
    DOUBLE_ADD(0, Y0)
    VPAND Y14, Y0, Y1
    UPDATE(0, Y1)
    CMPQ R11, R10
    JNE tail
    VPXOR (DI)(AX*1), Y0, Y0
    VPAND Y14, Y0, Y0
    VPXOR (DI)(AX*1), Y0, Y0
    VMOVDQU Y0, (DI)(AX*1)
done:
    VZEROUPPER
    RET

DATA ·hdpcPoly<>+0(SB)/8, $0x1d1d1d1d1d1d1d1d
DATA ·hdpcPoly<>+8(SB)/8, $0x1d1d1d1d1d1d1d1d
GLOBL ·hdpcPoly<>(SB), RODATA, $16

DATA ·hdpcTail<>+0(SB)/8, $0
DATA ·hdpcTail<>+8(SB)/8, $0
DATA ·hdpcTail<>+16(SB)/8, $0
DATA ·hdpcTail<>+24(SB)/8, $0
DATA ·hdpcTail<>+32(SB)/8, $0xffffffffffffffff
DATA ·hdpcTail<>+40(SB)/8, $0xffffffffffffffff
DATA ·hdpcTail<>+48(SB)/8, $0xffffffffffffffff
DATA ·hdpcTail<>+56(SB)/8, $0xffffffffffffffff
GLOBL ·hdpcTail<>(SB), RODATA, $64
