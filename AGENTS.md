# gav1n — agent conventions

Pure-Go (no cgo, no hand-written .s) AV1 decoder + encoder, full spec
compliance (all profiles, 8/10/12-bit, 4:0:0/4:2:0/4:2:2/4:4:4), with
`simd/archsimd` fast paths. Go 1.27.3, module `github.com/taigrr/gav1n`.

## References (local)

- Spec markdown: `/tmp/ref/av1-spec` (08.decoding.process.md is authoritative).
- dav1d: `/tmp/ref/dav1d`, libaom: `/tmp/ref/aom`.
- Binaries for oracles: `aomdec`, `aomenc`, `dav1d`, `ffmpeg`.
- Conformance vectors: `testdata/vectors/*.ivf` (+ `.md5`), source
  `https://storage.googleapis.com/aom-test-data/<name>`.

## Layout

| Package | Owns (spec section) |
|---|---|
| `internal/spec` | generated constants/tables (`go run ./internal/tools/specgen`). Never edit `*_gen.go`. |
| `internal/bitio` | f(n)/uvlc/le/leb128/su/ns |
| `internal/entropy` | symbol decoder/encoder (8.2). CDFs stored **inverted** (32768-v), count at index N. |
| `internal/pixel` | `Pixel` constraint (`~uint8|~uint16`), `Plane[P]`. |
| `internal/dsp/itx` | inverse transforms + dequant-free 2D (7.13) |
| `internal/dsp/ipred` | intra prediction, edge filter/upsample, CfL, palette, filter-intra (7.11.2, 7.11.4, 7.11.5) |
| `internal/dsp/mc` | inter prediction kernels: subpel filters, scaled MC, warp, OBMC/mask blends, wedge masks, distance weights (7.11.3) |
| `internal/dsp/lf` | deblocking loop filter kernels (7.14) |
| `internal/dsp/cdef` | CDEF direction + filter (7.15) |
| `internal/dsp/lr` | super-res upscale (7.16), Wiener + self-guided (7.17) |
| `internal/dsp/fg` | film grain synthesis (7.18.3) |
| `internal/decoder` | OBU/headers, tile syntax, mode info, MV prediction, orchestration |
| `internal/encoder` | GOP planning, rate control, RD search, bitstream packing |
| `internal/conformance` | `.md5` reference checks for conformance vectors |
| `internal/y4m` | Y4M reader/writer for the CLIs and tests |
| `internal/tools` | specgen, fetchvectors, genvectors, decbench |
| root `gav1n` | public API |

## Public API surface (root package `gav1n` + `ivf`, `obu`)

Everything else stays under `internal/`. Sketch of the exports (see godoc
for the full current surface; `TestDocCoverage` in doc_test.go fails on any
undocumented exported identifier in root, ivf and obu, and
examples_test.go holds runnable Examples):

```go
// decoding
type DecoderOptions struct { Threads int; OperatingPoint int; AllLayers bool; ApplyGrain bool /*default true*/ }
func NewDecoder(opts DecoderOptions) (*Decoder, error)
func (d *Decoder) Decode(tu []byte) error            // one temporal unit (or any OBU chunk)
func (d *Decoder) NextFrame() (*Frame, error)        // ErrNeedMoreData when drained
func (d *Decoder) Flush() ; func (d *Decoder) Close() error
func (d *Decoder) SequenceInfo() *SequenceInfo
// frames: pooled, ref-counted; caller calls Release()
type Frame struct {
    Width, Height, BitDepth int; Format ChromaFormat // 400/420/422/444
    Planes [3]Plane                                 // Plane{Pix8 []byte | Pix16 []uint16; Stride}
    Color ColorInfo; FilmGrainApplied bool; PTS int64; Metadata []Metadata
}
func (f *Frame) Image() image.Image   // *image.YCbCr for 8-bit, YCbCr16-ish type otherwise
func (f *Frame) Release()
func NewFrame(w, h, bitDepth int, f ChromaFormat) (*Frame, error); func FrameFromImage(image.Image) (*Frame, error)
// encoding
type EncoderOptions struct { Width, Height, BitDepth int; Format ChromaFormat; Speed int /*0..10*/;
    RateControl RateControl /*CQP/CRF/VBR/CBR*/; Quality, BitrateKbps int; KeyframeInterval int; Threads int; Tune Tune }
func NewEncoder(o EncoderOptions) (*Encoder, error)
func (e *Encoder) Encode(f *Frame) ([]Packet, error) ; func (e *Encoder) Flush() ([]Packet, error)
// sentinels
var ErrInvalidBitstream, ErrUnsupported, ErrNeedMoreData, ErrClosed error
```

