package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"

	"github.com/xssnick/raptorq/internal/discmath"
)

// Compare both the MT outputs and the GAMMA accumulator after the final
// column. Offset each buffer so unaligned loads and stores are exercised.
func hdpcPair(t testing.TB, size uint64, width uint32) (func(), func()) {
	t.Helper()
	p, _, err := NewRaptorQ(width).calcParams(size)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := p.sourcePlan()
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(73))
	buffer := func(n, off uint32) ([]byte, func()) {
		data := make([]byte, off+n+32)
		rng.Read(data)
		before := bytes.Clone(data[:off])
		after := bytes.Clone(data[off+n:])
		return data[off : off+n : off+n], func() {
			t.Helper()
			if !bytes.Equal(data[:off], before) || !bytes.Equal(data[off+n:], after) {
				t.Fatalf("HDPC wrote outside a %d byte buffer", n)
			}
		}
	}
	src, checkSrc := buffer(plan.uSize*width, 3)
	dst, checkDst := buffer(p._H*width, 5)
	acc, checkAcc := buffer(width, 7)
	upper := &discmath.MatrixGF256{Rows: plan.uSize, Cols: width, Data: src}
	u := &discmath.MatrixGF256{Rows: p._H, Cols: width, Data: dst}
	stream := func() {
		p.hdpcStream(u, acc, plan.hdpcAB, func(col uint32) []byte {
			if r := plan.colInv[col]; r < plan.uSize {
				return upper.GetRow(r)
			}
			return nil
		})
	}
	tiled := func() {
		if !hdpcPayload(u, acc, plan, upper) {
			t.Skip("tiled HDPC requires AVX2")
		}
	}

	stream()
	want, wantAcc := bytes.Clone(dst), bytes.Clone(acc)
	rng.Read(dst)
	rng.Read(acc)
	original := bytes.Clone(src)
	tiled()
	checkSrc()
	checkDst()
	checkAcc()
	if !bytes.Equal(src, original) || !bytes.Equal(dst, want) || !bytes.Equal(acc, wantAcc) {
		t.Fatalf("HDPC mismatch for T=%d K'=%d", width, p._KPadded)
	}
	return stream, tiled
}

func TestHDPC(t *testing.T) {
	// Every possible remainder after a 256-byte tile.
	for w := uint32(256); w < 512; w++ {
		hdpcPair(t, 137*uint64(w), w)
	}
	for _, w := range []uint32{768, 1400, 1408} {
		for _, k := range []uint64{10, 300, 750, 1366, 2731} {
			hdpcPair(t, k*uint64(w), w)
		}
	}
	hdpcPair(t, 137*8192, 8192)
}

func TestHDPCFallback(t *testing.T) {
	// The streaming implementation must still see the original scratch
	// and output storage if the tiled implementation declines the width.
	for _, w := range []uint32{0, 255, 8193} {
		acc := bytes.Repeat([]byte{0x55}, int(w))
		u := discmath.NewMatrixGF256(10, w)
		for i := range u.Data {
			u.Data[i] = 0xaa
		}
		prev, prevAcc := bytes.Clone(u.Data), bytes.Clone(acc)
		if hdpcPayload(u, acc, nil, nil) || !bytes.Equal(u.Data, prev) || !bytes.Equal(acc, prevAcc) {
			t.Fatalf("HDPC fallback changed data for width %d", w)
		}
	}
}

func BenchmarkHDPC(b *testing.B) {
	for _, w := range []uint32{768, 1400} {
		for _, mb := range []uint64{1, 2} {
			stream, tiled := hdpcPair(b, mb<<20, w)
			for _, tc := range []struct {
				name string
				run  func()
			}{{"Row", stream}, {"Tile", tiled}} {
				b.Run(fmt.Sprintf("T%d/M%d/%s", w, mb, tc.name), func(b *testing.B) {
					b.SetBytes(int64(mb << 20))
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						tc.run()
					}
				})
			}
		}
	}
}
