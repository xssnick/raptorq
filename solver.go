package raptorq

import (
	"errors"
	"fmt"
	"sync"

	"github.com/xssnick/raptorq/internal/discmath"
)

var errNotEnoughSymbols = errors.New("not enough symbols")

var ErrNotEnoughSymbols = errNotEnoughSymbols

type matrixArena struct {
	chunks        [][]byte
	chunkIdx      int
	cur           []byte
	matrices      []discmath.MatrixGF256
	plainMatrices []discmath.PlainMatrixGF2
	encodingRows  []encodingRow
	u32s          []uint32
	bools         []bool
}

var matrixArenaPool sync.Pool

func newMatrixArena(initialCap int) *matrixArena {
	if initialCap < 4096 {
		initialCap = 4096
	}

	if v := matrixArenaPool.Get(); v != nil {
		arena := v.(*matrixArena)
		arena.reset(initialCap)
		return arena
	}

	arena := &matrixArena{}
	arena.reset(initialCap)
	return arena
}

func (a *matrixArena) reset(initialCap int) {
	if len(a.chunks) == 0 || cap(a.chunks[0]) < initialCap {
		a.chunks = [][]byte{make([]byte, initialCap)}
	} else {
		a.chunks[0] = a.chunks[0][:cap(a.chunks[0])]
	}
	a.chunkIdx = 0
	a.cur = a.chunks[0][:0]

	if cap(a.matrices) < 128 {
		a.matrices = make([]discmath.MatrixGF256, 0, 128)
	} else {
		a.matrices = a.matrices[:0]
	}
	if cap(a.plainMatrices) < 16 {
		a.plainMatrices = make([]discmath.PlainMatrixGF2, 0, 16)
	} else {
		a.plainMatrices = a.plainMatrices[:0]
	}
	if cap(a.encodingRows) < 128 {
		a.encodingRows = make([]encodingRow, 0, 128)
	} else {
		a.encodingRows = a.encodingRows[:0]
	}
	a.u32s = a.u32s[:0]
	a.bools = a.bools[:0]
}

func (a *matrixArena) release() {
	const maxRetainedArena = 64 << 20
	total := 0
	for _, chunk := range a.chunks {
		total += cap(chunk)
	}
	if len(a.chunks) == 0 || total > maxRetainedArena {
		*a = matrixArena{}
		return
	}
	matrixArenaPool.Put(a)
}

func (a *matrixArena) newBytes(size int) []byte {
	if size == 0 {
		return nil
	}
	if cap(a.cur)-len(a.cur) < size {
		chunkSize := cap(a.cur) * 2
		if chunkSize < size {
			chunkSize = size
		}
		a.chunkIdx++
		if a.chunkIdx < len(a.chunks) && cap(a.chunks[a.chunkIdx]) >= size {
			a.cur = a.chunks[a.chunkIdx][:0]
		} else {
			chunk := make([]byte, chunkSize)
			if a.chunkIdx < len(a.chunks) {
				a.chunks[a.chunkIdx] = chunk
				a.chunks = a.chunks[:a.chunkIdx+1]
			} else {
				a.chunks = append(a.chunks, chunk)
			}
			a.cur = chunk[:0]
		}
	}

	offset := len(a.cur)
	a.cur = a.cur[:offset+size]
	return a.cur[offset : offset+size]
}

func (a *matrixArena) newZeroedBytes(size int) []byte {
	data := a.newBytes(size)
	clear(data)
	return data
}

func (a *matrixArena) newGF256(rows, cols uint32) *discmath.MatrixGF256 {
	size := int(rows) * int(cols)
	data := a.newZeroedBytes(size)
	return a.newGF256FromData(rows, cols, data)
}

// symbolRowsAlign is the alignment of the symbol rows the arena hands out.
// The row kernels step through a row 16 or 32 bytes at a time: from a 64 byte
// boundary none of the steps straddles a cache line when the row length is a
// multiple of 64, and as few as the length allows otherwise. Without it the
// start of a matrix depends on whatever was allocated before it.
const symbolRowsAlign = 64

