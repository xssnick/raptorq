package raptorq

import "github.com/xssnick/raptorq/internal/discmath"

// repairCoefficients returns the first count repair rows of the systematic
// generator matrix. Row i starts at i*K' and maps the K' padded source
// symbols to internal symbol K'+i. plan must be the source plan for K'.
//
// If applyPlan maps source symbols D to C = A D and the requested encoding
// rows are R, we need R A. Compute its transpose A^T R^T by walking applyPlan
// backwards. This keeps each scratch row count bytes wide even for large K'.
func (p *raptorParams) repairCoefficients(plan *solvePlan, count uint32) []byte {
	arena := newMatrixArena(int(2*p._L+1) * int(count))
	defer arena.release()

	c := arena.newGF256(p._L, count)
	var cols [maxEncodingDegree]uint32
	for i := uint32(0); i < count; i++ {
		row := p.calcEncodingRow(p._KPadded + i)
		for _, col := range row.columns(&cols, p) {
			c.GetRow(col)[i] ^= 1
		}
	}

	// Transpose the final substitution. Each row contributes to all its
	// inputs. Its direct contribution to D stays in c until the last step.
	for i := plan.uSize; i > 0; i-- {
		r := i - 1
		v := c.GetRow(plan.colPerm[r])
		for _, col := range plan.backRow(r) {
			c.RowAdd(col, v)
		}
	}

	// As in applyPlan, d consists of the uSize upper rows followed by
	// smallD. The source plan is square, so the LU pivots cover all of smallD.
	d := arena.newGF256(p._L, count)
	smallD := arena.newGF256FromData(plan.nonU, count, d.Data[plan.uSize*count:])
	for i, r := range plan.luPerm {
		smallD.RowSet(r, c.GetRow(plan.colPerm[plan.uSize+uint32(i)]))
	}
	plan.transposeLUSolve(smallD)

	// The HDPC rows and gLeft both contribute to the upper rows.
	p.transposeHDPC(plan, d, smallD, arena.newBytes(int(count)))
	for l := uint32(0); l < plan.lower; l++ {
		v := smallD.GetRow(l)
		for _, col := range plan.gRow(l) {
			d.RowAdd(col, v)
		}
	}

	// Reverse the forward substitution. Only after propagating through
	// U can we add the contribution that bypassed it.
	for i := plan.uSize; i > 0; i-- {
		r := i - 1
		v := d.GetRow(r)
		for _, col := range plan.fwdRow(r) {
			d.RowAdd(col, v)
		}
		discmath.OctVecAdd(v, c.GetRow(plan.colPerm[r]))
	}

	// Undo the row permutation and transpose, dropping the zero LDPC rows.
	out := make([]byte, count*p._KPadded)
	for r, original := range plan.rowPerm {
		if original < p._S {
			continue
		}
		off := original - p._S
		for _, x := range d.GetRow(uint32(r)) {
			out[off] = x
			off += p._KPadded
		}
	}
	return out
}

// transposeLUSolve reverses the two triangular substitutions in LUSolve.
// Each row addition now updates the source of the original operation.
func (plan *solvePlan) transposeLUSolve(d *discmath.MatrixGF256) {
	for i, r := range plan.luPerm {
		v := d.GetRow(r)
		for j, x := range plan.lu.GetRow(r)[i+1:] {
			if x != 0 {
				d.RowAddMul(plan.luPerm[i+1+j], v, x)
			}
		}
	}
	for i := int(plan.nonU) - 1; i >= 0; i-- {
		r := plan.luPerm[i]
		if scale := plan.luScale[i]; scale != 1 {
			d.RowMul(r, scale)
		}
		v := d.GetRow(r)
		for j, x := range plan.lu.GetRow(r)[:i] {
			if x != 0 {
				d.RowAddMul(plan.luPerm[j], v, x)
			}
		}
	}
}

// transposeHDPC applies GAMMA^T MT^T to the HDPC rows of smallD. The last
// MT column seeds the accumulator. Each earlier column takes twice the next
// accumulator plus the two MT rows selected by hdpcAB.
func (p *raptorParams) transposeHDPC(plan *solvePlan, d, smallD *discmath.MatrixGF256, acc []byte) {
	copy(acc, smallD.GetRow(plan.lower))
	for i := uint32(1); i < p._H; i++ {
		discmath.OctVecMulAdd(acc, smallD.GetRow(plan.lower+i), discmath.OctExp(i))
	}
	n := p._KPadded + p._S
	for i := n; i > 0; i-- {
		col := i - 1
		if i != n {
			discmath.OctVecMul(acc, 2)
			discmath.OctVecAdd(acc, smallD.GetRow(plan.lower+plan.hdpcAB[2*col]))
			discmath.OctVecAdd(acc, smallD.GetRow(plan.lower+plan.hdpcAB[2*col+1]))
		}
		if r := plan.colInv[col]; r < plan.uSize {
			d.RowSet(r, acc)
		}
	}
}
