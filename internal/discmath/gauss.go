package discmath

import "errors"

var ErrNotSolvable = errors.New("not solvable")

// LUFactor and LUSolve together solve a*x = d for the a.ColsNum() unknown
// rows, using virtual row swaps through rowPerm. No physical row permutation
// is performed: the solution row r ends up at d.GetRow(rowPerm[r]).
//
// LUFactor is the elimination. It runs on a alone, below the pivots only,
// and keeps each multiplier in the cell it eliminates, so a becomes its own
// LU form. The pivot at column k is the first nonzero in rowPerm order among
// rows >= k, whose column k is the same as it would be in Gauss-Jordan
// elimination, so the pivots and the solution are the same. It fails with
// ErrNotSolvable when a column has no pivot left.
//
// rowPerm must be a.RowsNum() long and scale a.ColsNum() long, both are
// fully overwritten: scale[k] is the inverse of pivot k, 1 when no scaling
// is needed. The factored a, rowPerm and scale serve any number of LUSolve
// calls.
func LUFactor(a *MatrixGF256, rowPerm []uint32, scale []byte) error {
	rows, cols := a.Rows, a.Cols

	rowPerm = rowPerm[:rows]
	for i := uint32(0); i < rows; i++ {
		rowPerm[i] = i
	}

	return luFactorFrom(a, rowPerm, scale[:cols], 0)
}

// The first pivots, if any, have already been applied to every row.
func luFactorFrom(a *MatrixGF256, rowPerm []uint32, scale []byte, first uint32) error {
	rows, cols := a.Rows, a.Cols
	for k := first; k < cols; k++ {
		nonZero := k
		var pivot uint8
		for nonZero < rows {
			if pivot = a.Get(rowPerm[nonZero], k); pivot != 0 {
				break
			}
			nonZero++
		}
		if nonZero == rows {
			return ErrNotSolvable
		}

		if nonZero != k {
			rowPerm[nonZero], rowPerm[k] = rowPerm[k], rowPerm[nonZero]
		}

		pivotA := a.GetRow(rowPerm[k])[k:]
		scale[k] = 1
		if pivot != 1 {
			scale[k] = OctInverse(pivot)
			OctVecMul(pivotA, scale[k])
		}

		pivotTail := pivotA[1:]
		for t := k + 1; t < rows; t++ {
			targetA := a.GetRow(rowPerm[t])[k:]
			x := targetA[0]
			if x == 0 {
				continue
			}
			// targetA[0] keeps x as the L multiplier of this row operation
			if x == 1 {
				OctVecAdd(targetA[1:], pivotTail)
			} else {
				OctVecMulAdd(targetA[1:], pivotTail, x)
			}
		}
	}

	return nil
}

// LUSolve applies the factorization LUFactor left in a, rowPerm and scale to
// d: every solution row is updated once by a forward and once by a back
// substitution with the multi-row kernels. a, rowPerm and scale are only
// read. The d rows past the solution are left in an unspecified state.
//
// idx must be at least 2*a.ColsNum() long and muls a.ColsNum() long, both
// are scratch.
func LUSolve(a, d *MatrixGF256, rowPerm []uint32, scale []byte, idx []uint32, muls []byte) {
	LUSolveMixed(a, d, rowPerm, scale, idx, muls, 0)
}

// LUSolveMixed is LUSolve for a system whose first binaryRows rows were
// binary before factorization. Up to the first pivot from outside these
// rows, every coefficient is still zero or one and every scale is one.
func LUSolveMixed(a, d *MatrixGF256, rowPerm []uint32, scale []byte, idx []uint32, muls []byte, binaryRows uint32) {
	cols := a.Cols
	scale = scale[:cols]
	addIdx, mulIdx, mulVals := idx[:cols], idx[cols:2*cols], muls[:cols]

	// replay splits the cells of a row span into the rows to add and the
	// rows to multiply-add (at rowPerm positions from+j) and applies them
	replay := func(dRow, span []byte, from uint32) {
		xs, ms, mv := addIdx[:0], mulIdx[:0], mulVals[:0]
		for j, x := range span {
			switch x {
			case 0:
			case 1:
				xs = append(xs, rowPerm[from+uint32(j)])
			default:
				ms = append(ms, rowPerm[from+uint32(j)])
				mv = append(mv, x)
			}
		}
		OctVecAddRows(dRow, d, xs)
		OctVecMulAddRows(dRow, d, ms, mv)
	}

	// Collect XOR operands without branching on each binary coefficient.
	// A zero leaves n unchanged, so the next index overwrites this slot.
	binaryReplay := func(dRow, span []byte, from uint32) {
		n := 0
		for j, x := range span {
			addIdx[n] = rowPerm[from+uint32(j)]
			n += int(x)
		}
		if n != 0 {
			OctVecAddRows(dRow, d, addIdx[:n])
		}
	}

	// forward: d[p_i] = scale_i * (d[p_i] ^ sum_{k<i} L[i][k] * d[p_k]),
	// the row operations of the elimination in the order they happened
	prefix := uint32(0)
	for ; prefix < cols && rowPerm[prefix] < binaryRows; prefix++ {
		pr := rowPerm[prefix]
		binaryReplay(d.GetRow(pr), a.GetRow(pr)[:prefix], 0)
	}
	for i := prefix; i < cols; i++ {
		pr := rowPerm[i]
		dRow := d.GetRow(pr)
		replay(dRow, a.GetRow(pr)[:i], 0)
		if scale[i] != 1 {
			OctVecMul(dRow, scale[i])
		}
	}

	// back: d[p_i] ^= sum_{j>i} U[i][j] * d[p_j], U has a unit diagonal
	for i := int(cols) - 1; i >= int(prefix); i-- {
		pr := rowPerm[i]
		replay(d.GetRow(pr), a.GetRow(pr)[i+1:], uint32(i+1))
	}
	for i := int(prefix) - 1; i >= 0; i-- {
		pr := rowPerm[i]
		binaryReplay(d.GetRow(pr), a.GetRow(pr)[i+1:], uint32(i+1))
	}
}
