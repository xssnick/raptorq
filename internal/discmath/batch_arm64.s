//go:build arm64 && !purego
#include "textflag.h"

// Each coefficient selects a pair of 16-byte GF(256) multiplication tables.
// Keep separate load and store pointers for each destination, as in OctVecAdd.
#define SETUP(coeff, lo, hi, dst, rd, wr) \
    MOVBU.P 1(coeff), R14; \
    ADD R14<<4, R12, R16; \
    ADD R14<<4, R13, R17; \
    VLD1 (R16), [lo.B16]; \
    VLD1 (R17), [hi.B16]; \
    MOVD dst, rd; \
    MOVD rd, wr

// Split each source vector only once for all destinations. V8..V11 carry
// the low nibbles and V12..V15 the high nibbles.
#define SPLIT(src, low) \
    VAND V30.B16, src.B16, low.B16; \
    VUSHR $4, src.B16, src.B16

#define LOAD64 \
    VLD1.P 64(R0), [V12.B16, V13.B16, V14.B16, V15.B16]; \
    SPLIT(V12, V8); \
    SPLIT(V13, V9); \
    SPLIT(V14, V10); \
    SPLIT(V15, V11)

#define LOAD32 \
    VLD1.P 32(R0), [V12.B16, V13.B16]; \
    SPLIT(V12, V8); \
    SPLIT(V13, V9)

#define LOAD16 \
    VLD1.P 16(R0), [V12.B16]; \
    SPLIT(V12, V8)

// For r = t % 16, load the final 16 bytes before the main loop. Zero the
// first 16-r bytes, so the overlapping part contributes nothing to the XOR.
// Neither the source nor the destinations need padding past their ends.
#define LOAD_TAIL \
    ADD R24, R0, R16; \
    VLD1 (R16), [V12.B16]; \
    VAND V31.B16, V12.B16, V12.B16; \
    SPLIT(V12, V8)

#define LOOKUP(lo, hi, x, y, a, b) \
    VTBL x.B16, [lo.B16], a.B16; \
    VTBL y.B16, [hi.B16], b.B16

#define ACCUMULATE(a, b, d) \
    VEOR a.B16, b.B16, a.B16; \
    VEOR a.B16, d.B16, d.B16

#define MUL_ADD64(rd, wr, lo, hi) \
    VLD1.P 64(rd), [V16.B16, V17.B16, V18.B16, V19.B16]; \
    LOOKUP(lo, hi, V8, V12, V20, V24); \
    LOOKUP(lo, hi, V9, V13, V21, V25); \
    LOOKUP(lo, hi, V10, V14, V22, V26); \
    LOOKUP(lo, hi, V11, V15, V23, V27); \
    ACCUMULATE(V20, V24, V16); \
    ACCUMULATE(V21, V25, V17); \
    ACCUMULATE(V22, V26, V18); \
    ACCUMULATE(V23, V27, V19); \
    VST1.P [V16.B16, V17.B16, V18.B16, V19.B16], 64(wr)

#define MUL_ADD32(rd, wr, lo, hi) \
    VLD1.P 32(rd), [V16.B16, V17.B16]; \
    LOOKUP(lo, hi, V8, V12, V20, V24); \
    LOOKUP(lo, hi, V9, V13, V21, V25); \
    ACCUMULATE(V20, V24, V16); \
    ACCUMULATE(V21, V25, V17); \
    VST1.P [V16.B16, V17.B16], 32(wr)

#define MUL_ADD16(rd, wr, lo, hi) \
    VLD1.P 16(rd), [V16.B16]; \
    LOOKUP(lo, hi, V8, V12, V20, V24); \
    ACCUMULATE(V20, V24, V16); \
    VST1.P [V16.B16], 16(wr)

#define MUL_ADD_TAIL(rd, lo, hi) \
    ADD R24, rd, R16; \
    VLD1 (R16), [V16.B16]; \
    LOOKUP(lo, hi, V8, V12, V20, V24); \
    ACCUMULATE(V20, V24, V16); \
    VST1 [V16.B16], (R16)

#define NEXT_ROW(label) \
    ADD R23, R0; \
    SUBS $1, R2; \
    BNE label; \
    RET

// func addProductsAsm(src *byte, t, k, n int, d0, d1, d2, d3, c0, c1, c2, c3 *byte)
// k > 0, t >= 128. Dispatch once for n = 1..4 destinations. R0 advances
// through whole vectors, then skips the r tail bytes already processed.
// R23 = r, R24 = t-16, R25 = number of 64-byte blocks per source.
TEXT ·addProductsAsm(SB), NOSPLIT|NOFRAME, $0-96
    MOVD src+0(FP), R0
    MOVD t+8(FP), R1
    MOVD k+16(FP), R2
    MOVD n+24(FP), R3
    MOVD $·_OctMulLo(SB), R12
    MOVD $·_OctMulHi(SB), R13
    VMOVI $15, V30.B16
    AND $15, R1, R23
    MOVD $·batchTail<>(SB), R14
    ADD R23, R14
    VLD1 (R14), [V31.B16]
    SUB $16, R1, R24
    LSR $6, R1, R25
    MOVD c0+64(FP), R8
    CMP $1, R3
    BEQ row1
    MOVD c1+72(FP), R9
    CMP $2, R3
    BEQ row2
    MOVD c2+80(FP), R10
    CMP $3, R3
    BEQ row3
    MOVD c3+88(FP), R11