// newSymbolBytes is newBytes for symbol rows, see symbolRowsAlign. The block
// is placed at a multiple of symbolRowsAlign from the start of its chunk:
// chunks are at least 4096 bytes long, and the allocator aligns such blocks
// to more than that (Test_ArenaSymbolRowsAligned checks the addresses).
func (a *matrixArena) newSymbolBytes(size int) []byte {
	pad := -len(a.cur) & (symbolRowsAlign - 1)
	if cap(a.cur)-len(a.cur) >= pad+size {
		a.cur = a.cur[:len(a.cur)+pad]
	} else {
		// no room for the padded block: leave the rest of the chunk, the
		// next one starts aligned
		a.cur = a.cur[:cap(a.cur)]
	}
	return a.newBytes(size)
}

// newSymbolRows returns a dirty matrix of symbol rows, see symbolRowsAlign
func (a *matrixArena) newSymbolRows(rows, cols uint32) *discmath.MatrixGF256 {
	return a.newGF256FromData(rows, cols, a.newSymbolBytes(int(rows)*int(cols)))
}

func (a *matrixArena) newGF256FromData(rows, cols uint32, data []byte) *discmath.MatrixGF256 {
	if len(a.matrices) == cap(a.matrices) {
		return &discmath.MatrixGF256{
			Rows: rows,
			Cols: cols,
			Data: data,
		}
	}

	idx := len(a.matrices)
	a.matrices = a.matrices[:idx+1]
	m := &a.matrices[idx]
	*m = discmath.MatrixGF256{
		Rows: rows,
		Cols: cols,
		Data: data,
	}
	return m
}

func (a *matrixArena) newU32(n int) []uint32 {
	res := a.newU32Dirty(n)
	clear(res)
	return res
}

// newU32Dirty returns a possibly stale buffer, for callers that
// fully overwrite it before the first read
func (a *matrixArena) newU32Dirty(n int) []uint32 {
	if n == 0 {
		return nil
	}
	offset := len(a.u32s)
	needed := offset + n
	if needed > cap(a.u32s) {
		nextCap := cap(a.u32s) * 2
		if nextCap < needed {
			nextCap = needed
		}
		next := make([]uint32, offset, nextCap)
		copy(next, a.u32s)
		a.u32s = next
	}
	a.u32s = a.u32s[:needed]
	return a.u32s[offset:needed]
}

func (a *matrixArena) newBool(n int) []bool {
	if n == 0 {
		return nil
	}
	offset := len(a.bools)
	needed := offset + n
	if needed > cap(a.bools) {
		nextCap := cap(a.bools) * 2
		if nextCap < needed {
			nextCap = needed
		}
		next := make([]bool, offset, nextCap)
		copy(next, a.bools)
		a.bools = next
	}
	a.bools = a.bools[:needed]
	res := a.bools[offset:needed]
	clear(res)
	return res
}

func (a *matrixArena) newGF2(rows, cols uint32) *discmath.PlainMatrixGF2 {
	data := a.newBytes(discmath.PlainMatrixGF2DataSize(rows, cols))
	if len(a.plainMatrices) == cap(a.plainMatrices) {
		m := &discmath.PlainMatrixGF2{}
		discmath.InitPlainMatrixGF2(m, rows, cols, data)
		return m
	}

	idx := len(a.plainMatrices)
	a.plainMatrices = a.plainMatrices[:idx+1]
	m := &a.plainMatrices[idx]
	discmath.InitPlainMatrixGF2(m, rows, cols, data)
	return m
}

func (a *matrixArena) newEncodingRows(n int) []encodingRow {
	if n == 0 {
		return nil
	}
	offset := len(a.encodingRows)
	needed := offset + n
	if needed > cap(a.encodingRows) {
		nextCap := cap(a.encodingRows) * 2
		if nextCap < needed {
			nextCap = needed
		}
		next := make([]encodingRow, offset, nextCap)
		copy(next, a.encodingRows)
		a.encodingRows = next
	}
	a.encodingRows = a.encodingRows[:needed]
	return a.encodingRows[offset:needed]
}

