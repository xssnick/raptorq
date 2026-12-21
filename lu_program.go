package raptorq

import (
	"bytes"

	"github.com/xssnick/raptorq/internal/discmath"
)

// luProgram is the split of LU entries into XOR and multiply-add lists
// that LUSolve would otherwise repeat for each block. All row numbers
// include the pivot permutation. ends holds the cumulative lengths of both
// lists after each step, first the forward pass then the backward pass.
type luProgram struct {
	ends, add, mul []uint32
	coeff          []byte
}

func (pr *luProgram) memSize() int {
	return 4*(len(pr.ends)+len(pr.add)+len(pr.mul)) + len(pr.coeff)
}

// luProgramSize returns exact lengths for the two backing arrays. For
// small systems the lists cost more space than the repeated scan warrants.
func (plan *solvePlan) luProgramSize(budget int) (words, coeff int) {
	const minLUProgramCols = 48
	n := int(plan.nonU)
	if budget <= 0 || n < minLUProgramCols || plan.lu.Rows != plan.nonU || plan.lu.Cols != plan.nonU {
		return 0, 0
	}

	// Each off-diagonal nonzero is used once. LUFactor normalizes every
	// diagonal entry to one, so none of them requires a multiplier.
	data := plan.lu.Data
	nonzero := len(data) - bytes.Count(data, []byte{0})
	words = 4*n + (nonzero - n)
	coeff = nonzero - bytes.Count(data, []byte{1})
	if 4*words+coeff > budget {
		return 0, 0
	}
	return words, coeff
}

func (plan *solvePlan) compileLU(words []uint32, coeff []byte) {
	n := int(plan.nonU)
	split := len(words) - len(coeff)
	pr := &plan.program
	pr.ends = words[: 4*n : 4*n]
	pr.add = words[4*n : split : split]
	pr.mul = words[split:]
	pr.coeff = coeff

	var a, m uint32
	for step := 0; step < 2*n; step++ {
		i, lo, hi := step, 0, step
		if step >= n {
			i = 2*n - 1 - step
			lo, hi = i+1, n
		}
		row := plan.lu.GetRow(plan.luPerm[i])
		for j, x := range row[lo:hi] {
			switch x {
			case 0:
			case 1:
				pr.add[a] = plan.luPerm[lo+j]
				a++
			default:
				pr.mul[m] = plan.luPerm[lo+j]
				pr.coeff[m] = x
				m++
			}
		}
		pr.ends[2*step], pr.ends[2*step+1] = a, m
	}
}

func (plan *solvePlan) solveLU(smallD *discmath.MatrixGF256, arena *matrixArena) {
	pr := &plan.program
	n := int(plan.nonU)
	if len(pr.ends) == 0 {
		discmath.LUSolveMixed(&plan.lu, smallD, plan.luPerm, plan.luScale, arena.newU32Dirty(2*n), arena.newBytes(n), plan.lower)
		return
	}

	var a, m uint32
	for step := 0; step < 2*n; step++ {
		i := step
		if step >= n {
			i = 2*n - 1 - step
		}
		dst := smallD.GetRow(plan.luPerm[i])
		addEnd, mulEnd := pr.ends[2*step], pr.ends[2*step+1]
		if a != addEnd {
			discmath.OctVecAddRows(dst, smallD, pr.add[a:addEnd])
		}
		if m != mulEnd {
			discmath.OctVecMulAddRows(dst, smallD, pr.mul[m:mulEnd], pr.coeff[m:mulEnd])
		}
		if step < n && plan.luScale[i] != 1 {
			discmath.OctVecMul(dst, plan.luScale[i])
		}
		a, m = addEnd, mulEnd
	}
}
