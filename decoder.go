package raptorq

import (
	"errors"
	"fmt"
	"sync"
)

// Decoder methods must not be called concurrently.
type Decoder struct {
	symbolSz uint32
	dataSz   uint32
	k        uint32

	fastNum uint32
	slowNum uint32

	fastSeen    []bool
	fastSymbols []byte
	slowIndex   map[uint32]uint32
	slowIDs     []uint32
	slowSymbols []byte

	// lazily filled memoization of calcEncodingRow for ids < KPadded,
	// valid rows always have d >= 1 so the zero value means "not cached";
	// survives Reset since the params never change
	rowCache []encodingRow

	// Full last row when the output buffer ends mid-symbol. Holds the
	// received row, or serves as scratch when that row is missing.
	tailBuf []byte

	pm *raptorParams
}

func (d *Decoder) encRow(id uint32) encodingRow {
	if id < d.pm._KPadded {
		if d.rowCache == nil {
			d.rowCache = make([]encodingRow, d.pm._KPadded)
		}
		r := d.rowCache[id]
		if r.d == 0 {
			r = d.pm.calcEncodingRow(id)
			d.rowCache[id] = r
		}
		return r
	}
	return d.pm.calcEncodingRow(id)
}

// symbolBuf is a pooled []symbol. The pool holds pointers to it: putting the
// slice itself would allocate a copy of its header on every Put.
type symbolBuf struct {
	s []symbol
}

var symbolBufPool sync.Pool

// getSymbolBuf returns an empty buffer with room for capacity symbols
func getSymbolBuf(capacity int) *symbolBuf {
	buf, _ := symbolBufPool.Get().(*symbolBuf)
	if buf == nil {
		buf = &symbolBuf{}
	}
	if cap(buf.s) < capacity {
		buf.s = make([]symbol, 0, capacity)
	}
	return buf
}

// putSymbolBuf drops the payload references of the len(buf.s) used entries
// and returns the buffer to the pool
func putSymbolBuf(buf *symbolBuf) {
	const maxRetainedSymbols = 64 << 10
	if cap(buf.s) > maxRetainedSymbols {
		return
	}
	clear(buf.s)
	buf.s = buf.s[:0]
	symbolBufPool.Put(buf)
}

func (r *RaptorQ) CreateDecoder(dataSize uint32) (*Decoder, error) {
	return r.createDecoder(uint64(dataSize), nil)
}

// CreateDecoderInto creates a decoder for a block of len(dst) bytes.
// AddSymbol writes source symbols directly into dst. Call DecodeView to
// recover any missing symbols and read the completed block. The decoder
// never writes past len(dst), even for a partial final symbol.
//
// Keep dst exclusively for the decoder until it is discarded or a successful
// ResetInto binds a different buffer. Reset reuses the current destination.
func (r *RaptorQ) CreateDecoderInto(dst []byte) (*Decoder, error) {
	return r.createDecoder(uint64(len(dst)), dst)
}

func (r *RaptorQ) createDecoder(dataSize uint64, dst []byte) (*Decoder, error) {
	param, k, err := r.calcParams(dataSize)
	if err != nil {
		return nil, fmt.Errorf("failed to calc params: %w", err)
	}

	d := &Decoder{
		symbolSz: r.symbolSz,
		pm:       param,
		dataSz:   uint32(dataSize),
		k:        k,
		fastSeen: make([]bool, k),
	}
	if dst == nil {
		d.fastSymbols = make([]byte, k*r.symbolSz)
	} else {
		d.bindOutput(dst)
	}
	return d, nil
}

func (d *Decoder) bindOutput(dst []byte) {
	d.fastSymbols = dst[:len(dst):len(dst)]
	if d.dataSz < d.k*d.symbolSz && d.tailBuf == nil {
		d.tailBuf = make([]byte, d.symbolSz)
	}
}

