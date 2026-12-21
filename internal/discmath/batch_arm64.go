//go:build arm64 && !purego

package discmath

// HasFastAddProducts reports whether the fused NEON kernel is used.
// Shorter symbols keep the per-row OctVecMulAdd implementation.
func HasFastAddProducts(t uint32) bool {
	return t >= 128
}
