package raptorq

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestBinaryPlan(t *testing.T) {
	const symSz = 19
	data := make([]byte, 100*symSz-3)
	rand.New(rand.NewSource(43)).Read(data)
	enc, err := NewRaptorQ(symSz).CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	p := enc.params
	full, err := p.solveSource(enc.symbols)
	if err != nil {
		t.Fatal(err)
	}

	// Losing every third source symbol leaves these two runs of repair
	// IDs with different binary ranks at the same reception overhead.
	for _, tc := range []struct {
		name         string
		start, extra uint32
		hdpc         bool
	}{
		{"full_rank", 0, p._H + 2, false},
		{"needs_hdpc", 4, p._H + 2, true},
		{"below_threshold", 0, p._H + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var symbols []symbol
			for id := uint32(0); id < enc.k; id++ {
				if id%3 != 0 {
					symbols = append(symbols, enc.symbols[id])
				}
			}
			for id := enc.k + tc.start; len(symbols) < int(enc.k+tc.extra); id++ {
				symbols = append(symbols, symbol{ID: id + p._KPadded - enc.k, Data: enc.GenSymbol(id)})
			}
			symbols = append(symbols, enc.symbols[enc.k:]...)

			arena := p.newSolveArena(uint32(len(symbols)), symSz)
			defer arena.release()
			var plan solvePlan
			if err := p.buildPlan(arena, &plan, symbols, nil); err != nil {
				t.Fatal(err)
			}
			if hdpc := len(plan.hdpcAB) != 0; hdpc != tc.hdpc {
				t.Fatalf("HDPC used = %v, want %v", hdpc, tc.hdpc)
			}
			wantRows := plan.lower
			if tc.hdpc {
				wantRows += p._H
			}
			if plan.lu.Rows != wantRows || len(plan.luPerm) != int(wantRows) {
				t.Fatalf("LU has %d rows and %d permutation entries, want %d", plan.lu.Rows, len(plan.luPerm), wantRows)
			}
			got := p.applyPlan(arena, &plan, symbols, false)
			if !bytes.Equal(got.Data, full.Data) {
				t.Fatal("intermediate symbols differ from the source plan")
			}
		})
	}
}

// These distinct repair IDs all give zero for the one-byte block {1}.
// Despite H+2 extra symbols even the full system needs another equation.
func TestBinaryPlanRankDeficient(t *testing.T) {
	r := NewRaptorQ(1)
	enc, err := r.CreateEncoder([]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := r.CreateDecoder(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint32{133, 223, 235, 236, 366, 574, 839, 859, 1175, 1494, 1975, 2391, 2537} {
		if _, err := dec.AddSymbol(id, enc.GenSymbol(id)); err != nil {
			t.Fatal(err)
		}
	}
	if ok, _, err := dec.Decode(); ok || err != nil {
		t.Fatalf("expected more symbols to be required, got ok=%v err=%v", ok, err)
	}
	if _, err := dec.AddSymbol(1, enc.GenSymbol(1)); err != nil {
		t.Fatal(err)
	}
	if ok, got, err := dec.Decode(); !ok || err != nil || !bytes.Equal(got, []byte{1}) {
		t.Fatalf("retry after an independent repair: ok=%v data=%v err=%v", ok, got, err)
	}
}
