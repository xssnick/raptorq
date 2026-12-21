package discmath

import (
	"bytes"
	"math/rand"
	"slices"
	"testing"
)

// Compare the complete LU representation, including singular systems.
// A missing binary column forces a handoff to GF(256) before the last
// binary row. The ordinary LUFactor provides the expected pivot sequence.
func TestPackedLUParity(t *testing.T) {
	rnd := rand.New(rand.NewSource(4191))
	for _, n := range []uint32{0, 1, 7, 8, 9, 15, 16, 31, 32, 33, 55, 63, 64, 65, 86, 127, 128, 129, 155, 191, 192, 193, 255, 256, 257, 513} {
		for _, extra := range []uint32{0, 2, 16} {
			for _, h := range []uint32{0, 1, 10} {
				if h > n+extra {
					continue
				}
				checkPackedLU(t, rnd, n, extra, h, false)
				checkPackedLU(t, rnd, n, extra, h, true)
			}
		}
	}
}

func checkPackedLU(t *testing.T, rnd *rand.Rand, n, extra, h uint32, missing bool) {
	t.Helper()
	rows := n + extra
	lower := rows - h
	full := NewMatrixGF256(rows, n)
	rnd.Read(full.Data)
	packed := NewPlainMatrixGF2(lower, (n+63)&^63)
	for i := uint32(0); i < lower; i++ {
		row := full.GetRow(i)
		for j := range row {
			row[j] &= 1
			if missing && uint32(j) == n/3 {
				row[j] = 0
			}
			if row[j] == 1 {
				packed.Set(i, uint32(j))
			}
		}
	}

	// The caller uses dirty arena storage and only constructs the dense
	// equations once the packed prefix is available.
	gf := NewMatrixGF256(rows, n)
	rnd.Read(gf.Data)
	perm := make([]uint32, rows)
	scale := make([]byte, n)
	prefix := FactorBinaryPrefix(packed, gf, perm, scale)
	copy(gf.Data[lower*n:], full.Data[lower*n:])
	err := CompleteFactor(gf, perm, scale, lower, prefix)

	refPerm := make([]uint32, rows)
	refScale := make([]byte, n)
	refErr := LUFactor(full, refPerm, refScale)
	if err != refErr || !bytes.Equal(full.Data, gf.Data) || !slices.Equal(perm, refPerm) || !bytes.Equal(scale, refScale) {
		t.Fatalf("matrix mismatch n=%d extra=%d h=%d missing=%t prefix=%d err=%v ref=%v", n, extra, h, missing, prefix, err, refErr)
	}
	if err != nil {
		return
	}

	wantPrefix := uint32(0)
	for wantPrefix < n && refPerm[wantPrefix] < lower {
		wantPrefix++
	}
	if prefix != wantPrefix {
		t.Fatalf("n=%d extra=%d h=%d missing=%t prefix=%d, want %d", n, extra, h, missing, prefix, wantPrefix)
	}
	d := NewMatrixGF256(rows, 37)
	want := NewMatrixGF256(rows, 37)
	rnd.Read(d.Data)
	copy(want.Data, d.Data)
	idx := make([]uint32, 2*n)
	muls := make([]byte, n)
	LUSolve(full, want, refPerm, refScale, idx, muls)
	LUSolveMixed(gf, d, perm, scale, idx, muls, lower)
	if !bytes.Equal(d.Data, want.Data) {
		t.Fatalf("replay mismatch n=%d extra=%d h=%d missing=%t prefix=%d", n, extra, h, missing, prefix)
	}
}

// A triangular pass reads earlier rows of the same matrix. The next pass
// reads the same rows into a separate, word-padded destination.
func TestGF2RowAddMany(t *testing.T) {
	rnd := rand.New(rand.NewSource(113))
	for n := uint32(1); n <= 265; n++ {
		for _, padded := range []bool{false, true} {
			src := NewPlainMatrixGF2(6, n)
			dst := src
			if padded {
				dst = NewPlainMatrixGF2(6, (n+63)&^63)
				rnd.Read(dst.data)
			}
			rnd.Read(src.data)
			for _, idx := range [][]uint32{nil, {1}, {4, 0, 2, 2, 4, 3}} {
				want := bytes.Clone(dst.data)
				for _, j := range idx {
					for i, x := range src.GetRow(j) {
						want[5*int(dst.rowSize)+i] ^= x
					}
				}
				dst.RowAddMany(5, src, idx)
				if !bytes.Equal(dst.data, want) {
					t.Fatalf("cols=%d padded=%t idx=%v: result or padding changed", n, padded, idx)
				}
			}
		}
	}
}