row4:
    SETUP(R8, V0, V1, d0+32(FP), R4, R19)
    SETUP(R9, V2, V3, d1+40(FP), R5, R20)
    SETUP(R10, V4, V5, d2+48(FP), R6, R21)
    SETUP(R11, V6, V7, d3+56(FP), R7, R22)
    CBZ R23, full4
    LOAD_TAIL
    MUL_ADD_TAIL(R4, V0, V1)
    MUL_ADD_TAIL(R5, V2, V3)
    MUL_ADD_TAIL(R6, V4, V5)
    MUL_ADD_TAIL(R7, V6, V7)
full4:
    MOVD R25, R15
loop4:
    LOAD64
    MUL_ADD64(R4, R19, V0, V1)
    MUL_ADD64(R5, R20, V2, V3)
    MUL_ADD64(R6, R21, V4, V5)
    MUL_ADD64(R7, R22, V6, V7)
    SUBS $1, R15
    BNE loop4
    TBZ $5, R1, sixteen4
    LOAD32
    MUL_ADD32(R4, R19, V0, V1)
    MUL_ADD32(R5, R20, V2, V3)
    MUL_ADD32(R6, R21, V4, V5)
    MUL_ADD32(R7, R22, V6, V7)
sixteen4:
    TBZ $4, R1, done4
    LOAD16
    MUL_ADD16(R4, R19, V0, V1)
    MUL_ADD16(R5, R20, V2, V3)
    MUL_ADD16(R6, R21, V4, V5)
    MUL_ADD16(R7, R22, V6, V7)
done4:
    NEXT_ROW(row4)

row3:
    SETUP(R8, V0, V1, d0+32(FP), R4, R19)
    SETUP(R9, V2, V3, d1+40(FP), R5, R20)
    SETUP(R10, V4, V5, d2+48(FP), R6, R21)
    CBZ R23, full3
    LOAD_TAIL
    MUL_ADD_TAIL(R4, V0, V1)
    MUL_ADD_TAIL(R5, V2, V3)
    MUL_ADD_TAIL(R6, V4, V5)
full3:
    MOVD R25, R15
loop3:
    LOAD64
    MUL_ADD64(R4, R19, V0, V1)
    MUL_ADD64(R5, R20, V2, V3)
    MUL_ADD64(R6, R21, V4, V5)
    SUBS $1, R15
    BNE loop3
    TBZ $5, R1, sixteen3
    LOAD32
    MUL_ADD32(R4, R19, V0, V1)
    MUL_ADD32(R5, R20, V2, V3)
    MUL_ADD32(R6, R21, V4, V5)
sixteen3:
    TBZ $4, R1, done3
    LOAD16
    MUL_ADD16(R4, R19, V0, V1)
    MUL_ADD16(R5, R20, V2, V3)
    MUL_ADD16(R6, R21, V4, V5)
done3:
    NEXT_ROW(row3)

row2:
    SETUP(R8, V0, V1, d0+32(FP), R4, R19)
    SETUP(R9, V2, V3, d1+40(FP), R5, R20)
    CBZ R23, full2
    LOAD_TAIL
    MUL_ADD_TAIL(R4, V0, V1)
    MUL_ADD_TAIL(R5, V2, V3)
full2:
    MOVD R25, R15
loop2:
    LOAD64
    MUL_ADD64(R4, R19, V0, V1)
    MUL_ADD64(R5, R20, V2, V3)
    SUBS $1, R15
    BNE loop2
    TBZ $5, R1, sixteen2
    LOAD32
    MUL_ADD32(R4, R19, V0, V1)
    MUL_ADD32(R5, R20, V2, V3)
sixteen2:
    TBZ $4, R1, done2
    LOAD16
    MUL_ADD16(R4, R19, V0, V1)
    MUL_ADD16(R5, R20, V2, V3)
done2:
    NEXT_ROW(row2)

row1:
    SETUP(R8, V0, V1, d0+32(FP), R4, R19)
    CBZ R23, full1
    LOAD_TAIL
    MUL_ADD_TAIL(R4, V0, V1)
full1:
    MOVD R25, R15
loop1:
    LOAD64
    MUL_ADD64(R4, R19, V0, V1)
    SUBS $1, R15
    BNE loop1
    TBZ $5, R1, sixteen1
    LOAD32
    MUL_ADD32(R4, R19, V0, V1)
sixteen1:
    TBZ $4, R1, done1
    LOAD16
    MUL_ADD16(R4, R19, V0, V1)
done1:
    NEXT_ROW(row1)

// A 16-byte load at offset r keeps the final r source bytes.
DATA ·batchTail<>+0(SB)/8, $0
DATA ·batchTail<>+8(SB)/8, $0
DATA ·batchTail<>+16(SB)/8, $0xffffffffffffffff
DATA ·batchTail<>+24(SB)/8, $0xffffffffffffffff
GLOBL ·batchTail<>(SB), RODATA, $32
