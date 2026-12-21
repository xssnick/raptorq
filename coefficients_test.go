package raptorq

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/xssnick/raptorq/internal/discmath"
)

// With an identity matrix as the source block, the encoder emits the
// generator rows themselves. These K values are exact entries in ParamsTable.
func TestRepairCoefficientsIdentity(t *testing.T) {
	for _, k := range []uint32{10, 127, 1050} {
		data := make([]byte, k*k)
		for i := uint32(0); i < k; i++ {
			data[i*k+i] = 1
		}
		enc, err := NewRaptorQ(k).CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := enc.params.sourcePlan()
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, enc)
		// Keep both results live across reuse of the scratch space.
		short := enc.params.repairCoefficients(plan, 16)
		long := enc.params.repairCoefficients(plan, 80)
		if len(short) != int(16*k) || len(long) != int(80*k) || !bytes.Equal(short, long[:16*k]) {
			t.Fatalf("K=%d: inconsistent coefficient tables", k)
		}
		for i := uint32(0); i < 80; i++ {
			if !bytes.Equal(long[i*k:(i+1)*k], ref(k+i)) {
				t.Fatalf("K=%d: wrong generator row %d", k, i)
			}
		}
	}
}

// Exercise K < K', partial last symbols and HDPC sizes 10, 11 and 12.
func TestRepairCoefficientsPadding(t *testing.T) {
	rnd := rand.New(rand.NewSource(87))
	for _, tc := range []struct{ k, symSz, tail uint32 }{
		{1, 768, 1}, {47, 1400, 127}, {1033, 65, 64}, {10788, 7, 3},
	} {
		data := make([]byte, (tc.k-1)*tc.symSz+tc.tail)
		rnd.Read(data)
		enc, err := NewRaptorQ(tc.symSz).CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		p := enc.params
		plan, err := p.sourcePlan()
		if err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, enc)
		rows := p.repairCoefficients(plan, 80)
		for i := uint32(0); i < 80; i++ {
			got := make([]byte, tc.symSz)
			row := rows[i*p._KPadded:][:tc.k]
			for j, x := range row {
				discmath.OctVecMulAdd(got, enc.GenSymbol(uint32(j)), x)
			}
			if !bytes.Equal(got, ref(tc.k+i)) {
				t.Fatalf("K=%d K'=%d H=%d: wrong repair symbol %d", tc.k, p._KPadded, p._H, i)
			}
		}
	}
}
