package discmath

import "encoding/binary"

// FactorBinaryPrefix takes the first b.rows equations from b, padded with
// zeros to a multiple of 64 columns. It consumes b and writes the partially
// factored equations to a. The remaining rows of a need not be set yet.
//
// As in LUFactor, perm and scale have lengths a.Rows and a.Cols. The return
// value counts consecutive binary pivots. If a column has no binary pivot,
// CompleteFactor can continue from that column after the other rows arrive.
func FactorBinaryPrefix(b *PlainMatrixGF2, a *MatrixGF256, perm []uint32, scale []byte) uint32 {
	if b.cols < a.Cols || b.cols%64 != 0 || b.rows > a.Rows {
		panic("discmath: incompatible packed LU dimensions")
	}
	for i := range perm[:a.Rows] {
		perm[i] = uint32(i)
	}
	if a.Cols == 0 {
		return 0
	}

	var k uint32
	for ; k < min(b.rows, a.Cols); k++ {
		j := k
		for j < b.rows && b.Get(j, k) == 0 {
			j++
		}
		if j == b.rows {
			break
		}
		if j != k {
			perm[j], perm[k] = perm[k], perm[j]
			x, y := b.GetRow(k), b.GetRow(j)
			for i := range x {
				x[i], y[i] = y[i], x[i]
			}
		}
		scale[k] = 1
		b.eliminateBinaryColumn(k)
	}

	// Restore LUFactor's virtual row order when expanding the packed
	// rows. The view keeps the padded stride but omits the padding bits.
	view := *b
	view.cols = a.Cols
	for i := uint32(0); i < b.rows; i++ {
		view.RowToGF256(i, a.GetRow(perm[i]))
	}
	return k
}

// Preserve L up to and including column k. A mask derived from each
// target's bit k selects either the pivot tail or zero. The common one-
// and two-word tails avoid a separate loop over words for every row.
func (b *PlainMatrixGF2) eliminateBinaryColumn(k uint32) {
	bit := k & 63
	stride := int(b.rowSize)
	offset := int(k/64) * 8
	start := int(k)*stride + offset
	pivot := b.GetRow(k)[offset:]
	lo := binary.LittleEndian.Uint64(pivot) & (^uint64(0) << (bit + 1))
	switch len(pivot) {
	case 8:
		for i := start + stride; i+8 <= len(b.data); i += stride {
			d := b.data[i : i+8]
			x := binary.LittleEndian.Uint64(d)
			mask := -((x >> bit) & 1)
			binary.LittleEndian.PutUint64(d, x^(lo&mask))
		}
	case 16:
		hi := binary.LittleEndian.Uint64(pivot[8:])
		for i := start + stride; i+16 <= len(b.data); i += stride {
			d := b.data[i : i+16]
			x := binary.LittleEndian.Uint64(d)
			y := binary.LittleEndian.Uint64(d[8:])
			mask := -((x >> bit) & 1)
			binary.LittleEndian.PutUint64(d, x^(lo&mask))
			binary.LittleEndian.PutUint64(d[8:], y^(hi&mask))
		}
	default:
		for i := start + stride; i+len(pivot) <= len(b.data); i += stride {
			d := b.data[i : i+len(pivot)]
			x := binary.LittleEndian.Uint64(d)
			mask := -((x >> bit) & 1)
			binary.LittleEndian.PutUint64(d, x^(lo&mask))
			for j := 8; j < len(pivot); j += 8 {
				v := binary.LittleEndian.Uint64(d[j:])
				binary.LittleEndian.PutUint64(d[j:], v^(binary.LittleEndian.Uint64(pivot[j:])&mask))
			}
		}
	}
}

// CompleteFactor applies the packed pivots to the appended GF(256) rows
// before the ordinary factorization takes over at the first missing pivot.
// firstDense is the number of rows in b passed to FactorBinaryPrefix,
// and prefix is the number of pivots it returned.
func CompleteFactor(a *MatrixGF256, perm []uint32, scale []byte, firstDense, prefix uint32) error {
	for i := firstDense; i < a.Rows; i++ {
		row := a.GetRow(i)
		for k := uint32(0); k < prefix; k++ {
			if x := row[k]; x != 0 {
				OctVecMulAdd(row[k+1:], a.GetRow(perm[k])[k+1:], x)
			}
		}
	}
	return luFactorFrom(a, perm, scale, prefix)
}