func (d *Decoder) AddSymbol(id uint32, data []byte) (bool, error) {
	if len(data) != int(d.symbolSz) {
		return false, fmt.Errorf("incorrect symbol size %d, should be %d", len(data), d.symbolSz)
	}

	if id < d.k {
		if d.fastSeen[id] {
			return d.fastNum+d.slowNum >= d.k, nil
		}
		dst := d.fastSymbols[id*d.symbolSz:]
		if len(dst) < len(data) {
			// The solver needs the whole row, including any received padding.
			copy(d.tailBuf, data)
			data = d.tailBuf
		}
		copy(dst, data)
		d.fastSeen[id] = true
		d.fastNum++
	} else {
		if d.slowIndex != nil {
			if _, ok := d.slowIndex[id]; ok {
				return d.fastNum+d.slowNum >= d.k, nil
			}
		} else {
			for _, slowID := range d.slowIDs {
				if slowID == id {
					return d.fastNum+d.slowNum >= d.k, nil
				}
			}

			const slowMapThreshold = 16
			if len(d.slowIDs) >= slowMapThreshold {
				d.slowIndex = make(map[uint32]uint32, len(d.slowIDs)+1)
				for i, slowID := range d.slowIDs {
					d.slowIndex[slowID] = uint32(i)
				}
			}
		}

		if d.slowSymbols == nil {
			capSymbols := d.k - d.fastNum + 1
			// An early repair can arrive before most sources. Only use the
			// missing count as an estimate once three quarters have arrived.
			if d.fastNum*4 < d.k*3 {
				capSymbols = min(capSymbols, 64)
			}
			d.slowIDs = make([]uint32, 0, capSymbols)
			d.slowSymbols = make([]byte, 0, capSymbols*d.symbolSz)
		}
		d.slowSymbols = append(d.slowSymbols, data...)
		d.slowIDs = append(d.slowIDs, id)
		if d.slowIndex != nil {
			d.slowIndex[id] = uint32(len(d.slowIDs) - 1)
		}
		d.slowNum++
	}

	return d.fastNum+d.slowNum >= d.k, nil
}

func (d *Decoder) FastSymbolsNumRequired() uint32 {
	return d.k
}

func (d *Decoder) Decode() (bool, []byte, error) {
	if d.fastNum+d.slowNum < d.k {
		return false, nil, fmt.Errorf("not enough symbols to decode")
	}

	if d.fastNum == d.k {
		out := make([]byte, d.dataSz)
		copy(out, d.fastSymbols)
		return true, out, nil
	}

	out := make([]byte, len(d.fastSymbols))
	ok, err := d.decodeInto(out)
	if !ok || err != nil {
		return false, nil, err
	}
	return true, out[:d.dataSz], nil
}

// DecodeView returns the same data as Decode in a read-only view of the
// decoder's storage. The view is valid until the next call to AddSymbol,
// DecodeView, Reset or ResetInto. Use Decode or DecodeInto to keep the result
// independently of the decoder.
func (d *Decoder) DecodeView() (bool, []byte, error) {
	if d.fastNum+d.slowNum < d.k {
		return false, nil, fmt.Errorf("not enough symbols to decode")
	}

	if d.fastNum != d.k {
		// Recover into the gaps, truncating the last symbol if necessary.
		// Leave fastSeen unchanged so late source symbols are still accepted.
		ok, err := d.decodeInto(d.fastSymbols)
		if !ok || err != nil {
			return false, nil, err
		}
	}
	return true, d.fastSymbols[:d.dataSz:d.dataSz], nil
}

// DecodeInto decodes the data into dst, which must be at least the data size
// long, and avoids the output allocation Decode makes. It returns false
// without an error when more symbols are needed. dst is not touched beyond
// the data size.
func (d *Decoder) DecodeInto(dst []byte) (bool, error) {
	if uint64(len(dst)) < uint64(d.dataSz) {
		return false, fmt.Errorf("dst size %d is less than data size %d", len(dst), d.dataSz)
	}
	dst = dst[:d.dataSz]

	if d.fastNum+d.slowNum < d.k {
		return false, fmt.Errorf("not enough symbols to decode")
	}

	if d.fastNum == d.k {
		copy(dst, d.fastSymbols[:d.dataSz])
		return true, nil
	}

	return d.decodeInto(dst)
}

// decodeInto recovers the data into out, which is d.dataSz to K*symbolSz long,
// a possibly truncated last symbol is handled through a temporary buffer.
func (d *Decoder) decodeInto(out []byte) (bool, error) {
	if d.decodeMissing(out) {
		return true, nil
	}
	return d.decodeGeneral(out)
}

