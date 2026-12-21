package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"runtime"
	"testing"
)

func TestProjectionCountBoundaries(t *testing.T) {
	for _, tc := range []struct{ padded, want, arm uint32 }{
		{81, 384, 384}, {1535, 384, 384}, {1536, 512, 384}, {1539, 513, 384},
		{2639, 879, 659}, {2640, 880, 660}, {4991, 1663, 1247}, {4992, 1664, 1248},
		{6655, 1664, 1663}, {6656, 1664, 1664}, {56403, 1664, 1664},
	} {
		if runtime.GOARCH == "arm64" {
			tc.want = tc.arm
		}
		if got := projectionCount(tc.padded); got != tc.want {
			t.Errorf("projectionCount(%d) = %d, want %d", tc.padded, got, tc.want)
		}
	}
}

func TestEncoderProjectionLimit(t *testing.T) {
	// Test different symbol widths sharing the same K' and verify that the
	// encoder uses K' rather than K to choose its projection limit.
	for _, tc := range []struct{ k, padded, sym, limit uint32 }{
		{1522, 1522, 257, 0}, {1523, 1539, 257, 0}, {2605, 2640, 257, 0},
		{2605, 2640, 127, 384}, {2605, 2640, 128, 528}, {2605, 2640, 255, 528},
		{4955, 5008, 256, 0}, {6656, 6730, 257, 0},
	} {
		sym := tc.sym
		count := projectionCount(tc.padded)
		if tc.limit == 0 {
			tc.limit = count
		}
		t.Run(fmt.Sprintf("K%d/T%d", tc.k, sym), func(t *testing.T) {
			rnd := rand.New(rand.NewSource(405))
			data := make([]byte, tc.k*sym-3)
			rnd.Read(data)
			e, err := NewRaptorQ(sym).CreateEncoder(data)
			if err != nil {
				t.Fatal(err)
			}
			if e.params._KPadded != tc.padded {
				t.Fatalf("K' = %d, want %d", e.params._KPadded, tc.padded)
			}
			ref := adaptiveReference(t, e)
			dst := make([]byte, (tc.limit+1)*sym)
			batch := func(n uint32) {
				t.Helper()
				if err := e.GenRepairSymbolsInto(dst[:n*sym]); err != nil {
					t.Fatal(err)
				}
				for i := range n {
					if !bytes.Equal(dst[i*sym:(i+1)*sym], ref(tc.k+i)) {
						t.Fatalf("batch of %d differs from full solve at offset %d", n, i)
					}
				}
			}
			reset := func(previous uint32) {
				t.Helper()
				rnd.Read(data)
				if err := e.Reset(data); err != nil {
					t.Fatal(err)
				}
				if e.previous != previous || e.projected != nil || e.ready.Load() != 0 {
					t.Fatalf("stale state after Reset or wrong history: got %d, want %d", e.previous, previous)
				}
				ref = adaptiveReference(t, e)
			}

			batch(tc.limit)
			if e.projected == nil || len(e.projected.repairStarts) != int(count)+1 || e.ready.Load() != 0 {
				t.Fatalf("expected a plan of %d rows for limit %d", count, tc.limit)
			}
			firstFull := tc.k + tc.limit
			matrix := e.relaxed
			if !bytes.Equal(e.GenSymbol(firstFull), ref(firstFull)) || e.projected != nil || e.relaxed != matrix || e.ready.Load() != fullLong {
				t.Fatal("first repair beyond the projection failed to promote the matrix")
			}
			// A speculative full solve must not make the long prediction stick.
			reset(tc.limit + 1)
			if !bytes.Equal(e.GenSymbol(firstFull-1), ref(firstFull-1)) || e.ready.Load() != fullReady {
				t.Fatal("incorrect final projected ID after a long block")
			}
			reset(tc.limit)
			if !bytes.Equal(e.GenSymbol(firstFull-1), ref(firstFull-1)) || e.projected == nil {
				t.Fatal("failed to resume projection at the exact limit")
			}
			batch(tc.limit + 1)
			if e.projected != nil || e.ready.Load() != fullLong {
				t.Fatal("oversized batch failed to record a long block")
			}
		})
	}
}

// Measure a 20% repair batch and both sides of the warm projection limit.
func BenchmarkEncoderProjectionLimit(b *testing.B) {
	const sym = 768
	for _, size := range []int{2_000_000, 4 << 20} {
		r := NewRaptorQ(sym)
		data := make([]byte, size)
		rand.New(rand.NewSource(31)).Read(data)
		owned, err := r.CreateEncoder(data)
		if err != nil {
			b.Fatal(err)
		}
		ref := adaptiveReference(b, owned)
		limit := owned.projectionLimit()
		for _, n := range []uint32{owned.k / 5, limit, limit + 1} {
			b.Run(fmt.Sprintf("size%d/n%d", size, n), func(b *testing.B) {
				e, err := r.CreateEncoderView(data)
				if err != nil {
					b.Fatal(err)
				}
				dst := make([]byte, n*sym)
				run := func() {
					if err := e.ResetView(data); err != nil {
						b.Fatal(err)
					}
					if err := e.GenRepairSymbolsInto(dst); err != nil {
						b.Fatal(err)
					}
				}
				run()
				for i := range n {
					if !bytes.Equal(dst[i*sym:(i+1)*sym], ref(e.k+i)) {
						b.Fatalf("repair %d differs from full solve", i)
					}
				}
				b.SetBytes(int64(size))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					run()
				}
			})
		}
	}
}
