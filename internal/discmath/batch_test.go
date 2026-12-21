package discmath

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

func TestAddProducts(t *testing.T) {
	rnd := rand.New(rand.NewSource(112))
	// Exercise every multiplier in each of the four table pairs.
	for _, size := range []int{0, 1, 15, 16, 31, 32, 33, 64, 96, 127, 128, 129, 224, 256, 768, 1024, 1400, 1408, 2048} {
		for a := 0; a < 256; a++ {
			var coeff [4][]byte
			for i := range coeff {
				coeff[i] = []byte{byte(a + 61*i)}
			}
			checkAddProducts(t, rnd, size, 1, 4, 0, &coeff)
		}
	}

	// Exercise each masked tail length with all four destination counts.
	lengths := []int{1, 31, 32, 64, 96, 127, 160, 255, 256, 257, 768, 1400, 1407}
	for size := 128; size < 160; size++ {
		lengths = append(lengths, size)
	}
	const offset = 3
	for _, size := range lengths {
		for _, k := range []int{0, 1, 7} {
			for n := 1; n <= 4; n++ {
				var coeff [4][]byte
				for i := 0; i < n; i++ {
					coeff[i] = make([]byte, offset+k)
					rnd.Read(coeff[i])
					if k > 1 {
						coeff[i][offset], coeff[i][offset+1] = 0, 1
					}
				}
				checkAddProducts(t, rnd, size, k, n, offset, &coeff)
			}
		}
	}
}

func TestAddProductsLarge(t *testing.T) {
	// Cross two batch boundaries, then exercise a row larger than a batch.
	rnd := rand.New(rand.NewSource(5))
	for _, tc := range []struct{ size, k, n int }{
		{1400, 1501, 4},
		{1<<20 + 1, 2, 1},
	} {
		const offset = 5
		var coeff [4][]byte
		for i := 0; i < tc.n; i++ {
			coeff[i] = make([]byte, offset+tc.k)
			rnd.Read(coeff[i])
		}
		checkAddProducts(t, rnd, tc.size, tc.k, tc.n, offset, &coeff)
	}
}

func checkAddProducts(t *testing.T, rnd *rand.Rand, size, k, n, offset int, coeff *[4][]byte) {
	t.Helper()
	src, checkSrc := guarded(rnd, k*size, 1+2*rnd.Intn(16))
	orig := bytes.Clone(src)
	var dst, want [4][]byte
	var check [4]func(*testing.T)
	for i := 0; i < n; i++ {
		dst[i], check[i] = guarded(rnd, size, 1+2*rnd.Intn(16))
		want[i] = bytes.Clone(dst[i])
		for j := 0; j < k; j++ {
			a := coeff[i][offset+j]
			for b, x := range src[j*size : (j+1)*size] {
				want[i][b] ^= OctMul(a, x)
			}
		}
	}
	AddProducts(src, size, k, n, offset, &dst, coeff)
	checkSrc(t)
	if !bytes.Equal(src, orig) {
		t.Fatalf("source modified for size=%d k=%d n=%d", size, k, n)
	}
	for i := 0; i < n; i++ {
		check[i](t)
		if !bytes.Equal(dst[i], want[i]) {
			t.Fatalf("size=%d k=%d n=%d dst=%d coefficients=%x: wrong result", size, k, n, i, coeff[i][offset:offset+min(k, 7)])
		}
	}
}

func TestAddProductsBounds(t *testing.T) {
	src := bytes.Repeat([]byte{1}, 64)
	var dst, coeff [4][]byte
	for i := range dst {
		dst[i] = make([]byte, 32)
		coeff[i] = []byte{1, 2, 3}
	}
	mustPanic := func(size, k, n, offset int) {
		t.Helper()
		defer func() {
			t.Helper()
			if recover() == nil {
				t.Fatal("expected a panic for invalid dimensions")
			}
			for _, row := range dst {
				for _, b := range row {
					if b != 0 {
						t.Fatal("updated a destination before validating all rows")
					}
				}
			}
		}()
		AddProducts(src, size, k, n, offset, &dst, &coeff)
	}
	mustPanic(-1, 2, 4, 1)
	mustPanic(32, -1, 4, 1)
	mustPanic(32, 2, 0, 1)
	mustPanic(32, 2, 5, 1)
	mustPanic(32, 2, 4, -1)
	mustPanic(32, math.MaxInt, 4, 1)
	mustPanic(32, 2, 4, math.MaxInt)
	for i := range dst {
		dst[i] = dst[i][:31]
		mustPanic(32, 2, 4, 1)
		dst[i] = dst[i][:32]
		coeff[i] = coeff[i][:2]
		mustPanic(32, 2, 4, 1)
		coeff[i] = coeff[i][:3]
	}
	src = src[:63]
	mustPanic(32, 2, 4, 1)
}
