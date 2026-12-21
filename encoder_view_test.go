package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"sync"
	"testing"
)

func TestEncoderView(t *testing.T) {
	for _, tc := range []struct{ size, sym int }{
		{0, 7}, {1, 1}, {1, 7}, {13, 7}, {640, 64},
		{81*127 + 1, 127}, {100000, 768}, {1400*133 - 1, 1400},
	} {
		t.Run(fmt.Sprintf("size%d_sym%d", tc.size, tc.sym), func(t *testing.T) {
			r := NewRaptorQ(uint32(tc.sym))
			rnd := rand.New(rand.NewSource(23))
			var enc *Encoder
			var previous, snapshot, repair, saved []byte
			for round, view := range []bool{true, true, false, false, true, true} {
				// Leave nonzero bytes on both sides, even where a partial
				// source might otherwise be extended in place.
				raw := bytes.Repeat([]byte{0xa5}, tc.size+3+tc.sym)
				data := raw[3 : 3+tc.size]
				if round%2 == 1 {
					data = data[:len(data):len(data)]
				}
				if tc.size == 0 && round == 0 {
					data = nil
				}
				rnd.Read(data)
				before := bytes.Clone(raw)
				owned, err := r.CreateEncoder(data)
				if err != nil {
					t.Fatal(err)
				}
				ref := adaptiveReference(t, owned)
				switch {
				case round == 0:
					enc, err = r.CreateEncoderView(data)
				case view:
					err = enc.ResetView(data)
				default:
					err = enc.Reset(data)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(previous, snapshot) || !bytes.Equal(raw, before) {
					t.Fatalf("round %d: modified a caller buffer during reset", round)
				}
				if view {
					if cap(enc.data) != len(data) || len(data) > 0 && &enc.data[0] != &data[0] {
						t.Fatalf("round %d: encoder does not borrow the exact input", round)
					}
				} else {
					clear(data) // Reset owns a copy and must survive this.
				}

				k := enc.BaseSymbolsNum()
				if k != owned.BaseSymbolsNum() {
					t.Fatalf("round %d: got K=%d, want %d", round, k, owned.BaseSymbolsNum())
				}
				for id := uint32(0); id < k; id++ {
					got := enc.GenSymbol(id)
					if !bytes.Equal(got, ref(id)) {
						t.Fatalf("round %d: source %d differs", round, id)
					}
					off := int(id) * tc.sym
					borrow := view && off+tc.sym <= len(data)
					if (&got[0] == &data[off]) != borrow || cap(got) != tc.sym {
						t.Fatalf("round %d: wrong ownership or capacity for source %d", round, id)
					}
				}
				if view && len(enc.symbols) != 0 {
					t.Fatal("source requests initialized the repair table")
				}

				dst := bytes.Repeat([]byte{0xaa}, tc.sym+1)
				for i, off := range []uint32{0, 3, 15, 16, 79, 80, encoderRepairPrefix - 1, encoderRepairPrefix, encoderRepairPrefix + 1, 0, 1 << 20} {
					id := k + off
					want := ref(id)
					if !bytes.Equal(enc.GenSymbol(id), want) {
						t.Fatalf("round %d: repair %d differs", round, id)
					}
					if err := enc.GenSymbolInto(dst, id); err != nil || !bytes.Equal(dst[:tc.sym], want) || dst[tc.sym] != 0xaa {
						t.Fatalf("round %d: GenSymbolInto repair %d: %v", round, id, err)
					}
					if k > 0 {
						src := uint32(i%2) * (k - 1)
						if err := enc.GenSymbolInto(dst, src); err != nil || !bytes.Equal(dst[:tc.sym], ref(src)) || dst[tc.sym] != 0xaa {
							t.Fatalf("round %d: GenSymbolInto source %d: %v", round, src, err)
						}
					}
				}
				if !bytes.Equal(repair, saved) {
					t.Fatal("a repair returned before reset was overwritten")
				}
				repair = enc.GenSymbol(k)
				saved = bytes.Clone(repair)
				previous, snapshot = nil, nil
				if view {
					if !bytes.Equal(raw, before) {
						t.Fatalf("round %d: borrowed input or guard bytes changed", round)
					}
					previous, snapshot = raw, before
				}
			}
		})
	}
}

func TestEncoderViewWrongSize(t *testing.T) {
	r := NewRaptorQ(8)
	data := []byte("a new block")
	enc, err := r.CreateEncoderView(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, reset := range []func([]byte) error{enc.ResetView, enc.Reset} {
		if err := reset(data); err != nil {
			t.Fatal(err)
		}
		first := enc.GenSymbol(0)
		tail := bytes.Clone(enc.GenSymbol(1))
		repair := enc.GenSymbol(2)
		for _, bad := range []func([]byte) error{enc.Reset, enc.ResetView} {
			for _, n := range []int{0, len(data) - 1, len(data) + 1} {
				if err := bad(make([]byte, n)); err == nil {
					t.Fatalf("accepted a block of length %d", n)
				}
				if got := enc.GenSymbol(0); &got[0] != &first[0] || !bytes.Equal(got, data[:8]) ||
					!bytes.Equal(enc.GenSymbol(1), tail) || !bytes.Equal(enc.GenSymbol(2), repair) {
					t.Fatal("failed reset changed the current block")
				}
			}
		}
	}
}

func TestEncoderViewConcurrentBind(t *testing.T) {
	const k, sym = 1033, 129
	r := NewRaptorQ(sym)
	rnd := rand.New(rand.NewSource(29))
	var enc *Encoder
	for round, off := range []uint32{0, 16, encoderRepairPrefix - 1, encoderRepairPrefix} {
		data := make([]byte, k*sym-3)
		rnd.Read(data)
		owned, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, owned)
		if round == 0 {
			enc, err = r.CreateEncoderView(data)
		} else {
			err = enc.ResetView(data)
		}
		if err != nil {
			t.Fatal(err)
		}
		// Start readers on both sources and repairs while bindSources
		// creates or repopulates the row table for the first time.
		ids := []uint32{0, k + off, k - 1, k + off, k / 2, k + off, 1, k + off}
		want := make([][]byte, len(ids))
		for i, id := range ids {
			want[i] = ref(id)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		// Race short batches first, then grow to projection and promotion.
		counts := []int{1, 3, 4, 16, 68, encoderRepairPrefix, encoderRepairPrefix + 1}
		for _, count := range counts[:4+round] {
			expected := make([]byte, count*sym)
			for i := range count {
				copy(expected[i*sym:], ref(k+uint32(i)))
			}
			wg.Go(func() {
				dst := make([]byte, len(expected))
				<-start
				if err := enc.GenRepairSymbolsInto(dst); err != nil {
					t.Error(err)
				} else if !bytes.Equal(dst, expected) {
					t.Errorf("round %d: batch of %d differs", round, count)
				}
			})
		}
		for worker := range ids {
			wg.Go(func() {
				dst := make([]byte, sym)
				<-start
				for i := range ids {
					j := (worker + i) % len(ids)
					id := ids[j]
					var got []byte
					if worker%4 < 2 {
						got = enc.GenSymbol(id)
					} else {
						if err := enc.GenSymbolInto(dst, id); err != nil {
							t.Error(err)
							return
						}
						got = dst
					}
					if !bytes.Equal(got, want[j]) {
						t.Errorf("round %d: symbol %d differs", round, id)
						return
					}
				}
			})
		}
		close(start)
		wg.Wait()
	}
}
