package raptorq

import (
	"bytes"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/xssnick/raptorq/internal/discmath"
)

var updateRepairRows = flag.Bool("update-repair-rows", false, "regenerate the embedded repair coefficient tables")

func TestPrecomputedRows(t *testing.T) {
	for _, k := range []uint32{10, 179, 347, 685, 1389, 2640} {
		p, _, err := NewRaptorQ(1).calcParams(uint64(k))
		if err != nil || p._KPadded != k {
			t.Fatalf("invalid K' %d: %v", k, err)
		}
		plan, err := p.sourcePlan()
		if err != nil {
			t.Fatal(err)
		}
		want := p.repairCoefficients(plan, shortRepairPrefix)
		if *updateRepairRows {
			if err := os.WriteFile(fmt.Sprintf("internal/coefficients/%d.bin", k), want, 0644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if !bytes.Equal(precomputedRows(k), want) {
			t.Fatalf("K'=%d: stale generator rows, run go generate", k)
		}
	}
}

// Use the full solve as the oracle, then drop its plan. Neither peer
// should need a plan for the first group, even with a partial last row.
func TestPrecomputedColdStart(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	const sym = 768
	for _, size := range []int{96, 10*sym - 1, 128 << 10, 256 << 10, 512 << 10, 1 << 20, 2_000_000} {
		data := make([]byte, size)
		rand.New(rand.NewSource(int64(size))).Read(data)
		r := NewRaptorQ(sym)
		owned, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, owned)
		encoderPlans.reset()
		enc, err := r.CreateEncoderView(data)
		if err != nil {
			t.Fatal(err)
		}
		k := enc.k
		var repairs [directLossLimit * sym]byte
		if err := enc.GenRepairSymbolsInto(repairs[:]); err != nil {
			t.Fatal(err)
		}
		for i := uint32(0); i < directLossLimit; i++ {
			if !bytes.Equal(repairs[i*sym:(i+1)*sym], ref(k+i)) {
				t.Fatalf("K=%d: direct repair %d differs from full solve", k, i)
			}
		}
		dec, err := r.CreateDecoder(uint32(size))
		if err != nil {
			t.Fatal(err)
		}
		// Up to six trailing sources are missing. Include the last available
		// precomputed row and send the repair IDs in descending order.
		for i := uint32(0); i < k-min(k, 6); i++ {
			if _, err := dec.AddSymbol(i, enc.GenSymbol(i)); err != nil {
				t.Fatal(err)
			}
		}
		for i := uint32(shortRepairPrefix); i > 0; i-- {
			if _, err := dec.AddSymbol(k+i-1, ref(k+i-1)); err != nil {
				t.Fatal(err)
			}
		}
		out := make([]byte, size)
		if !dec.decodeMissing(out) || !bytes.Equal(data, out) {
			t.Fatalf("K=%d: cold recovery failed", k)
		}
		if n, _ := planCacheState(); n != 0 || enc.relaxed != nil {
			t.Fatalf("K=%d: direct paths built a source plan", k)
		}
		// Small blocks skip projection and go straight to a full solve.
		next := k + shortRepairPrefix
		if !bytes.Equal(enc.GenSymbol(next), ref(next)) || enc.relaxed == nil {
			t.Fatalf("K=%d: failed to switch from the table to a solve", k)
		}
		if k >= minProjectedK && enc.projected == nil {
			t.Fatalf("K=%d: skipped projection", k)
		}
	}
}

func TestSingleSourceRepairs(t *testing.T) {
	for _, sym := range []int{1, 7, 128, 768, 1400} {
		r := NewRaptorQ(uint32(sym))
		data := bytes.Repeat([]byte{0x93}, sym-sym/3)
		owned, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, owned)
		view, err := r.CreateEncoderView(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, enc := range []*Encoder{owned, view} {
			for id := uint32(shortRepairPrefix); id > 0; id-- {
				if !bytes.Equal(enc.GenSymbol(id), ref(id)) {
					t.Fatalf("T=%d, ID=%d: incorrect single-source product", sym, id)
				}
			}
			if enc.relaxed != nil || enc.direct != nil {
				t.Fatal("single-source repairs allocated a work matrix")
			}
		}
	}
}

func TestPrecomputedDirectLimit(t *testing.T) {
	const sym = 768
	data := make([]byte, 128<<10)
	rand.New(rand.NewSource(81)).Read(data)
	r := NewRaptorQ(sym)
	owned, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	ref := adaptiveReference(t, owned)
	// A one-symbol pacing grant should only allocate one cached row.
	if err := owned.GenRepairSymbolsInto(make([]byte, sym)); err != nil {
		t.Fatal(err)
	}
	if cap(owned.direct) != sym {
		t.Fatalf("single repair reserved %d bytes, want %d", cap(owned.direct), sym)
	}
	// Later calls may grow the cache. The first row stays valid even
	// when a new SIMD group does not include it.
	if err := owned.GenRepairSymbolsInto(make([]byte, 5*sym)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(owned.GenSymbol(owned.k), ref(owned.k)) {
		t.Fatal("first repair changed when growing the cache")
	}
	limit := uint32(directLossLimit)
	if discmath.HasFastAddProducts(sym) {
		limit = directSIMDLossLimit()
	}
	for _, count := range []uint32{limit - 1, limit, limit + 1} {
		e, err := r.CreateEncoderView(data)
		if err != nil {
			t.Fatal(err)
		}
		rows := make([]byte, count*sym)
		if err := e.GenRepairSymbolsInto(rows); err != nil {
			t.Fatal(err)
		}
		if (e.projected != nil) != (count > limit) {
			t.Fatalf("unexpected switch to projection at %d repairs (limit %d)", count, limit)
		}
		for i := range count {
			if !bytes.Equal(rows[i*sym:(i+1)*sym], ref(e.k+i)) {
				t.Fatalf("incorrect repair %d of %d", i, count)
			}
		}
	}
}

// Include a nearby K' with no embedded rows to measure the dynamic path too.
func BenchmarkFirstRepair(b *testing.B) {
	const sym = 768
	for _, size := range []int{96, 128 << 10, 256 << 10, 512 << 10, 1 << 20, 1_980_000, 2_000_000} {
		b.Run(fmt.Sprintf("size%d", size), func(b *testing.B) {
			r := NewRaptorQ(sym)
			data := make([]byte, size)
			rand.New(rand.NewSource(23)).Read(data)
			owned, err := r.CreateEncoder(data)
			if err != nil {
				b.Fatal(err)
			}
			want := adaptiveReference(b, owned)(owned.k)
			var dst [sym]byte
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for b.Loop() {
				encoderPlans.reset()
				e, err := r.CreateEncoderView(data)
				if err != nil {
					b.Fatal(err)
				}
				if err := e.GenRepairSymbolsInto(dst[:]); err != nil {
					b.Fatal(err)
				}
			}
			if !bytes.Equal(dst[:], want) {
				b.Fatal("wrong first repair")
			}
		})
	}
}
