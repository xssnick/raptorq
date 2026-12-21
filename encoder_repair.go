package raptorq

import "github.com/xssnick/raptorq/internal/discmath"

// A full matrix may have been prepared speculatively based on the preceding
// block. Remember whether this block actually needed a distant repair ID.
const (
	fullReady = 1
	fullLong  = 2
)

// Short symbols make decoding each projection mask relatively expensive
// compared with a full back-substitution. Use a shorter prefix of the
// same shared plan in that case.
func (e *Encoder) projectionLimit() uint32 {
	k := e.params._KPadded
	switch {
	case e.symbolSz < 128:
		return encoderRepairPrefix
	case e.symbolSz < 256:
		return min(maxEncoderRepairPrefix, max(encoderRepairPrefix, k/5))
	default:
		return projectionCount(k)
	}
}

// id is the repair offset: external K+id maps to internal K'+id.
func (e *Encoder) repairInto(dst []byte, id, expected uint32) error {
	state := e.ready.Load()
	if state == 0 {
		e.mu.Lock()
		state = e.ready.Load()
		if state == 0 {
			defer e.mu.Unlock()
			return e.prepareRepair(dst, id, expected)
		}
		e.mu.Unlock()
	}
	if state == fullReady && id >= e.projectionLimit() {
		e.ready.Store(fullLong)
	}
	e.params.genSymbolInto(dst, e.relaxed, e.params._KPadded+id)
	return nil
}

// prepareRepair holds mu. Requests can arrive in any order. The batch
// size or an estimate from the previous block only determines how much
// work to do ahead of time.
func (e *Encoder) prepareRepair(dst []byte, id, expected uint32) error {
	p := e.params
	limit := e.projectionLimit()
	e.high = max(e.high, min(id, limit)+1)
	if id < shortRepairPrefix && e.valid&(1<<id) != 0 {
		copy(dst, e.direct[id*e.symbolSz:])
		return nil
	}

	plan := e.projected
	if plan == nil {
		if done, err := e.tryDirect(dst, id, expected); done || err != nil {
			return err
		}
		entry, err := p.sourceEntry()
		if err != nil {
			return err
		}
		plan = entry.plan
		e.bindSources()
		if e.relaxed == nil {
			e.relaxed = discmath.NewMatrixGF256(p._L, e.symbolSz)
		}
	}

	if id < limit && expected <= limit && len(plan.repairStarts) != 0 {
		e.project(dst, id, plan)
		return nil
	}

	if e.projected == nil {
		arena := p.newApplyArena(plan, e.symbolSz)
		p.applyPlanInto(arena, plan, e.symbols, e.relaxed)
		arena.release()
	} else {
		// The projected solution already occupies relaxed. Preserve just
		// its dense tail before overwriting it in final column order.
		arena := newMatrixArena(int(plan.nonU) * int(e.symbolSz))
		small := arena.newSymbolRows(plan.nonU, e.symbolSz)
		copy(small.Data, e.relaxed.Data[plan.uSize*e.symbolSz:])
		p.backSubstitute(plan, e.symbols, small, e.relaxed)
		arena.release()
		e.projected = nil
	}
	if id >= limit {
		e.ready.Store(fullLong)
	} else {
		e.ready.Store(fullReady)
	}
	p.genSymbolInto(dst, e.relaxed, p._KPadded+id)
	return nil
}