Sub-packages `ivf` (Reader/Writer) and `obu` (Split, Annex B <-> low-overhead
conversion) are public since they are useful standalone. Do not export spec
state, CDFs, or DSP kernels.

## DSP rules

- Kernels are generic over `P pixel.Pixel`, take `(dst []P, stride int, ...)`
  plus explicit `bitDepth int`. No global state, no allocations in hot paths
  (use caller-provided scratch or fixed-size stack arrays).
- Every package has a **scalar reference** that is a literal transcription
  of the spec pseudo-code (`ref_test.go` or `ref.go`), and the optimized
  implementation must be bit-exact against it in randomized tests over all
  sizes / bit depths / modes. Add benchmarks.
- SIMD: files `*_amd64.go` / `*_arm64.go` using `simd/archsimd` (built with
  `GOEXPERIMENT=simd`); the scalar path lives in a file with build tag
  `!goexperiment.simd || !(amd64 || arm64)` style fallback so `go build`
  without the experiment always works. Gate amd64 on `archsimd.X86.AVX2()` etc.
- Spec names may be kept in comments; Go identifiers are idiomatic camelCase.
- Run `go vet ./...` and `go test ./...` (and with `GOEXPERIMENT=simd`) before
  declaring done. Do not commit; do not touch packages you do not own.

## Status / workflow notes (lead)

- Decoder is bit-exact vs libaom on all vectors in testdata (run
  `go test ./internal/decoder -run TestConformance`; filter with
  `GAV1N_VECTORS=substr`). Always keep this green. Expected output comes
  from the vector's `.md5` (internal/conformance); aomdec is only used when
  no md5 exists. Vectors are fetched with `go run ./internal/tools/fetchvectors`.
- Test commands and timeouts:
  - encoder suite: `GOEXPERIMENT=simd go test -p 2 -timeout 60m ./internal/encoder`
    (exceeds the default 10m); `-race` determinism tests need `-timeout` > 40m.
  - fuzz: `FuzzDecode`, `FuzzEncode` (root package: `go test -fuzz FuzzDecode .`).
  - randomized tool soups: `GAV1N_SOUP=n`, `GAV1N_SOUP_SEED`, `GAV1N_SOUP_LONG=1`
    (encoder, soup_test.go; `GAV1N_BISECT=seed` bisects a failing case);
    `GAV1N_APISOUP=n` / `GAV1N_APISOUP_SEED` (root apisoup_test.go).
  - build tags: `gav1ndebug` (decoder timeline, encoder debug env knobs in
    debug_on.go), `gav1ntrace` (symbol tracing). Production builds read no
    environment variables.
- Measuring speed: the machine is shared, wall time is noisy (±30%). Compare
  A/B by instructions retired (`/usr/bin/time -l`, min of several runs) and
  check output identity (`cmp`) at 1 and many threads.
- Bench streams live in /tmp/bench (regenerate with aomenc from
  `ffmpeg -f lavfi -i "testsrc2=size=1920x1080:rate=30,noise=alls=12:allf=t"`):
  `GOEXPERIMENT=simd go build -o /tmp/gav1ndec ./cmd/gav1ndec && /tmp/gav1ndec [-cpuprofile p] [-o out.yuv] in.ivf`;
  compare `cmp` against `aomdec --rawvideo -o ref.yuv in.ivf`.
