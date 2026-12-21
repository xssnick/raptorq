package raptorq

import (
	"sync"

	"github.com/xssnick/raptorq/internal/discmath"
)

// solvePlan is everything solve derives from the symbol ids alone: the
// inactivation order, the row lists of the sparse substitutions and the
// factored dense system. It depends neither on the symbol payloads nor on
// their size, so one plan serves every block with the same ids.
//
// Rows and columns are those of the upper part of A (the LDPC rows and the
// symbols) after the inactivation decoder permuted them:
//
//	| U     | E               |   uSize rows
//	| gLeft | upper of smallA |   lower rows
//
// U is unit lower-triangular. The dense system smallA covers the nonU
// columns right of U. Its last H rows are HDPC constraints unless the
// binary rows already have full column rank and suffice on their own.
type solvePlan struct {
	uSize uint32
	lower uint32
	nonU  uint32

	rowPerm []uint32 // permuted upper row -> upper row: S LDPC rows, then the symbols
	colPerm []uint32 // permuted column -> column
	colInv  []uint32 // column -> permuted column

	// U row r without its diagonal, as permuted columns (all < r)
	fwdStarts []uint32
	fwdCols   []uint32
	// gLeft row l, as permuted columns
	gStarts []uint32
	gCols   []uint32
	// the upper matrix row behind U row r without its pivot, as columns
	backStarts []uint32
	backCols   []uint32

	// Projected repair rows for the first projectionCount(K') repair IDs.
	// Used by both the encoder and the reduced decoder.
	repairStarts []uint32
	repairCols   []uint32
	repairMasks  []byte

	// The (a, b) rows of every MT column but the last, see hdpcStream.
	// Empty when the binary equations alone determined the result.
	hdpcAB []uint32

	// smallA after discmath.LUFactor
	lu      discmath.MatrixGF256
	luPerm  []uint32
	luScale []byte

	// Cached source plans can also hold the row operations of LUSolve.
	// repairCoefficients still uses the factorization itself.
	program luProgram
}

func (plan *solvePlan) fwdRow(r uint32) []uint32 {
	return plan.fwdCols[plan.fwdStarts[r]:plan.fwdStarts[r+1]]
}

func (plan *solvePlan) gRow(l uint32) []uint32 {
	return plan.gCols[plan.gStarts[l]:plan.gStarts[l+1]]
}

func (plan *solvePlan) backRow(r uint32) []uint32 {
	return plan.backCols[plan.backStarts[r]:plan.backStarts[r+1]]
}

// words is the total length of the uint32 slices before LU specialization.
func (plan *solvePlan) words() int {
	return len(plan.rowPerm) + len(plan.colPerm) + len(plan.colInv) +
		len(plan.fwdStarts) + len(plan.fwdCols) + len(plan.gStarts) + len(plan.gCols) +
		len(plan.backStarts) + len(plan.backCols) + len(plan.hdpcAB) + len(plan.luPerm) +
		len(plan.repairStarts) + len(plan.repairCols)
}

// memSize is the size of the memory behind the slices of the plan, in bytes
func (plan *solvePlan) memSize() int {
	return 4*plan.words() + len(plan.lu.Data) + len(plan.luScale) + len(plan.repairMasks) + plan.program.memSize()
}

// persist copies a source plan out of its arena. Build the optional LU
// program directly in the unused ends of the same two backing arrays.
func (plan *solvePlan) persist(programBudget int) *solvePlan {
	programWords, programBytes := plan.luProgramSize(programBudget)
	u32 := make([]uint32, 0, plan.words()+programWords)
	keep := func(s []uint32) []uint32 {
		n := len(u32)
		u32 = append(u32, s...)
		return u32[n:len(u32):len(u32)]
	}

	data := make([]byte, 0, len(plan.lu.Data)+len(plan.luScale)+len(plan.repairMasks)+programBytes)
	keepBytes := func(s []byte) []byte {
		n := len(data)
		data = append(data, s...)
		return data[n:len(data):len(data)]
	}

	owned := &solvePlan{
		uSize: plan.uSize,
		lower: plan.lower,
		nonU:  plan.nonU,

		rowPerm: keep(plan.rowPerm),
		colPerm: keep(plan.colPerm),
		colInv:  keep(plan.colInv),

		fwdStarts:  keep(plan.fwdStarts),
		fwdCols:    keep(plan.fwdCols),
		gStarts:    keep(plan.gStarts),
		gCols:      keep(plan.gCols),
		backStarts: keep(plan.backStarts),
		backCols:   keep(plan.backCols),

		repairStarts: keep(plan.repairStarts),
		repairCols:   keep(plan.repairCols),
		repairMasks:  keepBytes(plan.repairMasks),

		hdpcAB: keep(plan.hdpcAB),

		lu: discmath.MatrixGF256{
			Rows: plan.lu.Rows,
			Cols: plan.lu.Cols,
			Data: keepBytes(plan.lu.Data),
		},
		luPerm:  keep(plan.luPerm),
		luScale: keepBytes(plan.luScale),
	}
	if programWords != 0 {
		owned.compileLU(u32[len(u32):cap(u32)], data[len(data):cap(data)])
	}
	return owned
}

