package raptorq

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/xssnick/raptorq/internal/discmath"
)

// An Encoder generates source and repair symbols on demand. The symbol
// generation methods may run concurrently with separate output buffers.
// Reset and ResetView require exclusive access. Do not copy an Encoder
// after first use.
type Encoder struct {
	symbolSz uint32
	k        uint32
	symbols  []symbol
	data     []byte
	borrowed bool
	tail     []byte // only the partial last symbol of a borrowed block
	params   *raptorParams

	// Source symbols bypass all repair state. Once complete, relaxed can
	// be read concurrently without taking mu until the next Reset.
	mu             sync.Mutex
	ready          atomic.Uint32
	relaxed        *discmath.MatrixGF256
	previous, high uint32 // repair prefix lengths, capped one past the projection limit

	// Direct products for a short prefix, then a projected solution in
	// relaxed. Both paths reuse storage across blocks.
	direct    []byte
	valid     uint16
	projected *solvePlan
	scratch   []uint32
}

// CreateEncoder copies data. The encoder defers solving the source system
// until the first repair request.
func (r *RaptorQ) CreateEncoder(data []byte) (*Encoder, error) {
	param, k, err := r.calcParams(uint64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("failed to calc params: %w", err)
	}

	symbols, storage := splitToSymbols(param._KPadded, r.symbolSz, data)

	return &Encoder{
		symbolSz: r.symbolSz,
		k:        k,
		symbols:  symbols,
		data:     storage,
		params:   param,
	}, nil
}

// CreateEncoderView borrows data instead of copying the block. Keep data
// unchanged until the encoder is discarded or successfully reset, and until
// all source views have been read. Only an incomplete last symbol is copied
// to a zero-padded buffer.
func (r *RaptorQ) CreateEncoderView(data []byte) (*Encoder, error) {
	p, k, err := r.calcParams(uint64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("failed to calc params: %w", err)
	}
	e := &Encoder{symbolSz: r.symbolSz, k: k, params: p}
	e.borrow(data)
	return e, nil
}

func (e *Encoder) borrow(data []byte) {
	e.borrowed = true
	e.data = data[:len(data):len(data)]
	if n := len(data) % int(e.symbolSz); n != 0 {
		if e.tail == nil {
			e.tail = make([]byte, e.symbolSz)
		}
		copy(e.tail, data[len(data)-n:])
		clear(e.tail[n:])
	}
}

// ResetView borrows a block of the same length under the lifetime rules of
// CreateEncoderView. A length mismatch leaves the current block intact.
// Reset and ResetView can be used interchangeably on the same encoder.
func (e *Encoder) ResetView(data []byte) error {
	if len(data) != len(e.data) {
		return fmt.Errorf("data size %d differs from original size %d", len(data), len(e.data))
	}
	// Drop all references to the preceding block, retaining the row storage.
	clear(e.symbols)
	e.symbols = e.symbols[:0]
	e.borrow(data)
	e.resetRepairs()
	return nil
}

// Reset copies a new block into the encoder and reuses its buffers. The block
// must have the same byte length as the original. On error the encoder is
// unchanged. Reset must not run concurrently with any use of the encoder or
// of source symbols previously returned by GenSymbol.
func (e *Encoder) Reset(data []byte) error {
	if len(data) != len(e.data) {
		return fmt.Errorf("data size %d differs from original size %d", len(data), len(e.data))
	}

	if e.borrowed {
		// Never reuse caller-owned memory as an output buffer.
		e.symbols, e.data = splitToSymbols(e.params._KPadded, e.symbolSz, data)
		e.borrowed = false
		e.tail = nil
	} else {
		copy(e.data, data)
		// Restore both the tail of the last source symbol and the K..K'-1 rows.
		clear(e.data[len(e.data):cap(e.data)])
	}
	e.resetRepairs()
	return nil
}

func (e *Encoder) resetRepairs() {
	e.previous = e.high
	if e.ready.Load() == fullLong {
		e.previous = e.projectionLimit() + 1
	}
	e.high = 0
	e.valid = 0
	e.projected = nil
	e.ready.Store(0)
}

// source reads only state fixed for the lifetime of this block. For a
// borrowed block, the repair path may be initializing symbols concurrently.
func (e *Encoder) source(id uint32) []byte {
	if !e.borrowed {
		return e.symbols[id].Data
	}
	start, end := id*e.symbolSz, (id+1)*e.symbolSz
	if end > uint32(len(e.data)) {
		return e.tail
	}
	return e.data[start:end:end]
}

// Only repairs need a fully padded table of input rows. Called with mu held.
func (e *Encoder) bindSources() {
	if len(e.symbols) != 0 {
		return
	}
	if cap(e.symbols) < int(e.params._KPadded) {
		e.symbols = make([]symbol, e.params._KPadded)
	}
	e.symbols = e.symbols[:e.params._KPadded]
	for i := uint32(0); i < e.k; i++ {
		e.symbols[i] = symbol{ID: i, Data: e.source(i)}
	}
	if e.k < e.params._KPadded {
		zero := zeroSymbol(e.symbolSz)
		for i := e.k; i < e.params._KPadded; i++ {
			e.symbols[i] = symbol{ID: i, Data: zero}
		}
	}
}

// GenSymbol returns the symbol with the given id. Source symbols (id below
// BaseSymbolsNum) are read-only views valid until the next successful Reset or ResetView.
// Repair symbols have their own storage and remain valid across resets.
func (e *Encoder) GenSymbol(id uint32) []byte {
	if id < e.k {
		return e.source(id)
	}

	dst := make([]byte, e.symbolSz)
	if err := e.repairInto(dst, id-e.k, e.previous); err != nil {
		// The source system is invertible for every supported K'.
		panic(err)
	}
	return dst
}

// GenSymbolInto writes the symbol id into dst, which must be at least the
// symbol size long, and avoids the allocation GenSymbol makes for every
// repair symbol. dst is not touched beyond the symbol size.
func (e *Encoder) GenSymbolInto(dst []byte, id uint32) error {
	if len(dst) < int(e.symbolSz) {
		return fmt.Errorf("dst size %d is less than symbol size %d", len(dst), e.symbolSz)
	}
	dst = dst[:e.symbolSz]

	if id < e.k {
		copy(dst, e.source(id))
		return nil
	}

	return e.repairInto(dst, id-e.k, e.previous)
}

// GenRepairSymbolsInto writes consecutive repair symbols starting at
// BaseSymbolsNum() to dst. The length must be a multiple of the symbol
// size. An empty destination is a no-op. Each call starts at the first
// repair ID and leaves other symbol requests independent of the batch.
func (e *Encoder) GenRepairSymbolsInto(dst []byte) error {
	t := int(e.symbolSz)
	if len(dst)%t != 0 {
		return fmt.Errorf("dst size %d is not a multiple of symbol size %d", len(dst), t)
	}
	n := len(dst) / t
	if uint64(n)+uint64(e.params._KPadded) > 1<<32 {
		return fmt.Errorf("too many repair symbols: %d", n)
	}
	for i := 0; i < n; i++ {
		if err := e.repairInto(dst[i*t:(i+1)*t], uint32(i), uint32(n)); err != nil {
			return err
		}
	}
	return nil
}

func (e *Encoder) BaseSymbolsNum() uint32 {
	return e.k
}
