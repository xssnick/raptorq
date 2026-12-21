//go:build !amd64 || purego

package raptorq

import "github.com/xssnick/raptorq/internal/discmath"

// Use hdpcStream on platforms without the tiled AVX2 implementation.
func hdpcPayload(u *discmath.MatrixGF256, acc []byte, plan *solvePlan, upper *discmath.MatrixGF256) bool {
	return false
}
