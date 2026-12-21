//go:build amd64 && !purego

package raptorq

import "github.com/xssnick/raptorq/internal/discmath"

// Each MT column selects two output rows, a and b. All three pointers
// address a full symbol. Inactive columns read a shared zero symbol.
type hdpcOp struct {
	v, a, b *byte
}

//go:noescape
func hdpcAsm(acc *byte, ops *hdpcOp, k, t int)

// hdpcPayload computes the same product as hdpcStream when the input rows
// are available together in upper. The plan-building pass generates each
// row in shared scratch and must keep using hdpcStream.
//
// Return false without modifying u or acc if the caller should use the
// single-row implementation instead.
func hdpcPayload(u *discmath.MatrixGF256, acc []byte, plan *solvePlan, upper *discmath.MatrixGF256) bool {
	// Each assembly call handles at least one full 256-byte tile per
	// row and at most 16 * 8192 bytes of input before returning to Go.
	if u.Cols < 256 || u.Cols > 8192 || !discmath.HasAVX2() {
		return false
	}
	pairs, inv := plan.hdpcAB, plan.colInv
	if len(acc) != int(u.Cols) || upper.Cols != u.Cols || len(pairs)%2 != 0 || len(inv) <= len(pairs)/2 {
		panic("raptorq: invalid HDPC dimensions")
	}
	clear(u.Data)
	clear(acc)
	zero := &zeroSymbol(u.Cols)[0]

	// Keep a small group of row pointers on the stack. Each 256-byte
	// tile of the GAMMA accumulator stays in registers for the group.
	var ops [16]hdpcOp
	for len(pairs) > 0 {
		k := min(len(ops), len(pairs)/2)
		for j := 0; j < k; j++ {
			v := zero
			if r := inv[j]; r < upper.Rows {
				v = &upper.GetRow(r)[0]
			}
			ops[j] = hdpcOp{v, &u.GetRow(pairs[2*j])[0], &u.GetRow(pairs[2*j+1])[0]}
		}
		hdpcAsm(&acc[0], &ops[0], k, len(acc))
		inv = inv[k:]
		pairs = pairs[2*k:]
	}

	// The last MT column contributes alpha^i times the final accumulator
	// to every row i, so it has no (a, b) pair.
	discmath.OctVecMul(acc, discmath.OctExp(1))
	if r := inv[0]; r < upper.Rows {
		discmath.OctVecAdd(acc, upper.GetRow(r))
	}
	u.RowAdd(0, acc)
	for i := uint32(1); i < u.Rows; i++ {
		u.RowAddMul(i, acc, discmath.OctExp(i%255))
	}
	return true
}
