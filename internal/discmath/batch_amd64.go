//go:build amd64 && !purego

package discmath

// HasFastAddProducts reports whether AddProducts can share the input loads
// and nibble extraction across several destinations of this size.
func HasFastAddProducts(t uint32) bool {
	return hasAVX2 && (t >= 128 || t > 0 && t%32 == 0)
}
