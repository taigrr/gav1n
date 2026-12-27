# gav1n

[![Go Reference](https://pkg.go.dev/badge/github.com/taigrr/gav1n.svg)](https://pkg.go.dev/github.com/taigrr/gav1n)
[![License: 0BSD](https://img.shields.io/badge/license-0BSD-blue.svg)](LICENSE)

**A complete AV1 decoder and encoder in pure Go.**

No cgo, no assembly files, no system libraries. Go's `simd/archsimd` package
speeds up the hot paths (AVX2 / AVX-512 on amd64, NEON on arm64), and
portable scalar code that gives identical output runs everywhere else,
including `wasm`.

```sh
go get github.com/taigrr/gav1n@latest
```

> [!NOTE]
> gav1n needs Go 1.27.3 or later. Build with `GOEXPERIMENT=simd` to use the
> vector kernels; without it everything still builds and decodes identically,
> only slower.

## Highlights

- **Bit-exact decoding.** Output matches libaom byte for byte on all 240
  official AV1 conformance vectors (8 and 10-bit, including monochrome, SVC,
  film grain and intra block copy), and on generated streams covering the
  High and Professional profiles, 12-bit, 4:2:2 and 4:4:4.
- **Every coding tool.** The decoder implements the whole specification, and
  the encoder can use every coding tool the bitstream allows.
- **Deterministic threading.** Decoder output and encoder bitstreams are
  identical for any thread count.
- **Plays anywhere.** gav1n-encoded streams decode identically with aomdec
  and dav1d.
- **Small, standard API.** Frames convert to and from `image.Image`, and the
  `ivf` and `obu` packages work on their own.

## Quick start

### Decode

```go
for f, err := range gav1n.DecodeIVF(file, gav1n.DecoderOptions{}) {
	if err != nil {
		log.Fatal(err)
	}
	img := f.Image() // *image.YCbCr, or read f.Planes directly
	use(img)
	f.Release() // hand the buffers back to the decoder
}
```

`DecodeIVF` opens a decoder, flushes it at end of stream and closes it when
the loop ends, including on `break`. To feed temporal units yourself (from
a network stream, Annex B, or another container), call `Decode` and range
over the frames that are ready:

```go
dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{}) // Threads: 0 = all CPUs
if err != nil {
	log.Fatal(err)
}
defer dec.Close()

for _, tu := range units {
	if err := dec.Decode(tu); err != nil {
		log.Fatal(err)
	}
	for f, err := range dec.Frames() {
		if err != nil {
			log.Fatal(err)
		}
		use(f)
		f.Release()
	}
}
dec.Flush() // then range over dec.Frames() once more for the tail
```

`ivf.Reader.All` is the matching iterator over the units of an IVF file.

Decoded frames are pooled. Call `Release` on each one when you are done:
plane slices and `Image()` results share its memory, so don't keep them
afterwards. A frame you forget to release is freed by the garbage collector
rather than reused.

### Encode

```go
enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{
	Width: 1280, Height: 720, Speed: 6, Quality: 32,
})
if err != nil {
	log.Fatal(err)
}
defer enc.Close()

w, err := ivf.NewWriter(out, ivf.Header{Width: 1280, Height: 720, TimebaseDen: 30, TimebaseNum: 1})
if err != nil {
	log.Fatal(err)
}
write := func(pks []gav1n.Packet) {
	for _, pk := range pks {
		if err := w.WriteFrame(pk.PTS, pk.Data); err != nil {
			log.Fatal(err)
		}
	}
}
for i, img := range images {
	f, err := gav1n.FrameFromImage(img) // or gav1n.NewFrame and fill f.Planes
	if err != nil {
		log.Fatal(err)
	}
	f.PTS = int64(i)
	pks, err := enc.Encode(f)
	if err != nil {
		log.Fatal(err)
	}
	write(pks)
}
pks, err := enc.Flush() // frames are held back by the mini-GOP
if err != nil {
	log.Fatal(err)
}
write(pks)
if err := w.Close(); err != nil {
	log.Fatal(err)
}
```

- `gav1n.NewFrame(w, h, bitDepth, format)` allocates encoder input of any size,
  bit depth and chroma format.
- `gav1n.FrameFromImage` converts any `image.Image`: `*image.YCbCr` keeps its
  subsampling, `*image.Gray` becomes 4:0:0, and everything else becomes 4:2:0.
- `EncoderOptions.LowDelay` disables frame reordering for real-time use.

The [package documentation](https://pkg.go.dev/github.com/taigrr/gav1n) has
runnable examples and the full option set.

## Features

<table>
<tr><th>Decoder</th><th>Encoder</th></tr>
<tr valign="top"><td>

- Main, High and Professional profiles
- 8, 10 and 12-bit; 4:0:0, 4:2:0, 4:2:2, 4:4:4
- All intra tools: CfL, palette, filter-intra, intra block copy
- All inter tools: every compound type, inter-intra, OBMC, warped and global
  motion, scaled references
- Superres, deblocking, CDEF, loop restoration, film grain
- Segmentation, delta q/lf, quantizer matrices, tiles, switch frames
- Large-scale tile decoding
- Scalability: operating points and all-layers output
- Low-overhead and Annex B bitstreams, IVF, metadata OBUs (HDR, T.35,
  timecode)
- Tile-column parsing, frame pipelining, row-level filtering

</td><td>

- 8, 10 and 12-bit, all chroma formats
- Speed presets 0–10, tuning for PSNR or SSIM
- CQP, CRF, VBR, CBR (buffer model, frame dropping), two-pass
- Adaptive quantization: variance, complexity, cyclic refresh, TPL
- Hierarchical mini-GOPs, altrefs, temporal filtering, low delay,
  forward key frames, S-frames, error resilience
- Searches every coding tool, plus deblocking, CDEF and loop restoration
- Superres, resize, film grain estimation or libaom grain tables, lossless
- 64×64 or 128×128 superblocks
- Spatial and temporal scalability, large-scale tiles, still pictures
- Annex B output, levels and tiers
- Thread count never changes the bitstream

</td></tr>
</table>

## Performance

These are 1080p 8-bit figures on an Apple M4 Max with `GOEXPERIMENT=simd`,
for a 60-frame noisy test clip encoded by aomenc. They were measured on a
busy machine, so treat them as rough.

| Decoder | 1 thread | All threads |
|---|---|---|
| dav1d (hand-written assembly) | 1.85 s | 0.85 s |
| **gav1n** | **2.34 s** | **1.81 s** |
| libaom `aomdec` (default settings) | 2.84 s | — |

Single-threaded, the decoder is faster than libaom and within about 25% of
dav1d. Multi-threaded scaling is the main thing left to improve.

The encoder is correct and complete but not yet competitive. At speed 6 it
is much slower than aomenc, and its files are about 60% larger for the same
PSNR. Closing that gap is the current focus.

## Command-line tools

```sh
go install github.com/taigrr/gav1n/cmd/gav1ndec@latest
go install github.com/taigrr/gav1n/cmd/gav1nenc@latest
```

```sh
gav1ndec -o out.y4m in.ivf               # .y4m or raw output; -threads N
gav1ndec -format annexb -o out.yuv in.obu
gav1ndec -oppoint 0 -all-layers in.ivf   # scalable streams
gav1ndec -largescale -anchors 4 in.ivf   # large-scale tile lists
gav1ndec -nograin in.ivf                 # skip film grain synthesis

gav1nenc -i in.y4m -o out.ivf -speed 6 -cq-level 32
gav1nenc -i in.y4m -o out.ivf -end-usage vbr -target-bitrate 2000 -passes 2
gav1nenc -i in.y4m -o out.ivf -end-usage cbr -target-bitrate 1000 -lag-in-frames 0
gav1nenc -i in.y4m -o out.ivf -tune ssim -film-grain -psnr
```

Encoder flags follow aomenc names where possible. Run either tool with `-h`
for the full list.

## Development

```sh
go vet ./...
go test ./...                                    # and again with GOEXPERIMENT=simd
go run ./internal/tools/fetchvectors             # download conformance vectors
go test -run TestConformance ./internal/decoder  # bit-exact against reference MD5s
GOEXPERIMENT=simd go test -p 2 -timeout 60m ./internal/encoder
```

- **Conformance vectors** are not checked in. `fetchvectors` downloads them
  into `testdata/vectors` (`-filter substr` picks a subset), and
  `GAV1N_VECTORS=substr` filters the test run. Official vectors are checked
  against their `.md5`; the generated streams in `testdata/gen` are checked
  against `aomdec`, which must be installed.
- **Timeouts:** the encoder suite needs more than the default 10 minutes, and
  over 40 minutes with `-race`.
- **Fuzzing:** `go test -fuzz FuzzDecode .` and `go test -fuzz FuzzEncode .`.
- **Randomized tool combinations:** `GAV1N_SOUP=N` for the encoder,
  `GAV1N_APISOUP=N` for the public API.
- **Debug builds:** `-tags gav1ndebug` for timelines and debug knobs,
  `-tags gav1ntrace` for entropy symbol tracing.

### Layout

| Path | Contents |
|---|---|
| `gav1n` (root) | Public decoder and encoder API |
| `ivf`, `obu` | IVF container, OBU splitting, Annex B conversion |
| `cmd/gav1ndec`, `cmd/gav1nenc` | Command-line tools |
| `internal/decoder` | Headers, tile syntax, reconstruction, threading |
| `internal/encoder` | GOP planning, rate control, RD search, bitstream packing |
| `internal/dsp/*` | Transforms, prediction, loop filters, CDEF, LR, film grain |
| `internal/entropy`, `internal/bitio` | Symbol coder, bit reader and writer |
| `internal/spec` | Tables generated from the specification |

## License

[0BSD](LICENSE). Use it for anything; no attribution required.
