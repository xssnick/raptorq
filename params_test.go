package raptorq

import (
	"errors"
	"math"
	"testing"
)

// The solver builds the sparse upper matrix without a duplicate-cell check.
// That is only correct while the generators cannot emit the same cell twice:
//   - LT tuples walk b += a (mod W): distinct while W is prime and d <= W-2;
//   - PI tuples walk over P1, which is prime by construction;
//   - LDPC1 duplicates are filtered locally in solve;
//   - LDPC2 cells are distinct while P >= 2.
//
// This test guards those invariants for every entry of the params table.
func Test_ParamsTableInvariants(t *testing.T) {
	// rawParamsIndex binary searches the table, so KPadded must stay strictly ascending
	for i := 1; i < len(ParamsTable); i++ {
		if ParamsTable[i].KPadded <= ParamsTable[i-1].KPadded {
			t.Fatalf("row %d: KPadded %d does not follow %d", i, ParamsTable[i].KPadded, ParamsTable[i-1].KPadded)
		}
	}

	for _, raw := range ParamsTable {
		if !isPrime(raw.W) {
			t.Fatalf("K'=%d: W=%d is not prime", raw.KPadded, raw.W)
		}

		l := raw.KPadded + raw.S + raw.H
		p := l - raw.W
		if p < 2 {
			t.Fatalf("K'=%d: P=%d is less than 2", raw.KPadded, p)
		}
		if p < raw.H {
			t.Fatalf("K'=%d: P=%d is less than H=%d", raw.KPadded, p, raw.H)
		}
	}
}

// Sizes are checked in 64 bits before anything is addressed in 32.
func Test_SizeLimits(t *testing.T) {
	r := NewRaptorQ(768)

	// dataSize + symbolSz - 1 passes 2^32: these used to wrap around to K = 0
	for _, size := range []uint32{math.MaxUint32, math.MaxUint32 - 766} {
		if _, err := r.CreateDecoder(size); !errors.Is(err, errKTooBig) {
			t.Fatalf("data size %d: expected errKTooBig, got %v", size, err)
		}
	}

	// the length of a slice past 4 GB must not be cut to 32 bits
	for _, size := range []uint64{1 << 32, 1<<32 + 100, 1 << 40} {
		if _, _, err := r.calcParams(size); !errors.Is(err, errKTooBig) {
			t.Fatalf("data size %d: expected errKTooBig, got %v", size, err)
		}
	}

	// K fits the table, but the L symbol rows of the block pass 4 GB
	if _, err := NewRaptorQ(100000).CreateDecoder(4290000000); !errors.Is(err, errBlockTooBig) {
		t.Fatalf("expected errBlockTooBig, got %v", err)
	}
	if _, _, err := NewRaptorQ(1 << 20).calcParams(5 << 30); !errors.Is(err, errBlockTooBig) {
		t.Fatalf("expected errBlockTooBig, got %v", err)
	}

	// the largest block of the table is still accepted
	last := ParamsTable[len(ParamsTable)-1].KPadded
	if p, k, err := r.calcParams(uint64(last) * 768); err != nil || k != last || p._KPadded != last {
		t.Fatalf("the largest K was rejected: k=%d err=%v", k, err)
	}
	if _, _, err := r.calcParams(uint64(last)*768 + 1); !errors.Is(err, errKTooBig) {
		t.Fatalf("expected errKTooBig past the table, got %v", err)
	}
}