func (p *raptorParams) newSolveArena(count, symSz uint32) *matrixArena {
	rows := p._S + count
	dataRows := rows + p._H

	// U^-1 D_upper and smallD together use at most dataRows symbol rows,
	// plus the HDPC accumulator and L rows for C. For a source plan alone
	// symSz is zero. Allow L*L/8 for binary blocks and the dense system,
	// plus alignment padding and slack for small blocks.
	estimate := (int(dataRows)+int(p._L)+1)*int(symSz) + int(p._L)*int(p._L)/8 + 1024
	const maxInitialArena = 64 << 20
	if estimate > maxInitialArena {
		estimate = maxInitialArena
	}
	arena := newMatrixArena(estimate)
	// the upper matrix and the row lists of the plan scale with nnz (~avg LT
	// degree 7 per row + LDPC), the permutations and cursors with the rows
	nnzEstimate := 3*p._B + 3*p._S + 8*count
	typedCap := int(4*nnzEstimate + 12*(rows+p._L+p._P))
	if symSz == 0 && p._KPadded >= minProjectedK {
		// The source plan also stores a sparse list per projected repair.
		typedCap += int(projectionCount(p._KPadded))*(maxEncodingDegree+1) + 1
	}
	if cap(arena.u32s) < typedCap {
		arena.u32s = make([]uint32, 0, typedCap)
	}
	if cap(arena.bools) < int(rows+2*p._L) {
		arena.bools = make([]bool, 0, int(rows+2*p._L))
	}
	if cap(arena.encodingRows) < int(count) {
		arena.encodingRows = make([]encodingRow, 0, count)
	}
	return arena
}

// newApplyArena returns an arena for applyPlan alone, with the result kept
// outside of it: U^-1 D_upper, smallD and the HDPC accumulator are symbol
// rows with their alignment padding, the scratch of the dense system is nonU
// bytes
func (p *raptorParams) newApplyArena(plan *solvePlan, symSz uint32) *matrixArena {
	rows := plan.uSize + plan.lower + p._H + 1
	return newMatrixArena(int(rows)*int(symSz) + int(plan.nonU) + 3*symbolRowsAlign)
}

func (p *raptorParams) Solve(symbols []Symbol) (*discmath.MatrixGF256, error) {
	res, _, err := p.solve(symbols, true, nil)
	return res, err
}

// solve returns the L intermediate symbols of the block the symbols belong
// to. With keepResult the result is heap allocated and the returned arena is
// nil, otherwise the result lives in the returned arena, which the caller
// releases once it is done with the result.
//
// rowFor optionally overrides calcEncodingRow with a caller cache, nil means direct
func (p *raptorParams) solve(symbols []symbol, keepResult bool, rowFor func(uint32) encodingRow) (*discmath.MatrixGF256, *matrixArena, error) {
	arena := p.newSolveArena(uint32(len(symbols)), uint32(len(symbols[0].Data)))

	var plan solvePlan
	if err := p.buildPlan(arena, &plan, symbols, rowFor); err != nil {
		arena.release()
		return nil, nil, err
	}

	c := p.applyPlan(arena, &plan, symbols, keepResult)
	if keepResult {
		arena.release()
		return c, nil, nil
	}
	return c, arena, nil
}

// solveSource is solve for the K' source symbols 0..K'-1 of an encoder, in
// that order. Their plan is the same for every block of the same K', so it
// is kept in encoderPlans and a later encoder only runs the data dependent
// part.
func (p *raptorParams) solveSource(symbols []symbol) (*discmath.MatrixGF256, error) {
	plan, err := p.sourcePlan()
	if err != nil {
		return nil, err
	}
	arena := p.newApplyArena(plan, uint32(len(symbols[0].Data)))
	c := p.applyPlan(arena, plan, symbols, true)
	arena.release()
	return c, nil
}

func (p *raptorParams) sourcePlan() (*solvePlan, error) {
	entry, err := p.sourceEntry()
	if err != nil {
		return nil, err
	}
	return entry.plan, nil
}

// sourceEntry is also used by a receiver that has never encoded a block.
// No source payloads are needed to construct the plan.
func (p *raptorParams) sourceEntry() (*cachedPlan, error) {
	if entry := encoderPlans.get(p._KPadded); entry != nil {
		return entry, nil
	}
	arena := p.newSolveArena(p._KPadded, 0)
	defer arena.release()
	var plan solvePlan
	if err := p.buildPlan(arena, &plan, nil, nil); err != nil {
		return nil, err
	}
	return encoderPlans.put(p._KPadded, &plan), nil
}

