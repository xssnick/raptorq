package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"sync"
	"testing"
)

// Always solve the full system, independent of the encoder's current path.
func adaptiveReference(t testing.TB, enc *Encoder) func(uint32) []byte {
	t.Helper()
	p := enc.params
	c, err := p.solveSource(enc.symbols)
	if err != nil {
		t.Fatal(err)
	}
	return func(id uint32) []byte {
		if id >= enc.k {
			id += p._KPadded - enc.k
		}
		return p.genSymbol(c, enc.symbolSz, id)
	}
}

func TestEncoderAdaptiveConcurrent(t *testing.T) {
	rnd := rand.New(rand.NewSource(6330))
	for _, c := range []struct{ k, size int }{{1, 7}, {75, 31}, {81, 127}, {1033, 129}, {1366, 768}} {
		data := make([]byte, c.k*c.size-3)
		rnd.Read(data)
		enc, err := NewRaptorQ(uint32(c.size)).CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		k := enc.BaseSymbolsNum()
		// Alternate short prefixes and long runs. The final source is
		// truncated. Repeat requests before and after crossing each prefix.
		for round, n := range []int{4, 273, 1, 16, encoderRepairPrefix, 4, encoderRepairPrefix + 1} {
			if round != 0 {
				rnd.Read(data)
				if err := enc.Reset(data); err != nil {
					t.Fatal(err)
				}
			}
			ids := []uint32{0, k, k - 1, k}
			for i := 0; i < n; i++ {
				ids = append(ids, k+uint32(i))
			}
			if n > encoderRepairPrefix {
				// One reader can request a far ID on a freshly reset block.
				ids[0] = k + (1 << 20)
				ids = append(ids, 0, k+encoderRepairPrefix-1, k+16, k+15, k+4, k+3, k)
			}
			if round%2 != 0 {
				rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
			}
			ref := adaptiveReference(t, enc)
			want := make([][]byte, len(ids))
			for i, id := range ids {
				want[i] = ref(id)
			}

			// Both APIs race to initialize the same block. Reset only once
			// every reader has finished with its view of the source data.
			start := make(chan struct{})
			var wg sync.WaitGroup
			for worker := 0; worker < 6; worker++ {
				wg.Go(func() {
					dst := bytes.Repeat([]byte{0xa5}, c.size+1)
					<-start
					for j := range ids {
						i := (j + worker*len(ids)/6) % len(ids)
						id := ids[i]
						var got []byte
						if worker%2 == 0 {
							got = enc.GenSymbol(id)
						} else {
							if err := enc.GenSymbolInto(dst, id); err != nil {
								t.Error(err)
								return
							}
							got = dst[:c.size]
						}
						if !bytes.Equal(got, want[i]) || dst[c.size] != 0xa5 {
							t.Errorf("K=%d T=%d round=%d worker=%d ID=%d: symbol mismatch", k, c.size, round, worker, id)
							return
						}
					}
				})
			}
			close(start)
			wg.Wait()
		}
	}
}

// Include Reset and the requested number of repairs. Alternate two input
// blocks and check both against a full solve before starting the timer.
func Benchmark_EncoderAdaptive(b *testing.B) {
	const size, sym, maxRepairs = 1 << 20, 768, 273
	r := NewRaptorQ(sym)
	rnd := rand.New(rand.NewSource(42))
	var blocks, want [2][]byte
	for i := range blocks {
		blocks[i] = make([]byte, size)
		rnd.Read(blocks[i])
		enc, err := r.CreateEncoder(blocks[i])
		if err != nil {
			b.Fatal(err)
		}
		ref := adaptiveReference(b, enc)
		want[i] = make([]byte, 0, maxRepairs*sym)
		for j := uint32(0); j < maxRepairs; j++ {
			want[i] = append(want[i], ref(enc.BaseSymbolsNum()+j)...)
		}
	}
	for _, n := range []int{0, 1, 4, 8, 16, 68, 80, maxRepairs} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			enc, err := r.CreateEncoder(blocks[0])
			if err != nil {
				b.Fatal(err)
			}
			k := enc.BaseSymbolsNum()
			dst := make([]byte, n*sym)
			encode := func(data []byte) {
				if err := enc.Reset(data); err != nil {
					b.Fatal(err)
				}
				for i := 0; i < n; i++ {
					if err := enc.GenSymbolInto(dst[i*sym:(i+1)*sym], k+uint32(i)); err != nil {
						b.Fatal(err)
					}
				}
			}
			for i, block := range blocks {
				encode(block)
				if !bytes.Equal(dst, want[i][:len(dst)]) || !bytes.Equal(enc.GenSymbol(0), block[:sym]) {
					b.Fatal("encoded block differs from reference")
				}
			}
			b.SetBytes(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				encode(blocks[i&1])
			}
		})
	}
}

