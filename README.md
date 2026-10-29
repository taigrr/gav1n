# gav1n

A pure-Go AV1 video decoder and encoder. No cgo, no assembly files: hot
paths use Go's `simd/archsimd` package (`GOEXPERIMENT=simd`) on amd64
(AVX2 / AVX-512) and arm64 (NEON), with portable scalar fallbacks that
produce identical output.

```sh
go get github.com/taigrr/gav1n
```

## Features

### Decoder

- All profiles (Main, High, Professional), 8/10/12-bit, 4:0:0, 4:2:0,
  4:2:2 and 4:4:4.
- Every coding tool in the specification: all intra modes, CfL, palette,
  filter-intra, intra block copy; compound (average, distance, wedge,
  difference-weighted), inter-intra, OBMC, warped and global motion,
  scaled references; superres, deblocking, CDEF, loop restoration, film
  grain synthesis; segmentation, delta q/lf, quantizer matrices, tiles,
  switch frames, large-scale tile decoding.
- Scalability: operating point selection and all-layers output.
- Low-overhead (Section 5) and Annex B bitstreams, IVF container,
  metadata OBUs (HDR CLL/MDCV, ITU-T T.35, timecode, scalability).
- Multithreaded: tile-column parsing, frame pipelining and row-level
  in-loop filtering. Output does not depend on the thread count.
- Bit-exact with libaom on the AV1 conformance vectors.

### Encoder

- 8/10/12-bit, all chroma formats, speed presets 0..10, `Tune` PSNR/SSIM.
- Rate control: CQP, constrained quality (CRF), VBR, CBR (buffer model,
  frame dropping), two-pass; adaptive quantization (variance, complexity,
  cyclic refresh, TPL delta q).
- Hierarchical mini-GOPs with altrefs and temporal filtering, TPL,
  low-delay mode, forward key frames, S-frames, error resilience.
- Searched tools: partition/transform search, all intra tools (palette,
  CfL, filter-intra, intra block copy), compound and inter-intra modes,
  OBMC, warped and global motion, deblocking, CDEF and loop restoration
  search, segmentation, delta q/lf, quantizer matrices, superres, resize
  (fixed, random, dynamic), film grain estimation or libaom grain tables,
  lossless, 64x64 or 128x128 superblocks.
- Spatial/temporal scalability (SVC), large-scale-tile streams, still
  pictures / reduced still picture header, Annex B output, levels and tiers.
- Multithreaded (tiles, rows, CDEF/TF/TPL search, cross-GOP pipelining);
  the bitstream is byte-identical for any thread count.

## Decoding

```go
in, _ := os.Open("in.ivf")
r, err := ivf.NewReader(in)
if err != nil {
	log.Fatal(err)
}
dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{Threads: 0}) // 0 = all CPUs
if err != nil {
	log.Fatal(err)
}
defer dec.Close()

drain := func() {
	for {
		fr, err := dec.NextFrame()
		if errors.Is(err, gav1n.ErrNeedMoreData) {
			return // feed more data, or Flush at end of stream
		}
		if err != nil {
			log.Fatal(err)
		}
		img := fr.Image() // *image.YCbCr for 8-bit; or use fr.Planes
		_ = img
		fr.Release() // frames are pooled
	}
}
for {
	tu, err := r.Next()
	if err == io.EOF {
		break
	} else if err != nil {
		log.Fatal(err)
	}
	if err := dec.DecodePTS(tu.Data, tu.Timestamp); err != nil {
		log.Fatal(err)
	}
	drain()
}
if err := dec.Flush(); err != nil { // wait for in-flight frames
	log.Fatal(err)
}
drain()
```

## Encoding

```go
enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{
	Width: 1280, Height: 720, Speed: 6, Quality: 32,
})
if err != nil {
	log.Fatal(err)
}
defer enc.Close()
w, err := ivf.NewWriter(out, ivf.Header{FourCC: [4]byte{'A', 'V', '0', '1'},
	Width: 1280, Height: 720, TimebaseDen: 30, TimebaseNum: 1})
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
for _, frame := range frames { // *gav1n.Frame with Planes filled in
	pks, err := enc.Encode(frame)
	if err != nil {
		log.Fatal(err)
	}
	write(pks)
}
pks, err := enc.Flush() // frames are delayed by the mini-GOP
if err != nil {
	log.Fatal(err)
}
write(pks)
```