// buildPlan fills plan for the given symbols, of which only the ids are
// used. A nil slice denotes the source IDs 0..K'-1, including padding.
// All plan memory is taken from the arena. It fails with
// errNotEnoughSymbols when the symbols do not determine the block.
func (p *raptorParams) buildPlan(arena *matrixArena, plan *solvePlan, symbols []symbol, rowFor func(uint32) encodingRow) error {
	var eRows []encodingRow
	if symbols == nil {
		eRows = arena.newEncodingRows(int(p._KPadded))
		for i := range eRows {
			eRows[i] = p.calcEncodingRow(uint32(i))
		}
	} else {
		if rowFor == nil {
			rowFor = p.calcEncodingRow
		}
		eRows = arena.newEncodingRows(len(symbols))
		for i, symbol := range symbols {
			eRows[i] = rowFor(symbol.ID)
		}
	}

	// exact bound: LDPC/ident nonzeros plus the actual degree of every encoding row
	maxUpperNonZero := 3*p._B + 3*p._S
	for i := range eRows {
		maxUpperNonZero += eRows[i].Size()
	}
	aUpperRows := p._S + uint32(len(eRows))

	// The upper matrix is built directly as a row index (CSR): every row is
	// [cells of the columns < W | PI cells], ltEnds marks the split. Cells
	// are never duplicated: the LT walk is duplicate-free since W is prime,
	// the PI walk since P1 is prime, LDPC2 since P >= 2 (see
	// Test_ParamsTableInvariants), LDPC1 duplicates are filtered here.
	S, B, W, P := p._S, p._B, p._W, p._P
	up := upperCSR{
		rowStarts: arena.newU32Dirty(int(aUpperRows + 1)),
		ltEnds:    arena.newU32Dirty(int(aUpperRows)),
		rowXor:    arena.newU32Dirty(int(aUpperRows)),
		cols:      arena.newU32Dirty(int(maxUpperNonZero)),
		colCnt:    arena.newU32(int(W)),
	}
	upCols := up.cols

	// LDPC rows. Column i = j*S + b of LDPC1 has cells in rows b, b+a, b+2a
	// (mod S) with a = j+1, so row s holds the columns j*S + {s, s-a, s-2a};
	// they are emitted in ascending order, as the column-wise walk would
	nb := (B + S - 1) / S
	n := uint32(0)
	for s, jp := uint32(0), uint32(0); s < S; s++ {
		up.rowStarts[s] = n
		x := uint32(0)
		am := uint32(1) % S
		for j, base := uint32(0), uint32(0); j < nb; j, base = j+1, base+S {
			c0 := s
			c1 := s + S - am
			if c1 >= S {
				c1 -= S
			}
			c2 := c1 + S - am
			if c2 >= S {
				c2 -= S
			}
			if c0 > c1 {
				c0, c1 = c1, c0
			}
			if c1 > c2 {
				c1, c2 = c2, c1
			}
			if c0 > c1 {
				c0, c1 = c1, c0
			}
			if i := base + c0; i < B {
				upCols[n] = i
				n++
				x ^= i
			}
			if c1 != c0 {
				if i := base + c1; i < B {
					upCols[n] = i
					n++
					x ^= i
				}
			}
			if c2 != c1 {
				if i := base + c2; i < B {
					upCols[n] = i
					n++
					x ^= i
				}
			}
			am++
			if am == S {
				am = 0
			}
		}

		// Ident
		upCols[n] = s + B
		n++
		up.ltEnds[s] = n
		up.rowXor[s] = x ^ (s + B)

		// LDPC 2, jp tracks s % P
		upCols[n] = jp + W
		jp++
		if jp == P {
			jp = 0
		}
		upCols[n+1] = jp + W
		n += 2
	}

	// Encode
	for ri := range eRows {
		row := S + uint32(ri)
		up.rowStarts[row] = n
		up.ltEnds[row], n, up.rowXor[row] = eRows[ri].encodeTo(upCols, up.colCnt, n, p)
	}
	up.rowStarts[aUpperRows] = n

	uSize, rowPermutation, colPermutation := inactivateDecode(arena, aUpperRows, p._L, p._P, &up, p)

	lower := aUpperRows - uSize
	nonU := p._L - uSize
	*plan = solvePlan{
		uSize:   uSize,
		lower:   lower,
		nonU:    nonU,
		rowPerm: rowPermutation,
		colPerm: colPermutation,
		colInv:  inversePermutationArena(arena, colPermutation),
	}

	// The packed factorization consumes whole words. E can keep its
	// shorter byte stride, since RowAddMany leaves the padding zero.
	upper := arena.newGF2(lower, (nonU+63)&^63)
	e := buildPermutedUpperArena(arena, plan, &up, aUpperRows, p._L, upper)

	// Forward substitution of E through U, which is unit lower-triangular
	// (see buildPermutedUpperArena): row r of E' = U^-1 E is E_r ^ the XOR of
	// the finished rows c < r with U[r][c] = 1
	for r := uint32(0); r < uSize; r++ {
		e.RowAddMany(r, e, plan.fwdRow(r))
	}
	if symbols == nil && p._KPadded >= minProjectedK {
		p.projectRepairRows(arena, plan, e)
	}

	// RowToGF256 overwrites the upper rows and hdpcStream clears the
	// remaining H rows if they are needed, so smallA can start dirty.
	smallA := arena.newGF256FromData(lower+p._H, nonU, arena.newBytes(int(lower+p._H)*int(nonU)))
	// Accumulate gLeft * E' before expanding any binary rows to GF(256).
	for l := uint32(0); l < lower; l++ {
		upper.RowAddMany(l, e, plan.gRow(l))
	}

	plan.luPerm = arena.newU32Dirty(int(smallA.Rows))
	plan.luScale = arena.newBytes(int(nonU))
	// Keep the binary pivots even when HDPC rows are needed to finish
	// the factorization. Preserve the existing two-row overhead threshold
	// for skipping both HDPC passes.
	prefix := discmath.FactorBinaryPrefix(upper, smallA, plan.luPerm, plan.luScale)
	if lower >= nonU+2 && prefix == nonU {
		plan.lu = *smallA
		plan.lu.Rows = lower
		plan.lu.Data = plan.lu.Data[:lower*nonU]
		plan.luPerm = plan.luPerm[:lower]
		return nil
	}

	// the HDPC (a, b) random pairs are identical for both hdpcStream calls
	// of a solve, compute them once; a+r+1 < 2H so one conditional subtract
	// equals % H
	tRows := p._KPadded + p._S
	hdpcAB := arena.newU32Dirty(int(2 * (tRows - 1)))
	for col := uint32(0); col+1 < tRows; col++ {
		a := random(col+1, 6, p._H)
		b := a + random(col+1, 7, p._H-1) + 1
		if b >= p._H {
			b -= p._H
		}
		hdpcAB[2*col] = a
		hdpcAB[2*col+1] = b
	}
	plan.hdpcAB = hdpcAB

	// smallALower = HDPC * [E' ; unit columns] + [0 | I_H]. Row col of the
	// HDPC input is the column at permuted position inv: E' row inv for a U
	// column, else the unit vector of smallA column inv-uSize (the HDPC
	// block right of U). Original columns < K'+S never sit in the last H
	// permuted positions (the identity part), so inv-uSize < nonU-H.
	smallALower := arena.newGF256FromData(p._H, nonU, smallA.Data[lower*nonU:])
	scratch := arena.newBytes(int(nonU))
	colInv := plan.colInv
	p.hdpcStream(smallALower, arena.newBytes(int(nonU)), hdpcAB, func(col uint32) []byte {
		if inv := colInv[col]; inv < uSize {
			e.RowToGF256(inv, scratch)
		} else {
			clear(scratch)
			scratch[inv-uSize] = 1
		}
		return scratch
	})
	for i := uint32(1); i <= p._H; i++ {
		smallALower.Data[(p._H-i)*nonU+nonU-i] ^= 1
	}

	// Apply the packed pivots to the HDPC rows before resuming elimination.
	plan.lu = *smallA
	if err := discmath.CompleteFactor(&plan.lu, plan.luPerm, plan.luScale, lower, prefix); err != nil {
		if errors.Is(err, discmath.ErrNotSolvable) {
			return errNotEnoughSymbols
		}
		return fmt.Errorf("failed to calc gauss elimination: %w", err)
	}
	return nil
}

