package raptorq

type inactivateDecoder struct {
	cols         uint32
	rows         uint32
	wasRow       []bool
	wasCol       []bool
	colCnt       []uint32
	rowCnt       []uint32
	rowXor       []uint32
	rowCntOffset []uint32
	sortedRows   []uint32
	rowPos       []uint32

	rowStarts []uint32
	rowEnds   []uint32
	rowCols   []uint32
	colStarts []uint32
	colRows   []uint32

	pRows        []uint32
	pCols        []uint32
	inactiveCols []uint32
}

func inactivateDecode(arena *matrixArena, lRows, lCols, pi uint32, up *upperCSR, p *raptorParams) (side uint32, pRows, pCols []uint32) {
	cols := lCols - pi
	rows := lRows

	dec := inactivateDecoder{
		cols:   cols,
		rows:   rows,
		wasRow: arena.newBool(int(rows)),
		wasCol: arena.newBool(int(cols)),
		colCnt: up.colCnt,
		rowCnt: arena.newU32Dirty(int(rows)),
		rowXor: up.rowXor,
		// append targets, written before any read
		pRows:        arena.newU32Dirty(int(rows + pi))[:0],
		pCols:        arena.newU32Dirty(int(cols + pi))[:0],
		inactiveCols: arena.newU32Dirty(int(cols))[:0],

		rowStarts: up.rowStarts,
		rowEnds:   up.ltEnds,
		rowCols:   up.cols,
	}

	dec.indexColumns(arena, p)

	dec.sort(arena)
	dec.loop(arena)

	for row := uint32(0); row < dec.rows; row++ {
		if !dec.wasRow[row] {
			dec.pRows = append(dec.pRows, row)
		}
	}

	side = uint32(len(dec.pCols))
	for i, j := 0, len(dec.inactiveCols)-1; i < j; i, j = i+1, j-1 { // reverse array
		dec.inactiveCols[i], dec.inactiveCols[j] = dec.inactiveCols[j], dec.inactiveCols[i]
	}

	dec.pCols = append(dec.pCols, dec.inactiveCols...)

	n := len(dec.pCols)
	dec.pCols = dec.pCols[:n+int(pi)]
	for i := uint32(0); i < pi; i++ {
		dec.pCols[n+int(i)] = dec.cols + i
	}

	return side, dec.pRows, dec.pCols
}

// indexColumns builds the column index of the cells left of the PI columns.
// The rows of a column are listed as the cell-by-cell construction would
// give them: first its LDPC rows (computed here, column i of LDPC1 has rows
// b, b+a, b+2a mod S, an ident column its one row), then the encoding rows
// in ascending order.
func (dec *inactivateDecoder) indexColumns(arena *matrixArena, p *raptorParams) {
	S, B := p._S, p._B
	rowStarts, rowEnds, rowCnt, colCnt := dec.rowStarts, dec.rowEnds, dec.rowCnt, dec.colCnt

	nonZero := uint32(0)
	for r := range rowCnt {
		c := rowEnds[r] - rowStarts[r]
		rowCnt[r] = c
		nonZero += c
	}

	dec.colStarts = arena.newU32Dirty(int(dec.cols + 1))
	dec.colRows = arena.newU32Dirty(int(nonZero))
	cursor := arena.newU32Dirty(int(dec.cols))
	colStarts, colRows := dec.colStarts, dec.colRows

	offset := uint32(0)
	aMod := uint32(1) % S
	for c, a, b0 := uint32(0), uint32(1), uint32(0); c < B; c++ {
		colStarts[c] = offset
		pos := offset
		colRows[pos] = b0
		pos++

		b1 := b0 + aMod
		if b1 >= S {
			b1 -= S
		}
		if b1 != b0 {
			colRows[pos] = b1
			pos++
		}

		b2 := b1 + aMod
		if b2 >= S {
			b2 -= S
		}
		if b2 != b0 && b2 != b1 {
			colRows[pos] = b2
			pos++
		}

		cursor[c] = pos
		cnt := colCnt[c] + pos - offset
		colCnt[c] = cnt
		offset += cnt

		b0++
		if b0 == S {
			b0 = 0
			a++
			aMod = a % S
		}
	}
	for c := B; c < dec.cols; c++ {
		colStarts[c] = offset
		colRows[offset] = c - B
		cursor[c] = offset + 1
		cnt := colCnt[c] + 1
		colCnt[c] = cnt
		offset += cnt
	}
	colStarts[dec.cols] = offset

	rowCols := dec.rowCols
	for row := S; row < dec.rows; row++ {
		for _, c := range rowCols[rowStarts[row]:rowEnds[row]] {
			pos := cursor[c]
			colRows[pos] = row
			cursor[c] = pos + 1
		}
	}
}

