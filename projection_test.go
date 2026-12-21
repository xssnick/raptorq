package raptorq

import (
	"bytes"
	"math/rand"
	"testing"
)

// Compare the projected residuals against full encoding for every prefix
// ID, including zero padding and source gaps with stale payload bytes.
func TestProjectedRepairSums(t *testing.T) {
	rnd := rand.New(rand.NewSource(23))
	for _, c := range []struct{ k, t int }{
		{minProjectedK, 1}, {133, 7}, {1024, 127}, {1366, 768}, {4096, 33}, {51000, 1},
	} {
		r := NewRaptorQ(uint32(c.t))
		data := make([]byte, c.k*c.t-c.t/2)
		rnd.Read(data)
		enc, err := r.CreateEncoder(data)
		if err != nil {
			t.Fatal(err)
		}
		d, err := r.CreateDecoder(uint32(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		rnd.Read(d.fastSymbols)
		for i := 0; i < c.k; i++ {
			if i%7 == 0 || i == c.k-1 {
				clear(data[i*c.t : min((i+1)*c.t, len(data))])
				continue
			}
			if _, err := d.AddSymbol(uint32(i), enc.GenSymbol(uint32(i))); err != nil {
				t.Fatal(err)
			}
		}
		var pivots [encoderRepairPrefix]uint32
		for i, off := range rnd.Perm(encoderRepairPrefix) {
			id := uint32(c.k + off)
			if _, err := d.AddSymbol(id, enc.GenSymbol(id)); err != nil {
				t.Fatal(err)
			}
			pivots[i] = uint32(i)
		}
		if err := enc.Reset(data); err != nil {
			t.Fatal(err)
		}
		ref := adaptiveReference(t, enc)
		plan, err := d.pm.sourcePlan()
		if err != nil {
			t.Fatal(err)
		}
		arena := d.pm.newApplyArena(plan, d.symbolSz)
		rhs := arena.newSymbolRows(encoderRepairPrefix, d.symbolSz)
		d.subtractKnown(arena, plan, rhs, pivots[:])
		for i, id := range d.slowIDs {
			want := ref(id)
			for j, v := range d.slowSymbol(i) {
				want[j] ^= v
			}
			if !bytes.Equal(rhs.GetRow(uint32(i)), want) {
				t.Fatalf("K=%d symbol size=%d ID=%d: projected residual differs", c.k, c.t, id)
			}
		}
		arena.release()
	}
}