// applyPlan is the data dependent part of solve: it returns the L
// intermediate symbols for the payloads of symbols, which must be the symbols
// the plan was built for, in the same order. The plan is only read. With
// keepResult the result is heap allocated, otherwise it lives in the arena.
func (p *raptorParams) applyPlan(arena *matrixArena, plan *solvePlan, symbols []symbol, keepResult bool) *discmath.MatrixGF256 {
	symSz := uint32(len(symbols[0].Data))
	var c *discmath.MatrixGF256
	if keepResult {
		c = discmath.NewMatrixGF256(p._L, symSz)
	} else {
		c = arena.newSymbolRows(p._L, symSz)
	}
	p.applyPlanInto(arena, plan, symbols, c)
	return c
}

// dRow returns the input payload of permuted row r, nil for an LDPC row.
func (p *raptorParams) dRow(plan *solvePlan, symbols []symbol, r uint32) []byte {
	if o := plan.rowPerm[r]; o >= p._S {
		return symbols[o-p._S].Data
	}
	return nil
}

// solvePlanRHS stops before back-substitution. Return U^-1 D_upper and
// the nonU solution in LU pivot order, both backed by arena.
func (p *raptorParams) solvePlanRHS(arena *matrixArena, plan *solvePlan, symbols []symbol, symSz uint32) (*discmath.MatrixGF256, *discmath.MatrixGF256) {
	upper := arena.newSymbolRows(plan.uSize, symSz)
	small := arena.newSymbolRows(plan.lu.Rows, symSz)
	p.solvePlanRHSInto(arena, plan, symbols, upper, small)
	return upper, small
}

