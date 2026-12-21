package raptorq

import _ "embed"

// The first shortRepairPrefix rows of the systematic generator depend
// only on K'. Both direct paths treat the slices as read-only.
//
//go:generate go test -run ^TestPrecomputedRows$ -count=1 -args -update-repair-rows

//go:embed internal/coefficients/10.bin
var rows10 []byte

//go:embed internal/coefficients/179.bin
var rows179 []byte

//go:embed internal/coefficients/347.bin
var rows347 []byte

//go:embed internal/coefficients/685.bin
var rows685 []byte

//go:embed internal/coefficients/1389.bin
var rows1389 []byte

//go:embed internal/coefficients/2640.bin
var rows2640 []byte

func precomputedRows(kPadded uint32) []byte {
	switch kPadded {
	case 10:
		return rows10
	case 179:
		return rows179
	case 347:
		return rows347
	case 685:
		return rows685
	case 1389:
		return rows1389
	case 2640:
		return rows2640
	default:
		return nil
	}
}
