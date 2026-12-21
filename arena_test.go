package raptorq

import (
	"testing"
	"unsafe"
)

// newSymbolBytes aligns relative to the start of an arena chunk, which only
// gives aligned addresses while the allocator aligns the chunks themselves.
// A failure here costs speed, not correctness.
func Test_ArenaSymbolRowsAligned(t *testing.T) {
	addr := func(b []byte) uintptr {
		return uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	}

	for _, initial := range []int{1, 4096, 5000, 40000, 1 << 20} {
		arena := newMatrixArena(initial)
		used := 0
		// odd sizes in between push the cursor off the boundary, the total
		// spills over several chunks
		for i, size := range []int{768, 1400, 1, 63, 64, 65, 4096, 20000, 100000, 7, 300000, 1 << 20, 33} {
			arena.newBytes(1 + i*13)
			b := arena.newSymbolBytes(size)
			if len(b) != size {
				t.Fatalf("initial %d: asked for %d bytes, got %d", initial, size, len(b))
			}
			if a := addr(b); a%symbolRowsAlign != 0 {
				t.Fatalf("initial %d: block %d of %d bytes is at %#x, not aligned to %d", initial, i, size, a, symbolRowsAlign)
			}
			// the block must be usable up to its end and must not overlap the next one
			for j := range b {
				b[j] = byte(i + 1)
			}
			used++
		}

		m := arena.newSymbolRows(37, 1400)
		if a := addr(m.Data); a%symbolRowsAlign != 0 || len(m.Data) != 37*1400 {
			t.Fatalf("initial %d: matrix of %d bytes at %#x", initial, len(m.Data), a)
		}
		arena.release()
	}
}

// consecutive blocks of the arena never overlap, padded or not
func Test_ArenaSymbolBytesDisjoint(t *testing.T) {
	arena := newMatrixArena(4096)
	defer arena.release()

	var blocks [][]byte
	for i := 0; i < 200; i++ {
		var b []byte
		if i%3 == 0 {
			b = arena.newBytes(1 + i*7%300)
		} else {
			b = arena.newSymbolBytes(1 + i*11%900)
		}
		for j := range b {
			b[j] = byte(i)
		}
		blocks = append(blocks, b)
	}
	for i, b := range blocks {
		for j, v := range b {
			if v != byte(i) {
				t.Fatalf("block %d was overwritten at %d", i, j)
			}
		}
	}
}