// solvePlanRHSInto also accepts encoder-owned storage so that an encoder
// can keep the solution across repair requests without holding an arena.
func (p *raptorParams) solvePlanRHSInto(arena *matrixArena, plan *solvePlan, symbols []symbol, dUpper, smallD *discmath.MatrixGF256) {
	uSize, lower, symSz := plan.uSize, plan.lower, dUpper.Cols

	// Forward substitution through U: row r of U^-1 D_upper is D_r ^ the XOR
	// of the finished rows c < r with U[r][c] = 1, each row is written once
	for r := uint32(0); r < uSize; r++ {
		discmath.OctVecAddRowsTo(dUpper.GetRow(r), p.dRow(plan, symbols, r), dUpper, plan.fwdRow(r))
	}

	// smallDUpper = D_lower ^ gLeft * U^-1 D_upper
	for l := uint32(0); l < lower; l++ {
		discmath.OctVecAddRowsTo(smallD.GetRow(l), p.dRow(plan, symbols, uSize+l), dUpper, plan.gRow(l))
	}

	if len(plan.hdpcAB) != 0 {
		// smallDLower = HDPC * U^-1 D_upper, the D rows of the HDPC constraints are zero
		smallDLower := arena.newGF256FromData(p._H, symSz, smallD.Data[lower*symSz:])
		acc := arena.newSymbolBytes(int(symSz))
		if !hdpcPayload(smallDLower, acc, plan, dUpper) {
			colInv := plan.colInv
			p.hdpcStream(smallDLower, acc, plan.hdpcAB, func(col uint32) []byte {
				if inv := colInv[col]; inv < uSize {
					return dUpper.GetRow(inv)
				}
				return nil
			})
		}
	}

	// the solution row r of the dense system ends up at smallD.GetRow(luPerm[r])
	plan.solveLU(smallD, arena)
}

// applyPlanInto overwrites all L intermediate symbols in c. Its storage
// must be disjoint from the input symbols and arena scratch.
func (p *raptorParams) applyPlanInto(arena *matrixArena, plan *solvePlan, symbols []symbol, c *discmath.MatrixGF256) {
	_, smallD := p.solvePlanRHS(arena, plan, symbols, c.Cols)
	p.backSubstitute(plan, symbols, smallD, c)
}

// Only the dense solution and the original inputs are needed to finish C.
func (p *raptorParams) backSubstitute(plan *solvePlan, symbols []symbol, smallD, c *discmath.MatrixGF256) {
	uSize, nonU, luPerm := plan.uSize, plan.nonU, plan.luPerm

	// c rows are placed directly at their final (inverse column permutation)
	// positions, so no permutation pass is needed at the end: assembly row r
	// of the solution lives at c row colPerm[r].
	colPerm := plan.colPerm
	for r := uint32(0); r < nonU; r++ {
		c.RowSet(colPerm[uSize+r], smallD.GetRow(luPerm[r]))
	}

	// Back-substitution through the original upper rows: x_r = D_r ^ the XOR
	// of the other solved columns of row r, its U part (c < r) is already done
	for r := uint32(0); r < uSize; r++ {
		discmath.OctVecAddRowsTo(c.GetRow(colPerm[r]), p.dRow(plan, symbols, r), c, plan.backRow(r))
	}
}

