//go:build amd64 && !purego
#include "textflag.h"

// Each coefficient selects two tables of 16 byte products, one for each
// source nibble. Broadcast both into the two independent VPSHUFB lanes.
#define TABLES(coeff, low, high) \
    MOVBQZX (coeff)(AX*1), R10; \
    SHLQ $5, R10; \
    VBROADCASTI128 (DX)(R10*1), low; \
    VBROADCASTI128 16(DX)(R10*1), high

#define SPLIT_BYTES \
    VPSRLW $4, Y8, Y9; \
    VPAND Y12, Y8, Y8; \
    VPAND Y12, Y9, Y9

#define LOAD_BLOCK(off) \
    VMOVDQU off(R9)(R10*1), Y8; \
    SPLIT_BYTES

// For r = t % 32, load the last 32 bytes and zero the first 32-r.
// Their product is zero, so the overlapping destination bytes are unchanged.
// Do this before the main loop to separate the overlapping stores.
#define LOAD_TAIL \
    MOVQ t+8(FP), R10; \
    SUBQ $32, R10; \
    VMOVDQU (R9)(R10*1), Y8; \
    VPAND Y13, Y8, Y8; \
    SPLIT_BYTES

#define MUL_ADD(off, dst, low, high) \
    VPSHUFB Y8, low, Y10; \
    VPSHUFB Y9, high, Y11; \
    VPXOR Y10, Y11, Y11; \
    VPXOR off(dst)(R10*1), Y11, Y11; \
    VMOVDQU Y11, off(dst)(R10*1)

#define NEXT_ROW(label) \
    ADDQ t+8(FP), R9; \
    INCQ AX; \
    CMPQ AX, k+16(FP); \
    JNE label; \
    VZEROUPPER; \
    RET

// func addProductsAsm(src *byte, t, k, n int, d0, d1, d2, d3, c0, c1, c2, c3 *byte)
// k > 0, t >= 32. Select the loop once for n = 1..4 outputs.
// AX indexes the coefficients, R9 points to the current source row,
// R10 is its byte offset, and CX is the end of its full 32-byte blocks.
// All destinations share the low and high source nibbles in Y8 and Y9.
TEXT ·addProductsAsm(SB), NOSPLIT, $0-96
    MOVQ src+0(FP), R9
    MOVQ t+8(FP), CX
    LEAQ ·_Mul4bitPreCalc(SB), DX
    VBROADCASTI128 ·batchMask<>(SB), Y12
    MOVQ CX, R10
    ANDQ $31, R10
    LEAQ ·batchTail<>(SB), AX
    VMOVDQU (AX)(R10*1), Y13
    ANDQ $-32, CX
    XORQ AX, AX
    MOVQ n+24(FP), R10
    MOVQ d0+32(FP), DI
    MOVQ c0+64(FP), R11
    CMPQ R10, $1
    JE row1
    MOVQ d1+40(FP), SI
    MOVQ c1+72(FP), R12
    CMPQ R10, $2
    JE row2
    MOVQ d2+48(FP), BX
    MOVQ c2+80(FP), R13
    CMPQ R10, $3
    JE row3
    MOVQ d3+56(FP), R8

row4:
    TABLES(R11, Y0, Y1)
    TABLES(R12, Y2, Y3)
    TABLES(R13, Y4, Y5)
    MOVQ c3+88(FP), R10
    TABLES(R10, Y6, Y7)
    CMPQ CX, t+8(FP)
    JE blocks4
    LOAD_TAIL
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
    MUL_ADD(0, BX, Y4, Y5)
    MUL_ADD(0, R8, Y6, Y7)
blocks4:
    XORQ R10, R10
loop4:
    LOAD_BLOCK(0)
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
    MUL_ADD(0, BX, Y4, Y5)
    MUL_ADD(0, R8, Y6, Y7)
    ADDQ $32, R10
    CMPQ R10, CX
    JNE loop4
    NEXT_ROW(row4)

row3:
    TABLES(R11, Y0, Y1)
    TABLES(R12, Y2, Y3)
    TABLES(R13, Y4, Y5)
    CMPQ CX, t+8(FP)
    JE blocks3
    LOAD_TAIL
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
    MUL_ADD(0, BX, Y4, Y5)
blocks3:
    XORQ R10, R10
loop3:
    LOAD_BLOCK(0)
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
    MUL_ADD(0, BX, Y4, Y5)
    ADDQ $32, R10
    CMPQ R10, CX
    JNE loop3
    NEXT_ROW(row3)

row2:
    TABLES(R11, Y0, Y1)
    TABLES(R12, Y2, Y3)
    CMPQ CX, t+8(FP)
    JE blocks2
    LOAD_TAIL
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
blocks2:
    XORQ R10, R10
loop2:
    LOAD_BLOCK(0)
    MUL_ADD(0, DI, Y0, Y1)
    MUL_ADD(0, SI, Y2, Y3)
    ADDQ $32, R10
    CMPQ R10, CX
    JNE loop2
    NEXT_ROW(row2)

row1:
    TABLES(R11, Y0, Y1)
    CMPQ CX, t+8(FP)
    JE blocks1
    LOAD_TAIL
    MUL_ADD(0, DI, Y0, Y1)
blocks1:
    XORQ R10, R10
    MOVQ CX, R12
    ANDQ $-128, R12
    JE loop1
wide1:
    LOAD_BLOCK(0)
    MUL_ADD(0, DI, Y0, Y1)
    LOAD_BLOCK(32)
    MUL_ADD(32, DI, Y0, Y1)
    LOAD_BLOCK(64)
    MUL_ADD(64, DI, Y0, Y1)
    LOAD_BLOCK(96)
    MUL_ADD(96, DI, Y0, Y1)
    ADDQ $128, R10
    CMPQ R10, R12
    JNE wide1
    CMPQ R10, CX
    JE done1
loop1:
    LOAD_BLOCK(0)
    MUL_ADD(0, DI, Y0, Y1)
    ADDQ $32, R10
    CMPQ R10, CX
    JNE loop1
done1:
    NEXT_ROW(row1)

DATA ·batchMask<>+0(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·batchMask<>+8(SB)/8, $0x0f0f0f0f0f0f0f0f
GLOBL ·batchMask<>(SB), RODATA, $16

// A load at offset r leaves the last r source bytes intact.
DATA ·batchTail<>+0(SB)/8, $0
DATA ·batchTail<>+8(SB)/8, $0
DATA ·batchTail<>+16(SB)/8, $0
DATA ·batchTail<>+24(SB)/8, $0
DATA ·batchTail<>+32(SB)/8, $0xffffffffffffffff
DATA ·batchTail<>+40(SB)/8, $0xffffffffffffffff
DATA ·batchTail<>+48(SB)/8, $0xffffffffffffffff
DATA ·batchTail<>+56(SB)/8, $0xffffffffffffffff
GLOBL ·batchTail<>(SB), RODATA, $64
