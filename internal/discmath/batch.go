package discmath

// AddProducts adds the same k consecutive t-byte source rows to n independent
// destinations (1 <= n <= 4). For each i < n and j < k, it performs
//
//	dst[i] ^= coeff[i][offset+j] * src[j*t:(j+1)*t]
//
// over GF(256). The t-byte destinations must be disjoint from one another
// and from the inputs. The offset applies only to the coefficient rows.
func AddProducts(src []byte, t, k, n, offset int, dst, coeff *[4][]byte) {
	if t < 0 || k < 0 || n < 1 || n > 4 || offset < 0 {
		panic("discmath: invalid dimensions in AddProducts")
	}
	if k == 0 {
		return
	}
	if t > 0 && k > len(src)/t {
		panic("discmath: short source in AddProducts")
	}
	for i := 0; i < n; i++ {
		if len(dst[i]) != t || k > len(coeff[i])-offset {
			panic("discmath: invalid destination or coefficient row in AddProducts")
		}
	}
	if t == 0 || addProductsFast(src, t, k, n, offset, dst, coeff) {
		return
	}
	for j := 0; j < k; j++ {
		row := src[j*t : (j+1)*t]
		for i := 0; i < n; i++ {
			OctVecMulAdd(dst[i], row, coeff[i][offset+j])
		}
	}
}