// upperCSR is the sparse binary upper matrix as a row index: the cells of row
// r are cols[rowStarts[r]:rowStarts[r+1]], those of the columns < W come
// first and end at ltEnds[r]. rowXor is the XOR of the columns < W of a row,
// colCnt counts the encoding row cells of every column < W.
type upperCSR struct {
	rowStarts []uint32
	ltEnds    []uint32
	rowXor    []uint32
	cols      []uint32
	colCnt    []uint32
}

func inversePermutationArena(arena *matrixArena, mut []uint32) []uint32 {
	// mut is an exact permutation, so every index is written before any read
	res := arena.newU32Dirty(len(mut))
	for i, u := range mut {
		res[u] = uint32(i)
	}
	return res
}

// buildPermutedUpperArena splits the permuted sparse upper matrix directly into the
// blocks the solver needs, without materializing the dense permuted matrix:
//
//	| U (row lists)     | E (GF2)         |   rows < uSize
//	| gLeft (row lists) | smallAUpper bin |   rows >= uSize
//
// The inactivation decoder makes U unit lower-triangular: when it picks a row,
// every still active column of that row is either the row's pivot or gets
// inactivated in the same step, so a U row has no cell right of its diagonal.
// This is checked here, the forward and back substitutions rely on it.
//
// The rows are walked in permuted order, so the row lists of the plan (see
// solvePlan) are written sequentially. E is returned, smallAUpper is filled
// in the caller-provided zeroed view.
func buildPermutedUpperArena(arena *matrixArena, plan *solvePlan, up *upperCSR, rows, cols uint32, smallAUpper *discmath.PlainMatrixGF2) *discmath.PlainMatrixGF2 {
	uSize, lower := plan.uSize, plan.lower
	rowPerm, colInv := plan.rowPerm, plan.colInv
	rowStarts, upCols := up.rowStarts, up.cols
	e := arena.newGF2(uSize, cols-uSize)

	gTotal := uint32(0)
	for _, o := range rowPerm[uSize:rows] {
		gTotal += rowStarts[o+1] - rowStarts[o]
	}
	// every U row has exactly one pivot cell
	uTotal := rowStarts[rows] - gTotal - uSize

	fwdStarts := arena.newU32Dirty(int(uSize + 1))
	fwdCols := arena.newU32Dirty(int(uTotal))
	backStarts := arena.newU32Dirty(int(uSize + 1))
	backCols := arena.newU32Dirty(int(uTotal))
	fn, bn := uint32(0), uint32(0)
	for r := uint32(0); r < uSize; r++ {
		o := rowPerm[r]
		fwdStarts[r], backStarts[r] = fn, bn
		pivots := 0
		for _, c := range upCols[rowStarts[o]:rowStarts[o+1]] {
			dc := colInv[c]
			switch {
			case dc < r:
				fwdCols[fn] = dc
				fn++
			case dc >= uSize:
				e.Set(r, dc-uSize)
			case dc == r:
				pivots++
				continue
			default:
				panic("raptorq: U is not lower triangular")
			}
			backCols[bn] = c
			bn++
		}
		if pivots != 1 {
			panic("raptorq: U row without its pivot")
		}
	}
	fwdStarts[uSize], backStarts[uSize] = fn, bn
	plan.fwdStarts, plan.fwdCols = fwdStarts, fwdCols[:fn]
	plan.backStarts, plan.backCols = backStarts, backCols[:bn]

	gStarts := arena.newU32Dirty(int(lower + 1))
	gCols := arena.newU32Dirty(int(gTotal))
	gn := uint32(0)
	for l := uint32(0); l < lower; l++ {
		o := rowPerm[uSize+l]
		gStarts[l] = gn
		for _, c := range upCols[rowStarts[o]:rowStarts[o+1]] {
			if dc := colInv[c]; dc < uSize {
				gCols[gn] = dc
				gn++
			} else {
				smallAUpper.Set(l, dc-uSize)
			}
		}
	}
	gStarts[lower] = gn
	plan.gStarts, plan.gCols = gStarts, gCols[:gn]

	return e
}
