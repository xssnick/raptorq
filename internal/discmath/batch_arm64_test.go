//go:build arm64 && !purego

package discmath

import (
	"bytes"
	"math/rand"
	"testing"
)

// The encoder puts the destinations next to each other. For a row width
// not divisible by 16, each row then has a different start alignment.
func TestNEONProducts(t *testing.T) {
	rnd := rand.New(rand.NewSource(77))
	const k = 5
	var coeff [4][]byte
	for i := range coeff {
		coeff[i] = make([]byte, k)
		rnd.Read(coeff[i])
	}
	for width := 127; width < 192; width++ {
		if HasFastAddProducts(uint32(width)) != (width >= 128) {
			t.Fatalf("unexpected NEON dispatch for %d bytes", width)
		}
		for n := 1; n <= 4; n++ {
			for off := 0; off < 16; off++ {
				src, checkSrc := guarded(rnd, k*width, 16-off)
				out, checkDst := guarded(rnd, n*width, 16+off)
				want := bytes.Clone(out)
				var dst [4][]byte
				for i := 0; i < n; i++ {
					dst[i] = out[i*width : (i+1)*width]
					for j, a := range coeff[i] {
						for b, x := range src[j*width : (j+1)*width] {
							want[i*width+b] ^= OctMul(a, x)
						}
					}
				}
				AddProducts(src, width, k, n, 0, &dst, &coeff)
				checkSrc(t)
				checkDst(t)
				if !bytes.Equal(out, want) {
					t.Fatalf("incorrect NEON result for width=%d n=%d offset=%d", width, n, off)
				}
			}
		}
	}
}
