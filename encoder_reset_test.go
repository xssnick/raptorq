package raptorq

import (
	"bytes"
	"math/rand"
	"testing"
)

func Test_EncoderReset(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	rnd := rand.New(rand.NewSource(1))
	for _, c := range []struct {
		size  int
		symSz uint32
	}{{0, 7}, {1, 1}, {13, 7}, {640, 64}, {100000, 768}, {150123, 1400}} {
		r := NewRaptorQ(c.symSz)
		data := make([]byte, c.size)
		enc, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		// Initialize the complete solution once before checking buffer reuse.
		enc.GenSymbol(enc.k + encoderRepairPrefix)
		rows, src, relaxed := &enc.symbols[0], &enc.symbols[0].Data[0], &enc.relaxed.Data[0]
		k := enc.BaseSymbolsNum()
		oldRepair := enc.GenSymbol(k)
		for round := 0; round < 3; round++ {
			rnd.Read(data)
			want, err := r.CreateEncoder(data)
			if err != nil {
				t.Fatal(err)
			}

			// Poison the old block, including the partial tail and all padding.
			for _, s := range enc.symbols {
				for i := range s.Data {
					s.Data[i] = 0xa5
				}
			}
			if round == 1 {
				encoderPlans.reset() // the plan may be evicted between blocks
			}
			if err := enc.Reset(data); err != nil {
				t.Fatal(err)
			}
			clear(data) // the encoder must own a copy
			if rows != &enc.symbols[0] || src != &enc.symbols[0].Data[0] || relaxed != &enc.relaxed.Data[0] {
				t.Fatal("Reset replaced the encoder buffers")
			}
			for id := uint32(0); id < k+20; id++ {
				if !bytes.Equal(enc.GenSymbol(id), want.GenSymbol(id)) {
					t.Fatalf("size %d symbol %d round %d: mismatch for id %d", c.size, c.symSz, round, id)
				}
			}
			enc.GenSymbol(k + encoderRepairPrefix)
			want.GenSymbol(k + encoderRepairPrefix)
			if !bytes.Equal(enc.relaxed.Data, want.relaxed.Data) {
				t.Fatalf("size %d symbol %d round %d: intermediate symbols differ", c.size, c.symSz, round)
			}
		}
		if !bytes.Equal(oldRepair, make([]byte, c.symSz)) {
			t.Fatal("Reset changed a repair symbol from the original zero block")
		}
	}
}

func Test_EncoderResetWrongSize(t *testing.T) {
	data := []byte("a new block")
	enc, err := NewRaptorQ(8).CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	src := bytes.Clone(enc.GenSymbol(0))
	repair := enc.GenSymbol(enc.BaseSymbolsNum())
	// Both off-by-one inputs still have the same number of symbols.
	for _, size := range []int{0, len(data) - 1, len(data) + 1} {
		if err := enc.Reset(make([]byte, size)); err == nil {
			t.Fatalf("Reset accepted a block of size %d", size)
		}
		if !bytes.Equal(enc.GenSymbol(0), src) || !bytes.Equal(enc.GenSymbol(enc.BaseSymbolsNum()), repair) {
			t.Fatal("failed Reset changed the encoder")
		}
	}
}

// Source-only reset. Benchmark_EncoderAdaptive also measures repair generation.
func Benchmark_ResetEncoder1MB(b *testing.B) {
	data := make([]byte, 1<<20)
	rand.New(rand.NewSource(1)).Read(data)
	enc, err := NewRaptorQ(768).CreateEncoder(data)
	if err != nil {
		b.Fatal(err)
	}
	if err := enc.Reset(data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := enc.Reset(data); err != nil {
			b.Fatal(err)
		}
	}
}
