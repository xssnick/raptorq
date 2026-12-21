# RaptorQ: Go Implementation of RaptorQ FEC

[![Go Reference](https://pkg.go.dev/badge/github.com/xssnick/raptorq.svg)](https://pkg.go.dev/github.com/xssnick/raptorq)
[![License](https://img.shields.io/github/license/xssnick/raptorq)](https://github.com/xssnick/raptorq/blob/main/LICENSE)

## Overview

RaptorQ is a Go implementation of the RaptorQ forward error correction (FEC) algorithm. RaptorQ is an advanced fountain code designed for efficient and reliable data transmission over unreliable or lossy networks like UDP.

This library provides a Go-native implementation of the RaptorQ algorithm, allowing encoding and decoding of data blocks with low computational overhead.

## Features

- **Zero dependencies**: Pure go, can be compiled for any architecture and operation system.
- **Efficient encoding and decoding**: Supports encoding large datasets with low overhead.
- **Flexible symbol size**: Customizable symbol sizes to fit various use cases.
- **Low latency**: Designed for real-time applications.
- **Production ready**: Battle tested in [tonutils-go](https://github.com/xssnick/tonutils-go) and in services based on it

## Installation

To install the package, use `go get`:

```sh
go get github.com/xssnick/raptorq
```

Then import it in your Go project:

```go
import "github.com/xssnick/raptorq"
```

## Usage

#### Encode
```go
payload := strings.Repeat("Бу! Испугался? "+
  "Не бойся, я друг, я тебя не обижу. "+
  "Иди сюда, иди ко мне, сядь рядом со мной, посмотри мне в глаза. "+
  "Ты видишь меня? Я тоже тебя вижу. "+
  "Давай смотреть друг на друга до тех пор, пока наши глаза не устанут. "+
  "Ты не хочешь? Почему? Что-то не так?\n", 30)

enc, err := NewRaptorQ(768).CreateEncoder([]byte(payload))
if err != nil {
  panic(err)
}

var i uint32
// base symbols +5% recovery
for i = 0; i < enc.BaseSymbolsNum()+enc.BaseSymbolsNum()/20; i++ {
  send(enc.GenSymbol(i))
}

// sending additional recovery symbols till peer accept payload
for !isAcceptedByPeer() {
  time.Sleep(time.Millisecond * 100)
  send(enc.GenSymbol(i))
  i++
}

println("Delivered")
```

#### Decode
```go
dec, err := NewRaptorQ(768).CreateDecoder(payloadLen)
if err != nil {
  panic(err)
}

for {
  id, data := recvSymbol()
  canTryDecode, err := dec.AddSymbol(id, data)
  if err != nil {
    panic(err)
  }

  if canTryDecode {
    success, result, err := dec.Decode()
    if err != nil {
      panic(err)
    }

    if success {
      sendAccepted()

      println(string(result))
      break
    }
  }
}
```

#### Reusing buffers

`GenSymbol` allocates a new slice for every repair symbol and `Decode` for the result.
`GenSymbolInto` and `DecodeInto` write into your buffer instead, for example straight into a packet being assembled:

```go
buf := make([]byte, 768)
if err := enc.GenSymbolInto(buf, id); err != nil {
  panic(err)
}
```

Use `DecodeView` to read the payload directly from the decoder without copying the result. It has the same success and error behavior as `Decode`.

```go
ok, payload, err := dec.DecodeView()
if err != nil {
  return err
}
if ok {
  consume(payload)
}
```

Treat the returned slice as read-only. Finish reading it before the next call to `AddSymbol`, `DecodeView`, `Reset` or `ResetInto` on that decoder.
Use `Decode` or `DecodeInto` when the result must outlive the decoder's current state.

For a stream of blocks of the same byte length, reuse the encoder and decoder.

```go
if err := enc.Reset(nextPayload); err != nil {
  panic(err)
}
dec.Reset()
```

`Encoder.Reset` copies the new payload. A different length returns an error and leaves the previous block intact.
For source IDs, `GenSymbol` returns a read-only view into the encoder. Finish using those views before resetting the encoder, or use `GenSymbolInto` to keep your own copy.
Repair symbols returned by `GenSymbol` remain valid across resets.
Neither `Reset` nor `ResetView` may run while another goroutine is using the encoder. Use a separate decoder for each block being received concurrently.

#### Receiving a block directly into its destination

For a message split into blocks, give each decoder its own slice of the final buffer.
`AddSymbol` writes source symbols there as they arrive. Once it reports readiness, call
`DecodeView` to fill any gaps and check whether the block is complete.

```go
part := message[offset : offset+blockSize]
dec, err := NewRaptorQ(768).CreateDecoderInto(part)
if err != nil {
  return err
}
for {
  id, symbol := recvSymbol()
  ready, err := dec.AddSymbol(id, symbol)
  if err != nil {
    return err
  }
  if ready {
    ok, _, err := dec.DecodeView()
    if err != nil {
      return err
    }
    if ok {
      break
    }
  }
}
```

The length of `part` is the exact payload size. A partial final symbol needs no extra space in the destination.
Give the decoder exclusive access to the slice until you discard it or call `dec.ResetInto(nextPart)` with a different destination of the same length.
A length mismatch leaves the current block intact. Plain `dec.Reset()` reuses the same destination.

#### Sending a block without copying it

`CreateEncoderView` borrows the input. Only a partial last symbol needs a separate zero-padded buffer.
Keep the input unchanged until the encoder is discarded or successfully reset and all readers have finished using its source symbols.
This example sends all source symbols and four repair symbols from an existing byte slice `data`.

```go
const symbolSize = 768
enc, err := NewRaptorQ(symbolSize).CreateEncoderView(data)
if err != nil {
  panic(err)
}
k := enc.BaseSymbolsNum()
for id := uint32(0); id < k; id++ {
  sendSymbol(id, enc.GenSymbol(id))
}

repairs := make([]byte, 4*symbolSize)
if err := enc.GenRepairSymbolsInto(repairs); err != nil {
  panic(err)
}
for i := 0; i < 4; i++ {
  sendSymbol(k+uint32(i), repairs[i*symbolSize:(i+1)*symbolSize])
}
```

Use `enc.ResetView(nextData)` to borrow another block of the same byte length. You can switch back to copying with `enc.Reset(nextData)`.
Both methods leave the previous block intact on a length mismatch.

`GenRepairSymbolsInto` works with either encoder. It computes the number of symbols from the buffer length, which must be a multiple of the symbol size. An empty buffer is valid.
Every call starts at ID `k`. To send more repairs after this example, use `GenSymbol` or `GenSymbolInto` starting at ID `k+4`.
Use output buffers that do not overlap the borrowed input. Concurrent calls to the generation methods need separate output buffers.

#### Recovery performance

Sending only source symbols skips solving the source system. For small repair batches the encoder can apply cached coefficients directly.
For longer batches it can compute projected rows without full back-substitution. The projection limit is 384 repair IDs for small blocks and up to 1664 on larger blocks, depending on the padded source count `K′`, symbol size and architecture.
A batch gives the encoder the exact repair count up front. For individual requests it estimates demand from the previous block.

Encoders and decoders share a 16 MiB least-recently-used cache of source plans, LU operations and repair coefficients. Coefficient tables grow from 16 to 80 or 160 rows as needed.
For `K′` values 10, 179, 347, 685, 1389 and 2640, both direct paths can use 16 precomputed rows without building a source plan. With 768-byte symbols these cover short messages, 128, 256 and 512 KiB, 1 MiB and 2,000,000-byte blocks. With one source symbol, only the first coefficient of each row contributes. The six tables use 84,000 bytes outside the cache. Run `go generate .` to regenerate them.

With low repair IDs the decoder can solve directly for up to eight missing source symbols, up to twelve with NEON on arm64, or up to sixteen with AVX2 on amd64. Both SIMD kernels process up to four equations together for symbols of at least 128 bytes. AVX2 also handles shorter symbols divisible by 32.
For larger losses it can use the first 160 repair IDs and solve only for the `m` missing symbols when `m² ≤ 8K`, where `K` is the source symbol count.
Other patterns use the general solver. It factors binary equations in packed 64-bit words and reuses their pivots when it needs to continue in GF(256). When enough independent binary equations are available, it skips the high-density parity checks.
These optimizations preserve symbol IDs and the wire format.

See `adaptive_test.go`, `projection_limit_test.go`, `encoder_view_test.go`, `recovery_test.go` and `decoder_view_test.go` for examples and benchmarks.

