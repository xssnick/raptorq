package raptorq

import (
	"crypto/sha256"
	"fmt"
	"math/rand"
	"sync"
	"testing"
)

// encoderDigest hashes the source symbols and a spread of repair symbols of
// a fresh encoder
func encoderDigest(data []byte, symSz uint32) ([32]byte, error) {
	var digest [32]byte
	enc, err := NewRaptorQ(symSz).CreateEncoder(data)
	if err != nil {
		return digest, err
	}

	h := sha256.New()
	k := enc.BaseSymbolsNum()
	for id := uint32(0); id < k+40; id++ {
		h.Write(enc.GenSymbol(id))
	}
	for id := uint32(1 << 20); id < 1<<20+10*997; id += 997 {
		h.Write(enc.GenSymbol(id))
	}
	h.Sum(digest[:0])
	return digest, nil
}

type planCase struct {
	size  int
	symSz uint32
	data  []byte
}

// planCases are blocks of a few distinct K', every K' with several symbol
// sizes and payloads
func planCases() []planCase {
	rnd := rand.New(rand.NewSource(42))
	var cases []planCase
	for _, k := range []int{1, 10, 11, 47, 100, 333, 1000, 2500} {
		for _, symSz := range []uint32{1, 7, 64, 100, 768} {
			if k*int(symSz) > 1<<20 {
				continue
			}
			// the last symbol is only partly filled, K stays the same
			size := k*int(symSz) - rnd.Intn(int(symSz))
			data := make([]byte, size)
			rnd.Read(data)
			cases = append(cases, planCase{size: size, symSz: symSz, data: data})
		}
	}
	return cases
}

// usePlanCache swaps in an empty encoder plan cache with the given limit for
// the duration of a test
func usePlanCache(t *testing.T, limit int) {
	encoderPlans.reset()
	encoderPlans.limit = limit
	t.Cleanup(func() {
		encoderPlans.reset()
		encoderPlans.limit = maxEncoderPlansSize
	})
}

func planCacheState() (plans, size int) {
	encoderPlans.mu.Lock()
	defer encoderPlans.mu.Unlock()
	return len(encoderPlans.plans), encoderPlans.size
}

// An encoder that takes its plan from the cache must generate exactly the
// symbols of one that builds it, for any payload and symbol size of that K'.
func Test_EncoderPlanCache(t *testing.T) {
	usePlanCache(t, maxEncoderPlansSize)
	cases := planCases()

	cold := make([][32]byte, len(cases))
	for i, c := range cases {
		encoderPlans.reset()
		d, err := encoderDigest(c.data, c.symSz)
		if err != nil {
			t.Fatal(err)
		}
		cold[i] = d
	}

	// every K' is planned by its first case and reused by the others, the
	// second round finds all of them cached
	encoderPlans.reset()
	for round := 0; round < 2; round++ {
		for i, c := range cases {
			d, err := encoderDigest(c.data, c.symSz)
			if err != nil {
				t.Fatal(err)
			}
			if d != cold[i] {
				t.Fatalf("round %d: size %d symbol %d: cached plan gives different symbols", round, c.size, c.symSz)
			}
		}
	}

	// one plan per K', however many symbol sizes and payloads used it
	distinct := map[uint32]bool{}
	for _, c := range cases {
		k := (uint32(c.size) + c.symSz - 1) / c.symSz
		distinct[ParamsTable[rawParamsIndex(k)].KPadded] = true
	}
	if plans, size := planCacheState(); plans != len(distinct) || size == 0 {
		t.Fatalf("expected the plans of %d distinct K', got %d (%d bytes)", len(distinct), plans, size)
	}
}

// With a limit that only fits a few plans the cache must stay within it and
// keep giving correct plans while it evicts.
func Test_EncoderPlanCacheEviction(t *testing.T) {
	cases := planCases()

	usePlanCache(t, maxEncoderPlansSize)
	cold := make([][32]byte, len(cases))
	for i, c := range cases {
		encoderPlans.reset()
		d, err := encoderDigest(c.data, c.symSz)
		if err != nil {
			t.Fatal(err)
		}
		cold[i] = d
	}

	// fits the plans of the small K' but never those of K' = 1000 and 2500 together
	const limit = 300 << 10
	encoderPlans.reset()
	encoderPlans.limit = limit

	rnd := rand.New(rand.NewSource(7))
	evicted := false
	maxPlans := 0
	for n := 0; n < 300; n++ {
		i := rnd.Intn(len(cases))
		before, _ := planCacheState()
		d, err := encoderDigest(cases[i].data, cases[i].symSz)
		if err != nil {
			t.Fatal(err)
		}
		if d != cold[i] {
			t.Fatalf("size %d symbol %d: wrong symbols with a small cache", cases[i].size, cases[i].symSz)
		}

		plans, size := planCacheState()
		if size > limit {
			t.Fatalf("cache holds %d bytes, limit is %d", size, limit)
		}
		if plans < before {
			evicted = true
		}
		maxPlans = max(maxPlans, plans)
	}
	if !evicted {
		t.Fatal("the cache never evicted a plan")
	}
	if maxPlans < 2 {
		t.Fatalf("the cache never held more than %d plan", maxPlans)
	}

	// a plan above the limit is not cached at all
	encoderPlans.reset()
	encoderPlans.limit = 1 << 10
	big := cases[len(cases)-1]
	for n := 0; n < 2; n++ {
		d, err := encoderDigest(big.data, big.symSz)
		if err != nil {
			t.Fatal(err)
		}
		if d != cold[len(cases)-1] {
			t.Fatal("wrong symbols without a cached plan")
		}
	}
	if plans, size := planCacheState(); plans != 0 || size != 0 {
		t.Fatalf("a plan above the limit was cached: %d plans, %d bytes", plans, size)
	}
}

// Encoders of the same and of different K' created concurrently share the
// cached plans, run with -race.
func Test_EncoderPlanCacheConcurrent(t *testing.T) {
	cases := planCases()

	usePlanCache(t, maxEncoderPlansSize)
	cold := make([][32]byte, len(cases))
	for i, c := range cases {
		encoderPlans.reset()
		d, err := encoderDigest(c.data, c.symSz)
		if err != nil {
			t.Fatal(err)
		}
		cold[i] = d
	}

	// small enough to evict under load
	encoderPlans.reset()
	encoderPlans.limit = 400 << 10

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(seed))
			for n := 0; n < 60; n++ {
				i := rnd.Intn(len(cases))
				d, err := encoderDigest(cases[i].data, cases[i].symSz)
				if err != nil {
					errs <- err
					return
				}
				if d != cold[i] {
					errs <- fmt.Errorf("size %d symbol %d: wrong symbols under concurrency", cases[i].size, cases[i].symSz)
					return
				}
			}
		}(int64(w))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