- Debugging divergences: a patched libaom is built in /tmp/aombuild
  (`AOM_SYMTRACE=1 /tmp/aombuild/aomdec in.ivf -o /dev/null --rawvideo 2>aom.sym`
  prints every symbol `S value rng cICDF0`); ours:
  `GAV1N_SYMTRACE=/tmp/my.sym GAV1N_DUMP_IN=in.ivf GAV1N_DUMP_OUT=/tmp/x.yuv go test ./internal/decoder -run TestDump`
  then diff line by line. `/tmp/aombuild/examples/inspect in.ivf -A` dumps
  libaom mode info as JSON. `GAV1N_SKIP=bitmask` (1 deblock, 2 cdef, 4 lr)
  vs `dav1d --inloopfilters` isolates filter stages. `GAV1N_HDRTRACE=1` dumps headers.
- Frames are pooled and refcounted (internal/decoder/pool.go). Allocate with
  d.allocFrame; never keep a frame buffer across frames yourself.
- Threading (internal/decoder/frametask.go, pipeline.go, record.go):
  frames run as tasks on worker Decoder copies (snapshot of ref slots at
  header time). Each frame is two-pass: per-tile-column parse goroutines
  record mode info + dequantized coefficients (tileRecord), the frame worker
  replays them per SB row (reconSBRow) and runs deblock/CDEF/LR row by row,
  publishing finished luma rows (task.publishRows). Dependent frames wait on
  `task.miDone` (CDFs, motion field, segment ids) and on reference rows
  (`waitRef` in recon.go). Superres frames use the whole-frame fallback.
  Parsing must never depend on reconstructed pixels.
- Symbol tracing requires `-tags gav1ntrace` (entropy.Trace is compiled out otherwise).

## Encoder architecture

- `gop.go` plans mini-GOPs (hierarchical altrefs, low delay, forward KF,
  S-frames, SVC layers); `pipeline.go` runs GOPs as a job pipeline so
  look-ahead work (first pass, temporal filter, TPL) of the next GOP
  overlaps coding of the current one. Output must be byte-identical for
  any thread count (determinism_test.go, pipeline_test.go).
- Each frame is coded by a core sized for its coded resolution (per-size
  core pool; superres/resize/scaled refs in scaledref.go, resize.go).
  Rate control lives in ratectl*.go (CQP/CQ/VBR/CBR, two-pass via firstpass.go).
- Speed presets are `speedCfg` (search.go) built per speed and per frame
  type (intra vs inter); partprune.go holds speed>=6 pruning. Public
  overrides come through `Config.SpeedOverrides` / `-speed-overrides`;
  `GAV1N_SP` applies the same syntax in tests only (env_test.go), and
  `speedTweak` lets individual tests force a feature.
- Post filters: deblock (loopfilter.go), CDEF search (cdefsearch.go), LR
  search (lr*.go), all parallelized over rows/units.

## Encoder goals

- Full spec coverage: every coding tool the bitstream allows must be
  searchable by the encoder (LR, warped/global motion, OBMC, all compound
  types, inter-intra, segmentation/delta-q/delta-lf, film grain, superres,
  intra block copy, quantizer matrices, switch frames), plus `Tune`
  (PSNR, SSIM via per-block lambda scaling in `internal/encoder/tune.go`).
- Order of work: make it correct (decodes bit-exact with our decoder and
  aomdec, deterministic for any thread count), then make it fast. Target is
  libaom-level speed and BD-rate at matching presets, GC aside, using
  `simd/archsimd` wherever a kernel is hot.
- Measuring SSIM tuning: BD-rate on SSIM dB from ffmpeg's `ssim` filter;
  libaom `--tune=ssim` reference is about -4% on natural content.
