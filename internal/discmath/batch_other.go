//go:build (!amd64 && !arm64) || purego

package discmath

// HasFastAddProducts is false on platforms without a fused kernel.
func HasFastAddProducts(t uint32) bool { return false }

func addProductsFast(src []byte, t, k, n, offset int, dst, coeff *[4][]byte) bool {
	return false
}
