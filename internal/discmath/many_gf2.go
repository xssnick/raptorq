package discmath

import "encoding/binary"

// RowAddMany XORs the indexed rows of src into row of m. The destination
// may have extra zero padding. The matrices may be the same provided the
// destination row is not one of the sources.
func (m *PlainMatrixGF2) RowAddMany(row uint32, src *PlainMatrixGF2, idx []uint32) {
	if len(idx) == 0 || src.cols == 0 {
		return
	}
	if src.cols > m.cols || row >= m.rows {
		panic("discmath: invalid destination for GF(2) row addition")
	}
	n := int(src.rowSize)
	dst := m.GetRow(row)[:n]
	if n >= 8 && n <= 16 {
		// The words may overlap. Each XOR sees the original destination,
		// so both stores agree on the overlapping bytes.
		lo := binary.LittleEndian.Uint64(dst)
		hi := binary.LittleEndian.Uint64(dst[n-8:])
		for _, j := range idx {
			if j >= src.rows {
				panic("discmath: GF(2) row index out of range")
			}
			off := int(j) * n
			v := src.data[off : off+n]
			lo ^= binary.LittleEndian.Uint64(v)
			hi ^= binary.LittleEndian.Uint64(v[n-8:])
		}
		binary.LittleEndian.PutUint64(dst, lo)
		binary.LittleEndian.PutUint64(dst[n-8:], hi)
		return
	}
	s := MatrixGF256{Rows: src.rows, Cols: src.rowSize, Data: src.data}
	OctVecAddRows(dst, &s, idx)
}
