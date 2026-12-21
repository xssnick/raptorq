package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"sync"
	"testing"
)

// Alternate paths and payloads on one decoder. Missing positions, including
// the truncated tail, can still contain bytes from the preceding block.
func TestDecodeMissing(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const k = 1033
	rnd := rand.New(rand.NewSource(91))
	for _, tSize := range []uint32{7, 768, 1400} {
		r := NewRaptorQ(tSize)
		data := make([]byte, k*tSize-3)
		enc, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enc.params.sourcePlan(); err != nil {
			t.Fatal(err)
		}
		dec, err := r.CreateDecoder(uint32(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		dst := make([]byte, len(data)+1)
		for _, tc := range []struct {
			lost, start int
			small       bool
		}{
			{1, 0, true}, {8, 0, true}, {9, 3, true}, {12, 0, true}, {13, 0, true},
			{16, 0, true}, {32, 46, true}, {33, 0, true}, {78, 0, true}, {79, 0, true},
			{90, 0, true}, {91, 0, false}, // m² crosses 8K
			{4, 14, true}, {2, 77, true}, {2, 156, true}, {2, 157, false},
			{1, 1000000, false}, {1, 0, true},
		} {
			rnd.Read(data)
			if err := enc.Reset(data); err != nil {
				t.Fatal(err)
			}
			dec.Reset()
			ids := rnd.Perm(k - 1)[tc.lost-1:] // the last symbol is also lost
			for _, j := range rnd.Perm(tc.lost + 2) {
				ids = append(ids, k+tc.start+j)
			}
			rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
			for _, j := range ids {
				id := uint32(j)
				if _, err := dec.AddSymbol(id, enc.GenSymbol(id)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := dec.AddSymbol(k+uint32(tc.start), make([]byte, tSize)); err != nil {
				t.Fatal(err)
			}
			clear(dst)
			if ok := dec.decodeMissing(dst[:len(data)]); ok != tc.small || ok && !bytes.Equal(dst[:len(data)], data) {
				t.Fatalf("size %d lost %d offset %d: small decode %v", tSize, tc.lost, tc.start, ok)
			}
			clear(dst)
			dst[len(data)] = 0xa5
			if ok, err := dec.DecodeInto(dst); !ok || err != nil || !bytes.Equal(dst[:len(data)], data) || dst[len(data)] != 0xa5 {
				t.Fatalf("DecodeInto size %d lost %d offset %d: ok=%v err=%v", tSize, tc.lost, tc.start, ok, err)
			}
			if ok, got, err := dec.Decode(); !ok || err != nil || !bytes.Equal(got, data) {
				t.Fatalf("Decode size %d lost %d offset %d: ok=%v err=%v", tSize, tc.lost, tc.start, ok, err)
			}
		}
	}
}

// Each case supplies exactly K symbols. A nonzero prefix is the number of
// generator rows needed by the small solve. Ineligible inputs must leave
// both the destination and the coefficient cache untouched.
func TestDecodeMissingLimits(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const symSz = 19
	for _, tc := range []struct {
		k, lost, start, prefix uint32
	}{
		{75, 9, 0, 0},  // K' = 75 has no projection
		{76, 9, 0, 16}, // K' = 84 has one, despite K < minProjectedK
		{127, 32, 0, 0},
		{128, 32, 0, 80}, // m*m = 8*K
		{799, 80, 0, 0},
		{800, 80, 0, 80},
		{900, 80, 1, 160}, // first ID in the extended prefix
		{900, 81, 0, 160},
		{900, 80, 80, 160},
		{900, 80, 81, 0}, // final ID outside the prefix
		{2605, 130, 0, 160},
		{3199, 160, 0, 0},
		{3200, 160, 0, 160}, // m² = 8K, last eligible repair
		{3500, 161, 0, 0},
	} {
		t.Run(fmt.Sprintf("K%d_lost%d_start%d", tc.k, tc.lost, tc.start), func(t *testing.T) {
			r := NewRaptorQ(symSz)
			data := make([]byte, tc.k*symSz-1)
			rand.New(rand.NewSource(14)).Read(data)
			enc, err := r.CreateEncoder(data)
			if err != nil {
				t.Fatal(err)
			}
			dec, err := r.CreateDecoder(uint32(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			for i := tc.lost; i < tc.k+tc.lost; i++ {
				id := i
				if i >= tc.k {
					id += tc.start
				}
				if _, err := dec.AddSymbol(id, enc.GenSymbol(id)); err != nil {
					t.Fatal(err)
				}
			}
			encoderPlans.reset()
			entry, err := dec.pm.sourceEntry()
			if err != nil {
				t.Fatal(err)
			}
			dst := bytes.Repeat([]byte{0x55}, len(data))
			want := data
			if tc.prefix == 0 {
				want = bytes.Clone(dst)
			}
			if ok := dec.decodeMissing(dst); ok != (tc.prefix != 0) || !bytes.Equal(dst, want) {
				t.Fatalf("small decode returned %v, output correct = %v", ok, bytes.Equal(dst, want))
			}
			if n := len(entry.coeffs); n != int(tc.prefix*dec.pm._KPadded) {
				t.Fatalf("cached %d coefficient bytes, want %d", n, tc.prefix*dec.pm._KPadded)
			}
		})
	}
}

// A receive-only process may create a new decoder for every block.
// Even then the second request should prepare the shared source plan.
func TestDecodeMissingCold(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const k, lost = 300, 40
	r := NewRaptorQ(16)
	data := make([]byte, k*16-1)
	rand.New(rand.NewSource(29)).Read(data)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	// Prepare even the repair payloads before clearing the sender's cache.
	packets := make([][]byte, k+2)
	for i := range packets {
		packets[i] = enc.GenSymbol(lost + uint32(i))
	}
	encoderPlans.reset()
	for round := 0; round < 3; round++ {
		d, err := r.CreateDecoder(uint32(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for i, packet := range packets {
			if _, err := d.AddSymbol(lost+uint32(i), packet); err != nil {
				t.Fatal(err)
			}
		}
		ok, got, err := d.Decode()
		if !ok || err != nil || !bytes.Equal(got, data) {
			t.Fatalf("round %d: ok=%v err=%v", round, ok, err)
		}
		entry := encoderPlans.get(d.pm._KPadded)
		if round == 0 && entry != nil || round != 0 && (entry == nil || len(entry.coeffs) == 0) {
			t.Fatalf("unexpected source plan cache state in round %d", round)
		}
	}
}

// A zero coefficient in the first repair makes it impossible to recover
// that one source. A later independent equation must still be considered.
func TestDecodeMissingRetry(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const k = 1050
	r := NewRaptorQ(1)
	data := make([]byte, k)
	rand.New(rand.NewSource(2)).Read(data)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := enc.params.sourcePlan()
	if err != nil {
		t.Fatal(err)
	}
	rows := enc.params.repairCoefficients(plan, 16)
	var lost, first int
	for first = 0; first < 15; first++ {
		lost = bytes.IndexByte(rows[first*k:(first+1)*k], 0)
		if lost >= 0 && rows[(first+1)*k+lost] != 0 {
			break
		}
	}
	if first == 15 {
		t.Fatal("no singular case")
	}
	dec, err := r.CreateDecoder(k)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < k; i++ {
		if i != lost {
			dec.AddSymbol(uint32(i), enc.GenSymbol(uint32(i)))
		}
	}
	id := uint32(k + first)
	dependent, independent := enc.GenSymbol(id), enc.GenSymbol(id+1)
	encoderPlans.reset() // receiver has no source plan
	dec.AddSymbol(id, dependent)
	dst := bytes.Repeat([]byte{0xaa}, k)
	if ok, err := dec.DecodeInto(dst); ok || err != nil || !bytes.Equal(dst, bytes.Repeat([]byte{0xaa}, k)) {
		t.Fatalf("singular decode: ok=%v err=%v", ok, err)
	}
	id++
	dec.AddSymbol(id, independent)
	if !dec.decodeMissing(dst) || !bytes.Equal(dst, data) {
		t.Fatal("missing independent repair")
	}
}

func TestRepairPrefixCache(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	p, _, _ := NewRaptorQ(1).calcParams(100)
	entry, err := p.sourceEntry()
	if err != nil {
		t.Fatal(err)
	}
	k := int(p._KPadded)
	base := entry.plan.memSize()
	short := encoderPlans.repairRows(p, entry, shortRepairPrefix)
	if n, size := planCacheState(); n != 1 || size != base+shortRepairPrefix*k {
		t.Fatalf("short prefix size %d", size)
	}
	medium := encoderPlans.repairRows(p, entry, mediumRepairPrefix)
	if n, size := planCacheState(); n != 1 || size != base+mediumRepairPrefix*k || !bytes.Equal(short, medium[:len(short)]) {
		t.Fatalf("invalid growth to medium prefix, cache size %d", size)
	}
	encoderPlans.limit = base + decoderRepairPrefix*k - 1
	long := encoderPlans.repairRows(p, entry, decoderRepairPrefix)
	if !bytes.Equal(medium, long[:len(medium)]) {
		t.Fatal("prefix changed")
	}
	if n, size := planCacheState(); n != 1 || size != base+len(medium) {
		t.Fatalf("retained oversized prefix: %d", size)
	}
	encoderPlans.limit++
	other, _, _ := NewRaptorQ(1).calcParams(10)
	if _, err := other.sourcePlan(); err != nil {
		t.Fatal(err)
	}
	if n, _ := planCacheState(); n != 2 {
		t.Fatal("expected both plans before growth")
	}
	if got := encoderPlans.repairRows(p, entry, decoderRepairPrefix); !bytes.Equal(got, long) {
		t.Fatal("growth changed coefficients")
	}
	if n, size := planCacheState(); n != 1 || size != base+len(long) || encoderPlans.get(p._KPadded) != entry {
		t.Fatalf("growth did not evict the other plan: %d", size)
	}
	encoderPlans.reset()
	stale, err := other.sourceEntry()
	if err != nil {
		t.Fatal(err)
	}
	encoderPlans.reset()
	newer, err := other.sourceEntry()
	if err != nil {
		t.Fatal(err)
	}
	encoderPlans.repairRows(other, stale, shortRepairPrefix)
	if n, size := planCacheState(); n != 1 || size != newer.plan.memSize() || encoderPlans.get(other._KPadded) != newer {
		t.Fatalf("stale entry modified cache: %d", size)
	}
}

// Concurrently build, grow and evict prefixes while other decoders still
// use previously returned rows.
func TestRepairPrefixConcurrent(t *testing.T) {
	usePlanCache(t, 40<<10)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(worker)))
			r := NewRaptorQ(64)
			for i := 0; i < 24; i++ {
				data := make([]byte, 64*(100+rnd.Intn(100)))
				rnd.Read(data)
				enc, err := r.CreateEncoder(data)
				if err != nil {
					t.Error(err)
					return
				}
				d, err := r.CreateDecoder(uint32(len(data)))
				if err != nil {
					t.Error(err)
					return
				}
				for j := uint32(1); j < enc.k; j++ {
					d.AddSymbol(j, enc.GenSymbol(j))
				}
				for j := uint32(0); j < 3; j++ {
					id := enc.k + [...]uint32{0, 20, 100}[i%3] + j
					d.AddSymbol(id, enc.GenSymbol(id))
				}
				if ok, got, err := d.Decode(); !ok || err != nil || !bytes.Equal(got, data) {
					t.Errorf("worker %d: ok=%v err=%v", worker, ok, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if _, size := planCacheState(); size > encoderPlans.limit {
		t.Fatalf("cache exceeded limit: %d", size)
	}
}

// Vary positions of lost sources and the subset and order of repair IDs.
// Include Reset, AddSymbol and DecodeInto, excluding packet generation.
func Benchmark_DecodeLoss(b *testing.B) {
	data := make([]byte, 1<<20)
	rand.New(rand.NewSource(71)).Read(data)
	r := NewRaptorQ(768)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		b.Fatal(err)
	}
	k := int(enc.k)
	for _, tc := range []struct{ lost, extra int }{{1, 2}, {4, 2}, {8, 2}, {12, 2}, {16, 2}, {32, 2}, {48, 2}, {64, 2}, {75, 2}, {273, 2}, {273, 16}} {
		b.Run(fmt.Sprintf("lost=%d/extra=%d", tc.lost, tc.extra), func(b *testing.B) {
			repair := tc.lost + tc.extra
			source := make([][]byte, k+repair+3)
			for i := range source {
				source[i] = enc.GenSymbol(uint32(i))
			}
			rnd := rand.New(rand.NewSource(199))
			patterns := make([][]uint32, 32)
			for i := range patterns {
				lost := make([]bool, k)
				for _, j := range rnd.Perm(k)[:tc.lost] {
					lost[j] = true
				}
				for j, v := range lost {
					if !v {
						patterns[i] = append(patterns[i], uint32(j))
					}
				}
				for _, j := range rnd.Perm(repair + 3)[:repair] {
					patterns[i] = append(patterns[i], uint32(k+j))
				}
			}
			d, err := r.CreateDecoder(uint32(len(data)))
			if err != nil {
				b.Fatal(err)
			}
			dst := make([]byte, len(data))
			decode := func(ids []uint32) {
				d.Reset()
				for _, id := range ids {
					if _, err := d.AddSymbol(id, source[id]); err != nil {
						b.Fatal(err)
					}
				}
				if ok, err := d.DecodeInto(dst); !ok || err != nil {
					b.Fatal("decode failed", err)
				}
			}
			for _, ids := range patterns {
				decode(ids)
				if !bytes.Equal(dst, data) {
					b.Fatal("recovered data mismatch")
				}
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				decode(patterns[i%len(patterns)])
			}
		})
	}
}
