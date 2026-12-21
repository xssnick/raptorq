package raptorq

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
)

func TestDecodeView(t *testing.T) {
	const k, symbolSize = 1033, 127
	r := NewRaptorQ(symbolSize)
	data := make([]byte, k*symbolSize-3)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	d, err := r.CreateDecoder(uint32(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	rnd := rand.New(rand.NewSource(6330))
	check := func() {
		t.Helper()
		ok, got, err := d.DecodeView()
		if !ok || err != nil || !bytes.Equal(got, data) {
			t.Fatalf("DecodeView with %d source symbols: ok=%v err=%v", d.fastNum, ok, err)
		}
		if cap(got) != len(data) || &got[0] != &d.fastSymbols[0] {
			t.Fatal("view must share the source buffer without exposing padding")
		}
	}
	add := func(id uint32, symbol []byte) {
		t.Helper()
		if _, err := d.AddSymbol(id, symbol); err != nil {
			t.Fatal(err)
		}
	}

	// Reuse the same storage across the complete, direct, projected and
	// general paths. Every lossy round omits the truncated final source.
	for _, lost := range []int{0, 1, 4, 8, 9, 16, 32, 33, k, 0} {
		d.Reset()
		if ok, got, err := d.DecodeView(); ok || got != nil || err == nil {
			t.Fatal("expected insufficient symbols after Reset")
		}
		rnd.Read(data)
		if err := enc.Reset(data); err != nil {
			t.Fatal(err)
		}
		var ids []int
		if lost == 0 {
			ids = rnd.Perm(k)
		} else {
			ids = rnd.Perm(k - 1)[:k-lost]
			for i := 0; i < lost+4; i++ {
				ids = append(ids, k+i)
			}
			rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
		}
		for _, i := range ids {
			id := uint32(i)
			add(id, enc.GenSymbol(id))
		}
		check()
		check()
		if d.fastNum != uint32(k-lost) {
			t.Fatal("recovery changed the number of received source symbols")
		}
		// A duplicate must not replace an already received symbol.
		add(uint32(ids[0]), make([]byte, symbolSize))
		check()
		if lost > 0 {
			if d.fastSeen[k-1] {
				t.Fatal("recovered tail marked as received")
			}
			add(k-1, enc.GenSymbol(k-1))
			if !d.fastSeen[k-1] {
				t.Fatal("late source symbol ignored")
			}
			check()
		}
		dst := make([]byte, len(data))
		if ok, err := d.DecodeInto(dst); !ok || err != nil || !bytes.Equal(dst, data) {
			t.Fatal("DecodeInto after DecodeView", ok, err)
		}
		check()
	}
}

func TestDecodeViewEmpty(t *testing.T) {
	d, err := NewRaptorQ(7).CreateDecoder(0)
	if err != nil {
		t.Fatal(err)
	}
	if ok, got, err := d.DecodeView(); !ok || err != nil || len(got) != 0 || cap(got) != 0 {
		t.Fatalf("empty block: ok=%v err=%v", ok, err)
	}
}

func TestDecodeViewRetry(t *testing.T) {
	// With the two identity rows as sources, a repair with first byte
	// zero adds no information to the second source.
	data := []byte{1, 0, 0, 1}
	r := NewRaptorQ(2)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		t.Fatal(err)
	}
	d, err := r.CreateDecoder(uint32(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var dependent, independent uint32
	for id := uint32(2); id < 10000 && (dependent == 0 || independent == 0); id++ {
		if enc.GenSymbol(id)[0] == 0 {
			dependent = id
		} else {
			independent = id
		}
	}
	if dependent == 0 || independent == 0 {
		t.Fatal("could not construct a singular system")
	}
	for _, id := range []uint32{1, dependent, dependent} {
		if _, err := d.AddSymbol(id, enc.GenSymbol(id)); err != nil {
			t.Fatal(err)
		}
	}
	if ok, got, err := d.DecodeView(); ok || got != nil || err != nil {
		t.Fatalf("singular system: ok=%v data=%x err=%v", ok, got, err)
	}
	if _, err := d.AddSymbol(independent, enc.GenSymbol(independent)); err != nil {
		t.Fatal(err)
	}
	if ok, got, err := d.DecodeView(); !ok || !bytes.Equal(got, data) || err != nil {
		t.Fatalf("retry: ok=%v data=%x err=%v", ok, got, err)
	}
}

// Include Reset and input copies in both timings, keeping packet generation
// out of the measured loop.
func Benchmark_DecodeView(b *testing.B) {
	data := make([]byte, 1<<20)
	rand.New(rand.NewSource(71)).Read(data)
	r := NewRaptorQ(768)
	enc, err := r.CreateEncoder(data)
	if err != nil {
		b.Fatal(err)
	}
	k := int(enc.BaseSymbolsNum())
	for _, lost := range []int{0, 1, 16, k / 5} {
		var packets []Symbol
		for i := 0; i < k+lost+2; i++ {
			if i >= k-lost && (i < k || lost == 0) {
				continue
			}
			id := uint32(i)
			packets = append(packets, Symbol{ID: id, Data: enc.GenSymbol(id)})
		}
		for _, method := range []string{"DecodeInto", "DecodeView"} {
			b.Run(fmt.Sprintf("lost=%d/%s", lost, method), func(b *testing.B) {
				d, err := r.CreateDecoder(uint32(len(data)))
				if err != nil {
					b.Fatal(err)
				}
				dst := make([]byte, len(data))
				decode := func() []byte {
					d.Reset()
					for _, p := range packets {
						if _, err := d.AddSymbol(p.ID, p.Data); err != nil {
							b.Fatal(err)
						}
					}
					var ok bool
					out := dst
					if method == "DecodeView" {
						ok, out, err = d.DecodeView()
					} else {
						ok, err = d.DecodeInto(dst)
					}
					if !ok || err != nil {
						b.Fatal("decode failed", ok, err)
					}
					return out
				}
				if !bytes.Equal(decode(), data) {
					b.Fatal("decoded payload differs")
				}
				b.SetBytes(int64(len(data)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					decode()
				}
			})
		}
	}
}
