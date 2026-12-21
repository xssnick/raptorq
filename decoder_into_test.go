package raptorq

import (
	"bytes"
	"math/rand"
	"sync"
	"testing"
)

func TestCreateDecoderInto(t *testing.T) {
	const k = 257
	rnd := rand.New(rand.NewSource(387))
	for _, tc := range []struct{ t, trim int }{{7, 6}, {129, 0}, {768, 512}, {1400, 1}} {
		r := NewRaptorQ(uint32(tc.t))
		size := k*tc.t - tc.trim
		guard := bytes.Repeat([]byte{0xae}, tc.t)
		var d *Decoder
		var previous, saved []byte
		// Exercise direct, projected and general recovery, with the tail
		// both present and missing. The backing allocation continues beyond
		// the end of the destination, as when assembling a multipart message.
		for round, lost := range []int{0, 1, 1, 8, 8, 17, 17, 50, 50, k, 0} {
			missingTail := lost == k || lost != 0 && round%2 == 0
			// Even nonzero bytes beyond the returned length participate in
			// the equations if the sender supplied a full final row.
			data := make([]byte, k*tc.t)
			rnd.Read(data)
			e, err := r.CreateEncoderView(data)
			if err != nil {
				t.Fatal(err)
			}
			data = data[:size]
			raw := bytes.Repeat([]byte{0xae}, size+2*tc.t)
			dst := raw[tc.t : tc.t+size]
			if round == 0 {
				d, err = r.CreateDecoderInto(dst)
			} else {
				err = d.ResetInto(dst)
			}
			if err != nil {
				t.Fatal(err)
			}
			if d.fastNum != 0 || d.slowNum != 0 || cap(d.fastSymbols) != size {
				t.Fatal("unexpected initial state")
			}
			end := k - 1
			if missingTail {
				end = k
			}
			for _, i := range rnd.Perm(k) {
				if i >= end-lost && i < end {
					continue
				}
				src := bytes.Clone(e.GenSymbol(uint32(i)))
				if _, err := d.AddSymbol(uint32(i), src); err != nil {
					t.Fatal(err)
				}
				clear(src)
				if _, err := d.AddSymbol(uint32(i), src); err != nil {
					t.Fatal(err)
				}
			}
			if lost > 0 {
				for i := 0; i < lost+5; i++ {
					id := uint32(k + i)
					if _, err := d.AddSymbol(id, e.GenSymbol(id)); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, n := range []int{size - 1, size + 1} {
				if err := d.ResetInto(dst[:n]); err == nil || d.fastNum != uint32(k-lost) {
					t.Fatal("bad ResetInto modified the current block")
				}
			}
			for retry := 0; retry < 2; retry++ {
				ok, out, err := d.DecodeView()
				if err != nil || !ok || len(out) != size || &out[0] != &dst[0] || cap(out) != size || !bytes.Equal(out, data) {
					t.Fatalf("T=%d lost=%d missingTail=%v: view ok=%v err=%v", tc.t, lost, missingTail, ok, err)
				}
			}
			ok, copyOut, err := d.Decode()
			if !ok || err != nil || !bytes.Equal(copyOut, data) || &copyOut[0] == &dst[0] {
				t.Fatal("Decode", err)
			}
			clear(copyOut)
			if ok, err := d.DecodeInto(copyOut); !ok || err != nil || !bytes.Equal(copyOut, data) {
				t.Fatal("DecodeInto", err)
			}
			if missingTail {
				if _, err := d.AddSymbol(k-1, e.GenSymbol(k-1)); err != nil {
					t.Fatal(err)
				}
				if ok, out, err := d.DecodeView(); !ok || err != nil || !bytes.Equal(out, data) {
					t.Fatal("late tail", err)
				}
			}
			if !bytes.Equal(raw[:tc.t], guard) || !bytes.Equal(raw[tc.t+size:], guard) || !bytes.Equal(previous, saved) {
				t.Fatal("guard or previous block overwritten")
			}
			previous, saved = dst, bytes.Clone(dst)
		}
	}
}

func TestResetInto(t *testing.T) {
	if _, err := NewRaptorQ(0).CreateDecoderInto(nil); err == nil {
		t.Fatal("accepted a zero symbol size")
	}
	empty, err := NewRaptorQ(7).CreateDecoderInto(nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, out, err := empty.DecodeView(); !ok || err != nil || len(out) != 0 {
		t.Fatal("empty block", err)
	}
	for _, size := range []int{0, 1, 7, 8} {
		d, err := NewRaptorQ(7).CreateDecoder(uint32(size))
		if err != nil {
			t.Fatal(err)
		}
		raw := bytes.Repeat([]byte{0xfa}, size+7)
		if err := d.ResetInto(raw[:size]); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			d.Reset()
			src := bytes.Repeat([]byte{byte(i + 1)}, 7)
			for j := uint32(0); j < d.k; j++ {
				if _, err := d.AddSymbol(j, src); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(raw[:size], bytes.Repeat(src[:1], size)) || !bytes.Equal(raw[size:], bytes.Repeat([]byte{0xfa}, 7)) {
				t.Fatal("AddSymbol wrote outside the current destination", size)
			}
			if ok, out, err := d.DecodeView(); !ok || err != nil || !bytes.Equal(out, raw[:size]) {
				t.Fatal("short destination or repeated Reset", size, err)
			}
		}
	}
}

// Separate decoders may fill adjacent slices at the same time, even when
// the terminal symbol of one would overlap the next if written in full.
func TestDecoderIntoAdjacentParts(t *testing.T) {
	const size, parts, sym = 1025, 4, 128
	data := make([]byte, parts*size)
	rand.New(rand.NewSource(93)).Read(data)
	dst := make([]byte, len(data))
	var wg sync.WaitGroup
	for part := range parts {
		wg.Go(func() {
			start, end := part*size, (part+1)*size
			r := NewRaptorQ(sym)
			enc, err := r.CreateEncoderView(data[start:end])
			if err != nil {
				t.Error(err)
				return
			}
			d, err := r.CreateDecoderInto(dst[start:end])
			if err != nil {
				t.Error(err)
				return
			}
			for id := range enc.BaseSymbolsNum() {
				if _, err := d.AddSymbol(id, enc.GenSymbol(id)); err != nil {
					t.Error(err)
					return
				}
			}
			if ok, _, err := d.DecodeView(); !ok || err != nil {
				t.Error("decode part", part, err)
			}
		})
	}
	wg.Wait()
	if !bytes.Equal(data, dst) {
		t.Fatal("multipart output differs")
	}
}

func TestDecoderRepairReservation(t *testing.T) {
	const sym = 7
	src := make([]byte, sym)
	for _, tc := range []struct{ k, seen, want uint32 }{
		{400, 0, 64}, {400, 1, 64}, {400, 299, 64}, {400, 300, 101},
		{401, 300, 64}, {401, 301, 101}, {400, 399, 2}, {400, 400, 1}, {20, 3, 18},
	} {
		d, err := NewRaptorQ(sym).CreateDecoder(tc.k * sym)
		if err != nil {
			t.Fatal(err)
		}
		for id := range tc.seen {
			if _, err := d.AddSymbol(id, src); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := d.AddSymbol(tc.k, src); err != nil {
			t.Fatal(err)
		}
		if cap(d.slowIDs) != int(tc.want) || cap(d.slowSymbols) != int(tc.want)*sym {
			t.Fatalf("K=%d received=%d: reserved %d IDs and %d bytes, want %d symbols", tc.k, tc.seen, cap(d.slowIDs), cap(d.slowSymbols), tc.want)
		}
	}
}

// Receive one part into an existing message buffer with a fresh decoder.
// Include decoder allocation and the final copy needed by DecodeInto.
func BenchmarkDecoderOutputBuffer(b *testing.B) {
	const size, sym = 2_000_000, 768
	r := NewRaptorQ(sym)
	data := make([]byte, size)
	rand.New(rand.NewSource(359)).Read(data)
	e, err := r.CreateEncoderView(data)
	if err != nil {
		b.Fatal(err)
	}
	packets := make([][]byte, e.BaseSymbolsNum())
	for i := range packets {
		packets[i] = e.GenSymbol(uint32(i))
	}
	for _, method := range []string{"DecodeInto", "CreateDecoderInto"} {
		b.Run(method, func(b *testing.B) {
			dst := make([]byte, size)
			direct := method == "CreateDecoderInto"
			b.SetBytes(size)
			b.ReportAllocs()
			for b.Loop() {
				var d *Decoder
				var err error
				if direct {
					d, err = r.CreateDecoderInto(dst)
				} else {
					d, err = r.CreateDecoder(size)
				}
				if err != nil {
					b.Fatal(err)
				}
				for id, packet := range packets {
					if _, err := d.AddSymbol(uint32(id), packet); err != nil {
						b.Fatal(err)
					}
				}
				var ok bool
				if direct {
					ok, _, err = d.DecodeView()
				} else {
					ok, err = d.DecodeInto(dst)
				}
				if !ok || err != nil {
					b.Fatal("decode failed", err)
				}
			}
			if !bytes.Equal(data, dst) {
				b.Fatal("decoded part differs")
			}
		})
	}
}
