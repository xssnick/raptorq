package raptorq

import (
	"math/bits"
	"runtime"

	"github.com/xssnick/raptorq/internal/discmath"
)

const (
	// Direct products scan the block once per equation or SIMD group.
	directLossLimit = 8

	// Each generator row costs K' bytes. Grow the coefficient table in
	// steps, keeping the first group small for low loss rates. The encoder
	// also uses this group and tracks its computed products in a uint16.
	shortRepairPrefix   = 16
	mediumRepairPrefix  = 80
	decoderRepairPrefix = 160

	// A projected row only needs a short index list and a binary mask, so
	// the encoder can avoid back-substitution over a much longer prefix.
	encoderRepairPrefix    = 384
	maxEncoderRepairPrefix = 1664
	minProjectedK          = 81
)

// Both SIMD kernels process groups of four. On arm64 a fourth pass
// over the source block costs more than switching to projection.
func directSIMDLossLimit() uint32 {
	if runtime.GOARCH == "arm64" {
		return 12
	}
	return shortRepairPrefix
}

// projectionCount bounds the work and memory spent projecting repair rows
// once per source plan. On large blocks the cost of full back-substitution
// justifies a longer prefix. The crossover measured on arm64 is earlier
// than on amd64. The plan is shared across all symbol sizes for this K'.
func projectionCount(kPadded uint32) uint32 {
	if kPadded < 1536 {
		return encoderRepairPrefix
	}
	if runtime.GOARCH == "arm64" {
		return min(maxEncoderRepairPrefix, kPadded/4)
	}
	return min(maxEncoderRepairPrefix, kPadded/3)
}

// decodeMissing solves for just the missing source symbols. If G maps
// padded sources to the received repair symbols Y, M are the missing
// indices, and X0 is the block with those symbols set to zero, then
//
//	G[:, M] X_M = Y + G X0.
//
// The source transform is invertible. For valid symbols, full column
// rank therefore gives the same solution as the complete system.
// A false return leaves out untouched and requests the general solver.
func (d *Decoder) decodeMissing(out []byte) bool {
	m, r, t := d.k-d.fastNum, d.slowNum, d.symbolSz
	p := d.pm
	// Keep the quadratic payload work of the dense solve proportional
	// to the block, and the row offsets of the RHS within the L*T bound.
	if r > decoderRepairPrefix || r > p._L || m > r {
		return false
	}
	if m > directLossLimit && (m*m > 8*d.k || p._KPadded < minProjectedK) {
		return false
	}
	// External K+i denotes internal K'+i. Use the largest offset, since
	// repair IDs can arrive in any order and need not form a prefix.
	var last uint32
	for _, id := range d.slowIDs {
		last = max(last, id-d.k)
	}
	count := uint32(shortRepairPrefix)
	switch {
	case last >= decoderRepairPrefix:
		return false
	case last >= mediumRepairPrefix:
		count = decoderRepairPrefix
	case last >= shortRepairPrefix:
		count = mediumRepairPrefix
	}

	direct := m <= directLossLimit || m <= directSIMDLossLimit() && discmath.HasFastAddProducts(t)
	var rows []byte
	var plan *solvePlan
	if direct && count == shortRepairPrefix {
		rows = precomputedRows(p._KPadded)
	}
	if rows == nil {
		// A cold plan can cost more than a general decode. For more
		// than four losses defer setup until a second request for K'.
		entry := encoderPlans.get(p._KPadded)
		if entry == nil {
			if m > 4 && encoderPlans.deferFirst(p._KPadded) {
				return false
			}
			var err error
			entry, err = p.sourceEntry()
			if err != nil {
				return false
			}
		}
		plan = entry.plan
		rows = encoderPlans.repairRows(p, entry, count)
	}
	size := uint64(r)*uint64(t) + uint64(r*m+2*m+symbolRowsAlign)
	if !direct {
		// The projected solve only needs L scratch rows, the HDPC
		// accumulator and the LU scratch.
		size += uint64(p._L+1)*uint64(t) + uint64(plan.nonU+3*symbolRowsAlign)
	}
	arena := newMatrixArena(int(min(size, 64<<20)))
	defer arena.release()
	missing := arena.newU32Dirty(int(m))[:0]
	for i, seen := range d.fastSeen {
		if !seen {
			missing = append(missing, uint32(i))
		}
	}

	// Use every equation for pivot selection. LUSolve only reads the
	// right-hand sides of the m independent rows selected by LUFactor.
	a := arena.newSymbolRows(r, m)
	for i, id := range d.slowIDs {
		off := (id - d.k) * p._KPadded
		row := a.GetRow(uint32(i))
		for j, lost := range missing {
			row[j] = rows[off+lost]
		}
	}
	perm := arena.newU32Dirty(int(r))
	scale := arena.newBytes(int(m))
	if err := discmath.LUFactor(a, perm, scale); err != nil {
		return false
	}

	rhs := arena.newSymbolRows(r, t)
	if direct {
		d.subtractKnownDirect(rhs, perm[:m], rows, missing)
	} else {
		d.subtractKnown(arena, plan, rhs, perm[:m])
	}

	discmath.LUSolve(a, rhs, perm, scale, arena.newU32Dirty(int(2*m)), arena.newBytes(int(m)))
	// DecodeView recovers directly into the missing slots.
	if len(out) > 0 && &out[0] != &d.fastSymbols[0] {
		copy(out, d.fastSymbols)
	}
	for i, lost := range missing {
		// copy truncates the last symbol for an unpadded DecodeInto.
		copy(out[lost*t:], rhs.GetRow(perm[i]))
	}
	return true
}