// Direct products use cached rows of the systematic generator. With no
// history, try at most one pass over the block before switching to a solve.
func (e *Encoder) tryDirect(dst []byte, id, expected uint32) (bool, error) {
	if id >= shortRepairPrefix {
		return false, nil
	}
	// At K=1 only the first column contributes. The remaining K'-1
	// source rows are zero padding, so no scratch or plan is needed.
	if e.k == 1 {
		copy(dst, e.source(0))
		if c := rows10[id*e.params._KPadded]; c != 1 {
			discmath.OctVecMul(dst, c)
		}
		return true, nil
	}
	if e.symbolSz < 128 || (e.k < minProjectedK && e.params._KPadded != 10) {
		return false, nil
	}
	width, limit := uint32(1), uint32(directLossLimit)
	fast := discmath.HasFastAddProducts(e.symbolSz)
	if fast {
		width, limit = 4, directSIMDLossLimit()
	}
	if expected > limit || id >= limit {
		return false, nil
	}
	// Avoid a series of extra scans when demand unexpectedly grows.
	if (expected == 0 && id >= width) || (expected == 1 && id != 0) {
		return false, nil
	}

	stride, t := e.params._KPadded, e.symbolSz
	rows := precomputedRows(stride)
	if rows == nil {
		entry, err := e.params.sourceEntry()
		if err != nil {
			return false, err
		}
		rows = encoderPlans.repairRows(e.params, entry, shortRepairPrefix)
	}
	start := id / width * width
	// A batch knows exactly how many outputs the last group needs. An
	// estimate from the preceding block must still cover the requested ID.
	if id < expected {
		width = min(width, expected-start)
	}
	// Reserve just the requested batch or the first speculative group.
	// If demand grows, expand once and keep all previously cached rows.
	if size := int(max(start+width, expected) * t); len(e.direct) < size {
		if e.direct != nil {
			size = int(limit * t)
		}
		buf := make([]byte, size)
		copy(buf, e.direct)
		e.direct = buf
	}
	out := e.direct[start*t : (start+width)*t]
	clear(out)
	rows = rows[start*stride:]
	if fast {
		var targets, coeff [4][]byte
		for i := uint32(0); i < width; i++ {
			targets[i] = out[i*t : (i+1)*t]
			coeff[i] = rows[i*stride:][:e.k]
		}
		// Full rows are contiguous in both modes. Only the final padded
		// row may live separately when the encoder borrows its input.
		full := len(e.data) / int(t)
		discmath.AddProducts(e.data, int(t), full, int(width), 0, &targets, &coeff)
		if full < int(e.k) {
			tail := e.source(uint32(full))
			for i := uint32(0); i < width; i++ {
				discmath.OctVecMulAdd(targets[i], tail, coeff[i][full])
			}
		}
	} else {
		for j := uint32(0); j < e.k; j++ {
			discmath.OctVecMulAdd(out, e.source(j), rows[j])
		}
	}
	e.valid |= ((1 << width) - 1) << start
	copy(dst, e.direct[id*t:])
	return true, nil
}

// A source plan is square, so U and the dense solution fit in the same
// L rows that would otherwise hold all the intermediate symbols.
func (e *Encoder) project(dst []byte, id uint32, plan *solvePlan) {
	if e.projected == nil {
		t := e.symbolSz
		split := plan.uSize * t
		upper := discmath.MatrixGF256{Rows: plan.uSize, Cols: t, Data: e.relaxed.Data[:split]}
		small := discmath.MatrixGF256{Rows: plan.nonU, Cols: t, Data: e.relaxed.Data[split:]}
		arena := newMatrixArena(int(t) + int(plan.nonU) + symbolRowsAlign)
		e.params.solvePlanRHSInto(arena, plan, e.symbols, &upper, &small)
		arena.release()
		e.projected = plan
		if cap(e.scratch) < int(plan.nonU)+maxEncodingDegree {
			e.scratch = make([]uint32, 0, plan.nonU+maxEncodingDegree)
		}
	}
	// Both halves occupy consecutive rows of relaxed. Accumulate both
	// contributions in one pass without reading the output back.
	cols := append(e.scratch[:0], plan.repairCols[plan.repairStarts[id]:plan.repairStarts[id+1]]...)
	cols = plan.appendDenseCols(cols, id, plan.uSize)
	discmath.OctVecAddRowsTo(dst, nil, e.relaxed, cols)
}