func (dec *inactivateDecoder) rowColumns(row uint32) []uint32 {
	return dec.rowCols[dec.rowStarts[row]:dec.rowEnds[row]]
}

func (dec *inactivateDecoder) columnRows(col uint32) []uint32 {
	return dec.colRows[dec.colStarts[col]:dec.colStarts[col+1]]
}

func (dec *inactivateDecoder) sort(arena *matrixArena) {
	// the counting-sort histogram only needs maxCnt+2 buckets, row degrees
	// are far below cols; rowCntOffset entries above maxCnt are never read
	// since row counts only decrease
	rowCnt := dec.rowCnt
	maxCnt := uint32(0)
	for _, c := range rowCnt {
		if c > maxCnt {
			maxCnt = c
		}
	}

	offset := arena.newU32(int(maxCnt) + 2)
	for _, c := range rowCnt {
		offset[c+1]++
	}
	for i := uint32(1); i <= maxCnt+1; i++ {
		offset[i] += offset[i-1]
	}
	dec.rowCntOffset = arena.newU32Dirty(int(dec.rows))
	copy(dec.rowCntOffset, offset)

	// placement fully writes both arrays: bucket cursors tile [0, rows)
	dec.sortedRows = arena.newU32Dirty(int(dec.rows))
	dec.rowPos = arena.newU32Dirty(int(dec.rows))
	for i := uint32(0); i < dec.rows; i++ {
		pos := offset[rowCnt[i]]
		offset[rowCnt[i]]++

		dec.sortedRows[pos] = i
		dec.rowPos[i] = pos
	}
}

func (dec *inactivateDecoder) loop(arena *matrixArena) {
	rowCntOffset, sortedRows, rowCnt := dec.rowCntOffset, dec.sortedRows, dec.rowCnt
	wasCol, wasRow := dec.wasCol, dec.wasRow

	for rowCntOffset[1] != dec.rows {
		row := sortedRows[rowCntOffset[1]]
		col := dec.chooseCol(row)

		cnt := rowCnt[row]
		dec.pCols = append(dec.pCols, col)
		dec.pRows = append(dec.pRows, row)

		if cnt == 1 {
			dec.inactivate(col)
		} else {
			for _, x := range dec.rowColumns(row) {
				if wasCol[x] {
					continue
				}
				if x != col {
					dec.inactiveCols = append(dec.inactiveCols, x)
				}
				dec.inactivate(x)
			}
		}
		wasRow[row] = true
	}
}

func (dec *inactivateDecoder) chooseCol(row uint32) uint32 {
	cnt := dec.rowCnt[row]
	if cnt == 1 {
		return dec.rowXor[row]
	}

	bestCol := uint32(0xFFFFFFFF)
	bestCnt := uint32(0)
	wasCol, colCnt := dec.wasCol, dec.colCnt
	for _, col := range dec.rowColumns(row) {
		if wasCol[col] {
			continue
		}
		c := colCnt[col]
		if bestCol == 0xFFFFFFFF || c < bestCnt {
			bestCol, bestCnt = col, c
		}
	}
	return bestCol
}

func (dec *inactivateDecoder) inactivate(col uint32) {
	dec.wasCol[col] = true

	wasRow, rowPos, rowCnt := dec.wasRow, dec.rowPos, dec.rowCnt
	rowCntOffset, sortedRows, rowXor := dec.rowCntOffset, dec.sortedRows, dec.rowXor
	for _, row := range dec.columnRows(col) {
		if wasRow[row] {
			continue
		}

		// sortedRows[rowPos[row]] == row (inverse permutation invariant),
		// so the swap needs a single load of the other slot
		pos := rowPos[row]
		cnt := rowCnt[row]
		offset := rowCntOffset[cnt]
		other := sortedRows[offset]
		sortedRows[offset] = row
		sortedRows[pos] = other
		rowPos[other] = pos
		rowPos[row] = offset
		rowCntOffset[cnt] = offset + 1
		rowCnt[row] = cnt - 1
		rowXor[row] ^= col
	}
}