// planCache keeps the immutable plans for source symbols 0..K'-1.
// Encoders and decoders of any symbol size can share a plan for K'.
//
// The cache is bounded by the total size of its plans and optional repair
// coefficients. The least recently used entries are dropped first.
type planCache struct {
	mu    sync.Mutex
	limit int // bytes
	size  int
	clock uint64
	plans map[uint32]*cachedPlan
	// At most one marker per K' in ParamsTable, even if decoders are
	// created for many different payload lengths or symbol sizes.
	deferred map[uint32]bool
}

type cachedPlan struct {
	plan *solvePlan
	size int
	used uint64

	// Both direct paths use the repair prefix. Serialize its construction
	// per K' so unrelated cache hits never wait for a transpose.
	coeffMu sync.Mutex
	coeffs  []byte
}

// maxEncoderPlansSize bounds the combined storage of plans and repair rows.
const maxEncoderPlansSize = 16 << 20

var encoderPlans = planCache{limit: maxEncoderPlansSize}

func (c *planCache) get(kPadded uint32) *cachedPlan {
	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.plans[kPadded]
	if e == nil {
		return nil
	}
	c.clock++
	e.used = c.clock
	return e
}

// deferFirst remembers a cold decode across Decoder instances. If the
// same K' comes up again, the cost of a source plan can be amortized.
func (c *planCache) deferFirst(k uint32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plans[k] != nil || c.deferred[k] {
		return false
	}
	if c.deferred == nil {
		c.deferred = make(map[uint32]bool)
	}
	c.deferred[k] = true
	return true
}

// put returns an owned plan even if the cache cannot retain it. The input
// may borrow its memory from an arena.
func (c *planCache) put(kPadded uint32, plan *solvePlan) *cachedPlan {
	// Leave room for the full repair prefix of this K'. Copying the plan
	// and indexing its LU factors must not stall unrelated cache hits.
	budget := c.limit - plan.memSize() - decoderRepairPrefix*int(kPadded)
	owned := plan.persist(budget)

	c.mu.Lock()
	defer c.mu.Unlock()

	if e := c.plans[kPadded]; e != nil {
		return e // another caller was faster
	}
	e := &cachedPlan{plan: owned, size: owned.memSize()}
	if e.size <= c.limit {
		c.insert(kPadded, e)
	}
	return e
}

// insert adds a new entry that fits the limit, with c.mu held.
func (c *planCache) insert(kPadded uint32, e *cachedPlan) {
	for c.size+e.size > c.limit {
		oldest, oldestUsed := uint32(0), ^uint64(0)
		for k, e := range c.plans {
			if e.used < oldestUsed {
				oldest, oldestUsed = k, e.used
			}
		}
		c.size -= c.plans[oldest].size
		delete(c.plans, oldest)
	}

	if c.plans == nil {
		c.plans = make(map[uint32]*cachedPlan)
	}
	c.clock++
	e.used = c.clock
	delete(c.deferred, kPadded)
	c.plans[kPadded] = e
	c.size += e.size
}

// repairRows grows the immutable prefix in one step. Readers may still
// be using the previous slice when a longer prefix replaces it.
func (c *planCache) repairRows(p *raptorParams, e *cachedPlan, count uint32) []byte {
	e.coeffMu.Lock()
	defer e.coeffMu.Unlock()
	k := p._KPadded
	if len(e.coeffs) >= int(count*k) {
		return e.coeffs
	}

	rows := p.repairCoefficients(e.plan, count)
	c.mu.Lock()
	defer c.mu.Unlock()
	size := e.plan.memSize() + len(rows)
	// A concurrent eviction must not put an old entry back into the cache.
	if c.plans[k] == e && size <= c.limit {
		delete(c.plans, k)
		c.size -= e.size
		e.coeffs = rows
		e.size = size
		c.insert(k, e)
	}
	return rows
}

// reset drops every plan
func (c *planCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.plans = nil
	c.deferred = nil
	c.size = 0
}