`EncoderOptions.LowDelay` disables frame reordering. See `examples_test.go`
and the package documentation for runnable examples and the full option
set. The `ivf` and `obu` packages (IVF reading/writing, OBU splitting,
Annex B conversion) are usable on their own.

## SIMD

Build with `GOEXPERIMENT=simd` to enable the vector kernels:

```sh
GOEXPERIMENT=simd go build ./...
```

Without it everything builds and runs with scalar code. Output is
identical either way; only speed differs.

## Performance status

- Decoder: about 17 fps single-threaded and about 80 fps with 4 threads on
  1080p 8-bit synthetic content (Apple M-series, `GOEXPERIMENT=simd`).
  Slower than dav1d or libaom with their hand-written assembly.
- Encoder: correct and full-featured but substantially slower than libaom
  at comparable presets. An earlier measurement put speed 6 at 12-18x
  slower than aomenc; it has improved since but has not been re-measured.
  Speeds 7..10 trade compression for throughput.

## Command-line tools

```sh
go install github.com/taigrr/gav1n/cmd/gav1ndec@latest github.com/taigrr/gav1n/cmd/gav1nenc@latest

gav1ndec -o out.y4m in.ivf              # .y4m or raw output; -threads N
gav1ndec -format annexb -o out.yuv in.obu
gav1ndec -oppoint 0 -all-layers in.ivf  # scalable streams
gav1ndec -largescale -anchors 4 in.ivf  # large-scale tile lists
gav1ndec -nograin in.ivf                # skip film grain synthesis

gav1nenc -i in.y4m -o out.ivf -speed 6 -cq-level 32
gav1nenc -i in.y4m -o out.ivf -end-usage vbr -target-bitrate 2000 -passes 2
gav1nenc -i in.y4m -o out.ivf -end-usage cbr -target-bitrate 1000 -lag-in-frames 0
gav1nenc -i in.y4m -o out.ivf -tune ssim -film-grain -psnr
```

Run either tool with `-h` for all flags; encoder flag names follow aomenc
where possible.

## Testing

```sh
go vet ./...
go test ./...                                    # also with GOEXPERIMENT=simd
go test -run TestConformance ./internal/decoder  # bit-exact vs reference MD5s
GOEXPERIMENT=simd go test -p 2 -timeout 60m ./internal/encoder
```

- Conformance vectors are not checked in; `go run ./internal/tools/fetchvectors`
  (optionally `-filter substr`) downloads them into `testdata/vectors`.
  Expected output comes from the `.md5` files; `aomdec` is optional and
  only used for vectors without one. `GAV1N_VECTORS=substr` filters.
- The encoder suite needs more than the default 10-minute timeout; with
  `-race` the determinism tests need `-timeout` above 40 minutes.
- Fuzzing: `go test -fuzz FuzzDecode ./internal/decoder`,
  `go test -fuzz FuzzEncode ./internal/encoder`.
- Randomized tool-combination tests: `GAV1N_SOUP=N`, `GAV1N_SOUP_SEED`,
  `GAV1N_SOUP_LONG=1` (encoder), `GAV1N_APISOUP=N` (public API).
- Debug builds: `-tags gav1ndebug` (timelines, debug env knobs),
  `-tags gav1ntrace` (entropy symbol tracing).

## Layout

| Path | Contents |
|---|---|
| `gav1n` (root) | Public decoder and encoder API |
| `ivf`, `obu` | IVF container, OBU splitting and Annex B conversion |
| `cmd/gav1ndec`, `cmd/gav1nenc` | Command-line tools |
| `internal/decoder` | OBU/header parsing, tile syntax, reconstruction, threading |
| `internal/encoder` | GOP structure, rate control, RD search, bitstream packing |
| `internal/dsp/*` | Transforms, intra/inter prediction, loop filters, CDEF, LR, film grain |
| `internal/entropy`, `internal/bitio` | Symbol coder, bit reader/writer |
| `internal/spec` | Tables generated from the specification (`go run ./internal/tools/specgen`) |
| `internal/conformance`, `internal/y4m`, `internal/tools` | MD5 conformance helper, Y4M I/O, generators |
