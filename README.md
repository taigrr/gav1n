# gav1n

A pure-Go AV1 video decoder and encoder. No cgo, no assembly files: hot
paths use Go's `simd/archsimd` package (`GOEXPERIMENT=simd`) on amd64 (AVX2 /
AVX-512) and arm64 (NEON), with portable scalar fallbacks.

## Status

| Area | State |
|---|---|
| Decoder: profiles 0/1/2, 8/10/12-bit, 4:0:0 / 4:2:0 / 4:2:2 / 4:4:4 | Bit-exact with libaom on the tested conformance set |
| Tools: intra (all modes, CfL, palette, filter-intra, intrabc), inter (compound, wedge, diff-weighted, distance, inter-intra, OBMC, warped & global motion, scaled references), superres, deblocking, CDEF, loop restoration, film grain, segmentation, delta q/lf, quantizer matrices, multiple tiles | Implemented |
| Threading | Parallel tile decoding |
| Encoder | In progress: intra + single-reference inter, RD search, deblocking and CDEF search |

## Usage

```go
dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{})
if err != nil {
	log.Fatal(err)
}
defer dec.Close()

r, err := ivf.NewReader(file)
for {
	tu, err := r.Next()
	if err != nil {
		break
	}
	if err := dec.Decode(tu.Data); err != nil {
		log.Fatal(err)
	}
	for {
		f, err := dec.NextFrame()
		if errors.Is(err, gav1n.ErrNeedMoreData) {
			break
		}
		img := f.Image() // or use f.Planes directly
		_ = img
		f.Release()
	}
}
```

## Building with SIMD

```sh
GOEXPERIMENT=simd go build ./...
```

Without the experiment flag the scalar implementations are used; output is
identical.

## Testing

```sh
go test ./...
GOEXPERIMENT=simd go test ./...
```

Conformance tests compare every decoded frame against `aomdec` (which must be
on `PATH`) for the vectors in `testdata/vectors` and `testdata/gen`.
Reference outputs are cached in `testdata/ref`.

The AOM conformance vectors are not checked in; download the ones listed in
`testdata/vectors/list.txt` with:

```sh
go run ./internal/tools/fetchvectors            # all vectors
go run ./internal/tools/fetchvectors -filter b10 # a subset
```

## Layout

| Package | Purpose |
|---|---|
| `gav1n` | Public decoder and encoder API |
| `ivf`, `obu` | IVF container and OBU / Annex B utilities |
| `internal/decoder` | Bitstream parsing, mode info, MV prediction, reconstruction, post filters |
| `internal/dsp/*` | Transform, prediction and filter kernels (scalar + SIMD) |
| `internal/spec` | Constants and tables generated from the AV1 specification |
| `internal/entropy` | Arithmetic decoder / encoder |
| `cmd/gav1ndec`, `cmd/gav1nenc` | Command-line decoder and encoder |