// subtractKnownDirect starts each independent equation with its repair
// symbol and subtracts the contributions of the received source symbols.
func (d *Decoder) subtractKnownDirect(rhs *discmath.MatrixGF256, pivots []uint32, rows []byte, missing []uint32) {
	initRow := func(i uint32) (dst, coefficients []byte) {
		dst = rhs.GetRow(i)
		copy(dst, d.slowSymbol(int(i)))
		off := (d.slowIDs[i] - d.k) * d.pm._KPadded
		return dst, rows[off:][:d.k]
	}

	// The missing positions are sorted. Process the spans between them
	// without reading stale bytes or branching on every source symbol.
	if discmath.HasFastAddProducts(d.symbolSz) {
		full := uint32(len(d.fastSymbols)) / d.symbolSz
		for len(pivots) > 0 {
			n := min(len(pivots), 4)
			var dst, coeff [4][]byte
			for j, i := range pivots[:n] {
				dst[j], coeff[j] = initRow(i)
			}
			first := uint32(0)
			for _, lost := range missing {
				discmath.AddProducts(d.fastSymbols[first*d.symbolSz:], int(d.symbolSz), int(lost-first), n, int(first), &dst, &coeff)
				first = lost + 1
			}
			// A caller-provided destination can end inside the final row.
			// If that row was lost, first == K and no sources remain.
			if first < d.k {
				discmath.AddProducts(d.fastSymbols[first*d.symbolSz:], int(d.symbolSz), int(full-first), n, int(first), &dst, &coeff)
				if full < d.k {
					for j := range n {
						discmath.OctVecMulAdd(dst[j], d.tailBuf, coeff[j][full])
					}
				}
			}
			pivots = pivots[n:]
		}
		return
	}
	for _, i := range pivots {
		dst, coeff := initRow(i)
		for j, seen := range d.fastSeen {
			if seen {
				discmath.OctVecMulAdd(dst, d.fastSymbol(uint32(j)), coeff[j])
			}
		}
	}
}

// projectRepairRows folds the source plan's back-substitution into the
// first repair tuples. For D' = U^-1 D_upper and Z = the nonU solution,
// the permuted intermediate symbols are [D' + (U^-1 E) Z ; Z]. Thus
// a repair tuple R gives R_U D' + (R_nonU + R_U U^-1 E) Z. Keep R_U as
// a short row list and the second (binary) factor as a packed mask.
func (p *raptorParams) projectRepairRows(arena *matrixArena, plan *solvePlan, e *discmath.PlainMatrixGF2) {
	count := projectionCount(p._KPadded)
	stride := (plan.nonU + 7) / 8
	plan.repairMasks = arena.newZeroedBytes(int(count * stride))
	plan.repairStarts = arena.newU32Dirty(int(count) + 1)
	var cols [maxEncodingDegree]uint32
	list := arena.newU32Dirty(int(count) * len(cols))[:0]
	for i := uint32(0); i < count; i++ {
		plan.repairStarts[i] = uint32(len(list))
		mask := plan.repairMasks[i*stride : (i+1)*stride]
		row := p.calcEncodingRow(p._KPadded + i)
		for _, col := range row.columns(&cols, p) {
			c := plan.colInv[col]
			if c < plan.uSize {
				list = append(list, c)
				discmath.OctVecAdd(mask, e.GetRow(c))
			} else {
				j := c - plan.uSize
				mask[j/8] ^= 1 << (j % 8)
			}
		}
	}
	plan.repairStarts[count] = uint32(len(list))
	plan.repairCols = list
}

// subtractKnown computes G X0 using the cached source plan. Never read
// missing rows from fastSymbols, which can still contain a previous block.
func (d *Decoder) subtractKnown(arena *matrixArena, plan *solvePlan, rhs *discmath.MatrixGF256, pivots []uint32) {
	p := d.pm
	buf := getSymbolBuf(int(p._KPadded))
	defer putSymbolBuf(buf)
	buf.s = buf.s[:p._KPadded]
	zero := zeroSymbol(d.symbolSz)
	for i := range buf.s {
		data := zero
		if i < len(d.fastSeen) && d.fastSeen[i] {
			data = d.fastSymbol(uint32(i))
		}
		buf.s[i] = symbol{ID: uint32(i), Data: data}
	}

	dUpper, smallD := p.solvePlanRHS(arena, plan, buf.s, d.symbolSz)
	scratch := arena.newU32Dirty(int(plan.nonU))
	for _, i := range pivots {
		plan.projectRepair(rhs.GetRow(i), d.slowSymbol(int(i)), d.slowIDs[i]-d.k, dUpper, smallD, scratch)
	}
}

// projectRepair subtracts a projected repair from first. The decoder
// stores the upper and dense solution in separate matrices.
func (plan *solvePlan) projectRepair(dst, first []byte, id uint32, upper, small *discmath.MatrixGF256, scratch []uint32) {
	cols := plan.repairCols[plan.repairStarts[id]:plan.repairStarts[id+1]]
	discmath.OctVecAddRowsTo(dst, first, upper, cols)
	dense := plan.appendDenseCols(scratch[:0], id, 0)
	if len(dense) > 0 {
		discmath.OctVecAddRows(dst, small, dense)
	}
}

// base is the row where the dense solution starts in the caller's matrix.
func (plan *solvePlan) appendDenseCols(dst []uint32, id, base uint32) []uint32 {
	stride := (plan.nonU + 7) / 8
	for b, v := range plan.repairMasks[id*stride : (id+1)*stride] {
		for ; v != 0; v &= v - 1 {
			dst = append(dst, base+plan.luPerm[8*b+bits.TrailingZeros8(v)])
		}
	}
	return dst
}