func (d *Decoder) decodeGeneral(out []byte) (bool, error) {
	// Build system for Solve from known symbols (no payload copy),
	// plus the K..K'-1 padding symbols.
	sz := d.fastNum + d.slowNum + d.pm._KPadded - d.k
	buf := getSymbolBuf(int(sz))
	defer putSymbolBuf(buf)
	toRelax := buf.s

	// add known symbols
	for i := uint32(0); i < d.k; i++ {
		if d.fastSeen[i] {
			toRelax = append(toRelax, symbol{ID: i, Data: d.fastSymbol(i)})
		}
	}

	for i, slowID := range d.slowIDs {
		k := slowID
		if k >= d.k {
			// add offset for additional symbols
			k = k + d.pm._KPadded - d.k
		}
		toRelax = append(toRelax, symbol{ID: k, Data: d.slowSymbol(i)})
	}

	// The padding symbols K..K'-1 are known zeros and always belong to the
	// system: extra received symbols must add equations, not replace these,
	// otherwise the reception overhead doesn't lower the failure probability.
	if d.k < d.pm._KPadded {
		zero := zeroSymbol(d.symbolSz)
		for i := d.k; i < d.pm._KPadded; i++ {
			toRelax = append(toRelax, symbol{
				ID:   i,
				Data: zero,
			})
		}
	}

	// the pooled buffer is handed back with its used length
	buf.s = toRelax

	// we have not all fast symbols, try to recover them from slow
	relaxed, arena, err := d.pm.solve(toRelax, false, d.encRow)
	if err != nil {
		if errors.Is(err, errNotEnoughSymbols) {
			return false, nil
		}
		return false, fmt.Errorf("failed to relax known symbols, err: %w", err)
	}
	defer arena.release()

	inPlace := len(out) > 0 && &out[0] == &d.fastSymbols[0]
	for i := uint32(0); i < d.k; {
		if d.fastSeen[i] {
			if inPlace {
				i++
				continue
			}
			// coalesce a run of consecutive fast symbols into one copy,
			// fastSymbols has the same layout as out
			start := i
			for i < d.k && d.fastSeen[i] {
				i++
			}
			off := start * d.symbolSz
			end := i * d.symbolSz
			if end > uint32(len(out)) {
				end = uint32(len(out))
			}
			copy(out[off:end], d.fastSymbols[off:end])
			continue
		}

		off := i * d.symbolSz
		end := off + d.symbolSz
		if end > uint32(len(out)) {
			end = uint32(len(out))
		}
		dst := out[off:end]

		row := d.encRow(i)
		if uint32(len(dst)) == d.symbolSz {
			row.encodeGen(dst, relaxed, d.pm)
		} else {
			if d.tailBuf == nil {
				d.tailBuf = make([]byte, d.symbolSz)
			}
			row.encodeGen(d.tailBuf, relaxed, d.pm)
			copy(dst, d.tailBuf)
		}
		i++
	}

	return true, nil
}

// Reset returns the decoder to its initial empty state so it can be reused
// for another block of the same data size, keeping the allocated buffers
// and the destination supplied to CreateDecoderInto or ResetInto.
func (d *Decoder) Reset() {
	clear(d.fastSeen)
	d.fastNum = 0
	d.slowNum = 0
	clear(d.slowIndex)
	d.slowIDs = d.slowIDs[:0]
	d.slowSymbols = d.slowSymbols[:0]
}

// ResetInto starts collecting the next block in dst under the same ownership
// rules as CreateDecoderInto. Its length must equal the original data size.
// A length mismatch leaves the current block and destination unchanged.
func (d *Decoder) ResetInto(dst []byte) error {
	if uint64(len(dst)) != uint64(d.dataSz) {
		return fmt.Errorf("dst size %d differs from block size %d", len(dst), d.dataSz)
	}
	d.Reset()
	d.bindOutput(dst)
	return nil
}

func (d *Decoder) fastSymbol(id uint32) []byte {
	offset := id * d.symbolSz
	end := offset + d.symbolSz
	if end > uint32(len(d.fastSymbols)) {
		return d.tailBuf
	}
	return d.fastSymbols[offset:end]
}

// slowSymbol returns the payload of the i-th stored repair symbol. The offset
// is computed as an int: the repair symbols are not bounded by the block size.
func (d *Decoder) slowSymbol(i int) []byte {
	offset := i * int(d.symbolSz)
	return d.slowSymbols[offset : offset+int(d.symbolSz)]
}
