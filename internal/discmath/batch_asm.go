//go:build (amd64 || arm64) && !purego

package discmath

//go:noescape
func addProductsAsm(src *byte, t, k, n int, d0, d1, d2, d3, c0, c1, c2, c3 *byte)

func addProductsFast(src []byte, t, k, n, offset int, dst, coeff *[4][]byte) bool {
	if !HasFastAddProducts(uint32(t)) {
		return false
	}

	// Return to Go between MiB-sized groups so a large source block
	// does not prevent preemption. Always process at least one whole row.
	const maxBytes = 1 << 20
	rows := k
	if k*t > maxBytes {
		rows = max(1, maxBytes/t)
	}
	var d, c [4]*byte
	for i := 0; i < n; i++ {
		d[i] = &dst[i][0]
	}
	for k > 0 {
		for i := 0; i < n; i++ {
			c[i] = &coeff[i][offset]
		}
		count := min(k, rows)
		addProductsAsm(&src[0], t, count, n, d[0], d[1], d[2], d[3], c[0], c[1], c[2], c[3])
		src = src[count*t:]
		offset += count
		k -= count
	}
	return true
}
