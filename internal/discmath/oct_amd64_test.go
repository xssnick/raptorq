//go:build amd64 && !purego

package discmath

import (
	"bytes"
	"math/rand"
	"testing"
)

// Exercise the same scalar references as the normal dispatch tests. Only
// disable features, so these tests also work on older amd64 machines.
func TestAMD64Fallbacks(t *testing.T) {
	// These flags are global. Keep these tests sequential.
	ssse3, avx2 := hasVectorMul, hasAVX2
	defer func() { hasVectorMul, hasAVX2 = ssse3, avx2 }()
	hasAVX2 = false
	if HasAVX2() {
		t.Fatal("AVX2 is still enabled")
	}
	t.Run("Dispatch", TestAddProductsDispatch)
	check := func(t *testing.T) {
		t.Run("Vectors", TestOctVec_AllLengths)
		t.Run("Rows", TestOctVecAddRows)
		t.Run("HDPC", TestOctHdpcStep)
		t.Run("Products", TestAddProducts)
	}
	if ssse3 {
		t.Run("SSSE3", check)
	}
	hasVectorMul = false
	t.Run("SSE2", check)
}

func TestAddProductsDispatch(t *testing.T) {
	for size := uint32(0); size <= 1500; size++ {
		want := hasAVX2 && (size == 32 || size == 64 || size == 96 || size >= 128)
		if HasFastAddProducts(size) != want {
			t.Fatalf("unexpected AddProducts dispatch for %d bytes, AVX2=%t", size, hasAVX2)
		}
	}
}

// The two word-sized XORs overlap for short inputs. Neither store may
// change the bytes used to compute the other word, even for x == y.
func TestOctVecAddShort(t *testing.T) {
	rnd := rand.New(rand.NewSource(81))
	for n := 8; n <= 16; n++ {
		for _, delta := range []int{-3, 0, 1, n + 2} {
			buf := make([]byte, 2*n+32)
			rnd.Read(buf)
			const off = 7
			x := buf[off : off+n : off+n]
			y := buf[off+delta : off+delta+n : off+delta+n]
			want := bytes.Clone(buf)
			for i := range x {
				want[off+i] ^= y[i]
			}
			OctVecAdd(x, y)
			if !bytes.Equal(buf, want) {
				t.Fatalf("incorrect short XOR for n=%d source offset=%d", n, delta)
			}
		}
	}
}
