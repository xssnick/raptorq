//go:build amd64 && !purego

package discmath

import "unsafe"

var _Mul4bitPreCalc = calcOctMul4bitTable()
var hasVectorMul, hasAVX2 = detectSIMD()

// HasAVX2 reports whether AVX2 instructions are available to the
// payload kernels, including operating system support for YMM registers.
func HasAVX2() bool { return hasAVX2 }

func calcOctMul4bitTable() [256][32]uint8 {
	var result [256][32]uint8
	for m := 0; m < 256; m++ {
		for i := 0; i < 16; i++ {
			result[m][i] = _MulPreCalc[m][i]
			result[m][16+i] = _MulPreCalc[m][i<<4]
		}
	}
	return result
}

//go:noescape
func cpuid(eaxArg, ecxArg uint32) (eax, ebx, ecx, edx uint32)

//go:noescape
func xgetbv() (eax, edx uint32)

// The shuffle kernels need SSSE3 even for the last 16 bytes of an
// AVX2 call. The operating system must also preserve XMM and YMM state.
func detectSIMD() (ssse3, avx2 bool) {
	last, _, _, _ := cpuid(0, 0)
	if last < 1 {
		return false, false
	}
	_, _, ecx, _ := cpuid(1, 0)
	const (
		shuffle = 1 << 9
		osxsave = 1 << 27
		avx     = 1 << 28
	)
	if ecx&shuffle == 0 {
		return false, false
	}
	if last < 7 || ecx&(osxsave|avx) != osxsave|avx {
		return true, false
	}
	xcr0, _ := xgetbv()
	if xcr0&0x6 != 0x6 {
		return true, false
	}
	_, ebx, _, _ := cpuid(7, 0)
	return true, ebx&(1<<5) != 0
}

//go:noescape
func asmSSE2XORBlocks(x, y unsafe.Pointer, blocks int)

//go:noescape
func asmMulAdd(x, y unsafe.Pointer, table unsafe.Pointer, blocks int)

//go:noescape
func asmSSSE3Mul(x unsafe.Pointer, table unsafe.Pointer, blocks int)

//go:noescape
func asmAVX2XORBlocks(x, y unsafe.Pointer, blocks int)

func OctVecAdd(x, y []byte) {
	n := len(x)
	if len(y) < n {
		panic("discmath: source shorter than destination")
	}

	// Short coefficient rows need at most two unaligned word operations.
	// For 8..15 bytes the first and last words overlap. Compute both
	// results before storing so each overlapping byte is XORed only once.
	if n == 16 {
		d := (*[2]uint64)(unsafe.Pointer(&x[0]))
		s := (*[2]uint64)(unsafe.Pointer(&y[0]))
		d[0], d[1] = d[0]^s[0], d[1]^s[1]
		return
	}
	if n >= 8 && n < 16 {
		first := (*uint64)(unsafe.Pointer(&x[0]))
		last := (*uint64)(unsafe.Pointer(&x[n-8]))
		a := *first ^ *(*uint64)(unsafe.Pointer(&y[0]))
		b := *last ^ *(*uint64)(unsafe.Pointer(&y[n-8]))
		*first, *last = a, b
		return
	}

	i := 0
	if hasAVX2 {
		blocks := n / 32
		if blocks > 0 {
			asmAVX2XORBlocks(
				unsafe.Pointer(&x[0]),
				unsafe.Pointer(&y[0]),
				blocks,
			)
			i = blocks * 32
		}
	}

	blocks := (n - i) / 16
	if blocks > 0 {
		asmSSE2XORBlocks(
			unsafe.Pointer(&x[i]),
			unsafe.Pointer(&y[i]),
			blocks,
		)
		i += blocks * 16
	}

	// xor rest using 64-bit chunks first
	for ; i+8 <= n; i += 8 {
		*(*uint64)(unsafe.Pointer(&x[i])) ^= *(*uint64)(unsafe.Pointer(&y[i]))
	}
	for ; i < n; i++ {
		x[i] ^= y[i]
	}
}

func OctVecMul(vector []byte, multiplier uint8) {
	n := len(vector)
	if n == 0 {
		return
	}

	blocks := n / 16
	if !hasVectorMul {
		blocks = 0
	}
	if blocks > 0 {
		asmSSSE3Mul(
			unsafe.Pointer(&vector[0]),
			unsafe.Pointer(&_Mul4bitPreCalc[multiplier][0]),
			blocks,
		)
	}

	if i := blocks * 16; i < n {
		// pointer into the read-only global, a value copy would memmove 256B
		table := &_MulPreCalc[multiplier]
		for ; i < n; i++ {
			vector[i] = table[vector[i]]
		}
	}
}

func OctVecMulAdd(x, y []byte, multiplier uint8) {
	n := len(x)
	if len(y) < n {
		panic("discmath: source shorter than destination")
	}
	if n == 0 {
		return
	}
	blocks := n / 16
	if !hasVectorMul {
		blocks = 0
	}
	if blocks > 0 {
		asmMulAdd(
			unsafe.Pointer(&x[0]),
			unsafe.Pointer(&y[0]),
			unsafe.Pointer(&_Mul4bitPreCalc[multiplier][0]),
			blocks,
		)
	}
	if i := blocks * 16; i < n {
		full := &_MulPreCalc[multiplier]
		for ; i < n; i++ {
			x[i] ^= full[y[i]]
		}
	}
}
