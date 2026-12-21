package raptorq

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/xssnick/raptorq/internal/discmath"
)

// Compare the two substitutions with the original LU replay for independent
// right-hand sides. A single source plan serves every symbol width.
func TestSourceLUProgram(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	rng := rand.New(rand.NewSource(302))
	for _, k := range []uint64{10, 1366, 4096} {
		p, _, err := NewRaptorQ(1).calcParams(k)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := p.sourcePlan()
		if err != nil {
			t.Fatal(err)
		}
		if compiled := len(plan.program.ends) != 0; compiled != (k != 10) {
			t.Fatalf("K=%d: unexpected LU program selection %v", k, compiled)
		}
		n := plan.nonU
		for _, width := range []uint32{1, 16, 33, 127, 768, 1400} {
			got := discmath.NewMatrixGF256(n, width)
			rng.Read(got.Data)
			want := discmath.NewMatrixGF256(n, width)
			copy(want.Data, got.Data)
			discmath.LUSolve(&plan.lu, want, plan.luPerm, plan.luScale, make([]uint32, 2*n), make([]byte, n))

			arena := newMatrixArena(4096)
			plan.solveLU(got, arena)
			arena.release()
			if !bytes.Equal(got.Data, want.Data) {
				t.Fatalf("K=%d symbol size %d: LU solution differs", k, width)
			}
		}
	}
}

// With one byte less than the combined budget the optional LU program
// should be omitted while the plan and full repair prefix remain cacheable.
func TestLUProgramCacheBudget(t *testing.T) {
	p, _, err := NewRaptorQ(1).calcParams(1366)
	if err != nil {
		t.Fatal(err)
	}
	arena := p.newSolveArena(p._KPadded, 0)
	defer arena.release()
	var plan solvePlan
	if err := p.buildPlan(arena, &plan, nil, nil); err != nil {
		t.Fatal(err)
	}
	base := plan.memSize()
	// Two end offsets per row per pass, one index per nonzero off
	// the diagonal and an extra byte per non-unit multiplier.
	extra := 16 * int(plan.nonU)
	for i, r := range plan.luPerm {
		for j, x := range plan.lu.GetRow(r) {
			if i != j && x != 0 {
				extra += 4
				if x != 1 {
					extra++
				}
			}
		}
	}
	k := p._KPadded
	prefix := decoderRepairPrefix * int(k)
	for _, delta := range []int{-1, 0} {
		cache := planCache{limit: base + extra + prefix + delta}
		entry := cache.put(k, &plan)
		want := base
		if delta == 0 {
			want += extra
		}
		if cache.size != want || entry.plan.memSize() != want || cache.get(k) != entry {
			t.Fatalf("delta %d: cached plan uses %d bytes, want %d", delta, cache.size, want)
		}
		cache.repairRows(p, entry, decoderRepairPrefix)
		if cache.size != want+prefix || len(entry.coeffs) != prefix || cache.get(k) != entry {
			t.Fatalf("delta %d: failed to keep the plan and prefix within %d bytes", delta, cache.limit)
		}
	}
}