// Reading source symbols, even across resets, must never touch the solve
// cache. Each later stage is also checked against an independent full solve.
func TestEncoderStages(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const size, tSize = 1 << 20, 768
	r := NewRaptorQ(tSize)
	data := make([]byte, size)
	rand.New(rand.NewSource(6)).Read(data)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	k := enc.k
	for round := 0; round < 2; round++ {
		for i := uint32(0); i < k; i++ {
			_ = enc.GenSymbol(i)
		}
		if n, _ := planCacheState(); n != 0 || enc.relaxed != nil || len(enc.direct) != 0 {
			t.Fatal("source-only encoding prepared repairs")
		}
		if err := enc.Reset(data); err != nil {
			t.Fatal(err)
		}
	}

	ref := adaptiveReference(t, enc)
	var buf [tSize]byte
	if err := enc.GenRepairSymbolsInto(nil); err != nil {
		t.Fatal(err)
	}
	if err := enc.GenRepairSymbolsInto(buf[:tSize-1]); err == nil || enc.high != 0 {
		t.Fatal("partial output was accepted or changed the block")
	}
	if err := enc.GenRepairSymbolsInto(buf[:]); err != nil || enc.relaxed != nil || !bytes.Equal(buf[:], ref(k)) {
		t.Fatal("single repair did not use a direct product", err)
	}
	first := enc.GenSymbol(k)
	last := k + encoderRepairPrefix - 1
	if got := enc.GenSymbol(last); !bytes.Equal(got, ref(last)) || enc.projected == nil {
		t.Fatal("projected repair mismatch")
	}
	matrix := enc.relaxed
	encoderPlans.reset()
	if got := enc.GenSymbol(last + 1); !bytes.Equal(got, ref(last+1)) || enc.relaxed != matrix || enc.projected != nil || enc.ready.Load() == 0 {
		t.Fatal("promotion to the complete matrix failed")
	}
	if !bytes.Equal(first, enc.GenSymbol(k)) || !bytes.Equal(enc.GenSymbol(last), ref(last)) {
		t.Fatal("earlier repair changed after promotion")
	}
}

func TestRepairBatches(t *testing.T) {
	rnd := rand.New(rand.NewSource(234))
	for _, tc := range []struct{ k, t int }{
		{1, 7}, {76, 33}, {81, 127}, {257, 128}, {257, 129}, {257, 159}, {1033, 768}, {1366, 1400},
	} {
		r := NewRaptorQ(uint32(tc.t))
		data := make([]byte, tc.k*tc.t-1)
		rnd.Read(data)
		owned, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, owned)
		want := make([]byte, (encoderRepairPrefix+1)*tc.t)
		for i := 0; i <= encoderRepairPrefix; i++ {
			copy(want[i*tc.t:], ref(owned.k+uint32(i)))
		}
		e, err := r.CreateEncoderView(data)
		if err != nil {
			t.Fatal(err)
		}
		bad := bytes.Repeat([]byte{0xcc}, tc.t+1)
		if err := e.GenRepairSymbolsInto(bad); err == nil || !bytes.Equal(bad, bytes.Repeat([]byte{0xcc}, tc.t+1)) {
			t.Fatal("invalid batch length must fail without writing")
		}
		if err := e.GenRepairSymbolsInto(nil); err != nil || len(e.symbols) != 0 {
			t.Fatal("empty batch must leave repair state untouched")
		}
		for _, count := range []int{
			0, 1, 2, 3, 4, 2, 5, 7, 8, 9, 12, 13, 14, 15, 16, 17, 68, 80, 81,
			encoderRepairPrefix - 1, encoderRepairPrefix, encoderRepairPrefix + 1, 8,
		} {
			dst := bytes.Repeat([]byte{0xcc}, count*tc.t+2)
			if err := e.GenRepairSymbolsInto(dst[1 : len(dst)-1]); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(dst[1:len(dst)-1], want[:count*tc.t]) || dst[0] != 0xcc || dst[len(dst)-1] != 0xcc {
				t.Fatalf("K=%d T=%d count=%d: incorrect batch or guard bytes", tc.k, tc.t, count)
			}
		}
	}
}

// Start each block with a single request using the previous block's estimate,
// then change the group width with a batch and re-read the original repair.
func TestEncoderRepairHistory(t *testing.T) {
	const prefix = encoderRepairPrefix
	requests := []struct{ offset, batch int }{
		{0, 0}, {0, 3}, {3, 1}, {0, 6}, {5, 5}, {7, 15}, {15, 16}, {14, 13}, {15, 17},
		{16, prefix - 1}, {prefix - 1, prefix}, {0, prefix + 1}, {0, 1}, {0, 4},
	}
	rnd := rand.New(rand.NewSource(71))
	for _, tc := range []struct{ sym, trim int }{{160, 0}, {193, 5}} {
		r := NewRaptorQ(uint32(tc.sym))
		var enc *Encoder
		var previous uint32
		for round, q := range requests {
			data := make([]byte, 97*tc.sym-tc.trim)
			rnd.Read(data)
			owned, err := r.CreateEncoder(data)
			if err != nil {
				t.Fatal(err)
			}
			ref := adaptiveReference(t, owned)
			switch {
			case round == 0:
				enc, err = r.CreateEncoderView(data)
			case round%2 == 0:
				err = enc.ResetView(data)
			default:
				err = enc.Reset(data)
			}
			if err != nil {
				t.Fatal(err)
			}
			if enc.previous != previous || enc.valid != 0 || enc.projected != nil || enc.ready.Load() != 0 {
				t.Fatalf("T=%d round=%d: stale repair state or wrong history, got %d want %d", tc.sym, round, enc.previous, previous)
			}
			id := enc.k + uint32(q.offset)
			first, want := enc.GenSymbol(id), ref(id)
			dst := make([]byte, q.batch*tc.sym)
			if err := enc.GenRepairSymbolsInto(dst); err != nil {
				t.Fatal(err)
			}
			for i := range q.batch {
				if !bytes.Equal(dst[i*tc.sym:(i+1)*tc.sym], ref(enc.k+uint32(i))) {
					t.Fatalf("T=%d round=%d: batch of %d differs at %d", tc.sym, round, q.batch, i)
				}
			}
			again := make([]byte, tc.sym)
			if err := enc.GenSymbolInto(again, id); err != nil || !bytes.Equal(first, want) || !bytes.Equal(again, want) {
				t.Fatalf("T=%d round=%d: repair %d differs across batch of %d: %v", tc.sym, round, id, q.batch, err)
			}
			previous = uint32(max(q.offset+1, q.batch))
		}
	}
}
