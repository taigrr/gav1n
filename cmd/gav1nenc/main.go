// Command gav1nenc encodes a Y4M file to AV1 in an IVF container.
package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"github.com/taigrr/gav1n/internal/encoder"
	"io"
	"log"
	"math"
	"os"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/internal/y4m"
	"github.com/taigrr/gav1n/ivf"
)

type psnrState struct {
	dec     *gav1n.Decoder
	queue   []*gav1n.Frame
	sum     [4]float64
	n       int
	quiet   bool
	maxVal  float64
	nplanes int
}

func main() {
	log.SetFlags(0)
	in := flag.String("i", "", "input .y4m file")
	out := flag.String("o", "", "output .ivf file")
	speed := flag.Int("speed", 6, "speed preset 0..10 (5..10 with --rt)")
	rt := flag.Bool("rt", false, "real-time usage: low delay, non-RD mode decision (like aomenc --rt)")
	cq := flag.Int("cq-level", 32, "quantizer 0..63 for q/cq modes")
	crf := flag.Int("crf", -1, "alias for --cq-level with --end-usage=cq")
	endUsage := flag.String("end-usage", "q", "rate control: q, cq, vbr, cbr")
	bitrate := flag.Int("target-bitrate", 0, "target bitrate in kbps (vbr/cbr)")
	kf := flag.Int("kf-max-dist", 0, "maximum keyframe interval (0 = default)")
	limit := flag.Int("limit", 0, "stop after N frames (0 = all)")
	threads := flag.Int("threads", 0, "worker threads (0 = GOMAXPROCS)")
	lossless := flag.Bool("lossless", false, "lossless encoding")
	doPSNR := flag.Bool("psnr", false, "print per-frame and average PSNR")
	quiet := flag.Bool("q", false, "quiet")
	cpuprofile := flag.String("cpuprofile", "", "write CPU profile to file")
	gopSize := flag.Int("gop", 16, "hierarchical mini-GOP size (altref distance)")
	denoise := flag.Int("denoise-noise-level", 0, "denoise strength 0..50 (with --film-grain: 0 = 25)")
	grain := flag.Bool("film-grain", false, "estimate source noise and signal film grain")
	grainTable := flag.String("film-grain-table", "", "libaom film grain table to signal")
	errRes := flag.Bool("error-resilient", false, "error resilient inter frames")
	sframe := flag.Int("sframe-dist", 0, "S-frame interval (0 = off)")
	shortRefs := flag.Bool("short-refs", false, "use frame_refs_short_signaling")
	still := flag.Bool("still-picture", false, "encode a single still picture")
	reducedStill := flag.Bool("reduced-still-header", false, "still picture with reduced sequence header")
	noIntraBC := flag.Bool("disable-intrabc", false, "disable intra block copy")
	scal := flag.String("scalability-mode", "", "SVC structure: L1T2, L1T3, L2T1, L2T2, L3T3 (low delay)")
	resizeMode := flag.Int("resize-mode", 0, "frame resize: 0 off, 1 fixed, 2 random, 3 dynamic")
	resizeDenom := flag.Int("resize-denominator", 0, "resize denominator 8..16 (scale 8/denom)")
	resizeKFDenom := flag.Int("resize-kf-denominator", 0, "key frame resize denominator 8..16")
	srMode := flag.Int("superres-mode", 0, "superres: 0 off, 1 fixed, 2 qindex threshold")
	srDenom := flag.Int("superres-denominator", 0, "superres denominator 9..16")
	srQThresh := flag.Int("superres-qthresh", 0, "superres qindex threshold (mode 2)")
	timingInfo := flag.String("timing-info", "", "timing_info in the sequence header: constant, model (with decoder model)")
	level := flag.Int("level", 0, "Annex A level as major*10+minor (e.g. 51); 0 = automatic, 255 = maximum parameters")
	highTier := flag.Bool("high-tier", false, "signal seq_tier 1 (levels 4.0 and up)")
	displayDelay := flag.Bool("display-delay", false, "signal initial_display_delay")
	tileCols := flag.Int("tile-columns", 0, "log2 of tile columns")
	tileRows := flag.Int("tile-rows", 0, "log2 of tile rows")
	tileWidths := flag.String("tile-width", "", "comma separated tile widths in superblocks (non-uniform spacing)")
	tileHeights := flag.String("tile-height", "", "comma separated tile heights in superblocks")
	tileGroups := flag.Int("num-tile-groups", 0, "tile group OBUs per frame")
	frameIDs := flag.Bool("frame-ids", false, "signal frame id numbers")
	sbSize := flag.Int("sb-size", 64, "superblock size: 64 or 128")
	fwdKF := flag.Bool("enable-fwd-kf", false, "forward key frames")
	speedOv := flag.String("speed-overrides", "", "experiments: speed preset overrides key=value,... (internal speed features)")
	speedOvIntra := flag.String("intra-speed-overrides", "", "experiments: speed overrides for intra frames")
	annexb := flag.Bool("annexb", false, "write an Annex B bitstream (length-delimited temporal units, no IVF)")
	lag := flag.Int("lag-in-frames", -1, "0 selects low-delay coding (no frame reordering)")
	aqMode := flag.Int("aq-mode", 0, "adaptive quantization: 0 off, 1 variance, 2 complexity, 3 cyclic refresh, 4 TPL delta q")
	deltaLF := flag.Int("delta-lf", 0, "per-superblock loop filter deltas with delta q: 0 off, 1 single, 2 multi")
	qm := flag.Bool("qm", false, "enable quantizer matrices")
	tune := flag.String("tune", "psnr", "distortion metric to optimize: psnr, ssim")
	passes := flag.Int("passes", 1, "number of passes (1 or 2)")
	pass := flag.Int("pass", 0, "run only this pass of a 2-pass encode (1 or 2, with --fpf)")
	fpf := flag.String("fpf", "", "first-pass stats file")
	minQ := flag.Int("min-q", 0, "minimum quantizer 0..63")
	maxQ := flag.Int("max-q", 0, "maximum quantizer 0..63 (0 = 63)")
	bufInit := flag.Int("buf-initial-sz", 0, "CBR initial buffer size in ms (0 = 4000)")
	bufOpt := flag.Int("buf-optimal-sz", 0, "CBR optimal buffer size in ms (0 = 5000)")
	bufSz := flag.Int("buf-sz", 0, "CBR buffer size in ms (0 = 6000)")
	under := flag.Int("undershoot-pct", 0, "CBR undershoot percent (0 = 50)")
	over := flag.Int("overshoot-pct", 0, "CBR overshoot percent (0 = 50)")
	drop := flag.Int("drop-frame", 0, "CBR frame drop threshold percent (0 = off)")
	flag.Parse()
	if *cpuprofile != "" {
		pf, err := os.Create(*cpuprofile)
		if err != nil {
			log.Fatal(err)
		}
		pprof.StartCPUProfile(pf)
		defer pprof.StopCPUProfile()
	}
	args := flag.Args()
	if *in == "" && len(args) > 0 {
		*in, args = args[0], args[1:]
	}
	if *out == "" && len(args) > 0 {
		*out, args = args[0], args[1:]
	}
	if *in == "" || *out == "" || len(args) > 0 {
		log.Fatal("usage: gav1nenc [flags] -i input.y4m -o output.ivf")
	}

	opts := gav1n.EncoderOptions{
		Speed: *speed, Usage: usage(*rt), Quality: *cq, Lossless: *lossless,
		BitrateKbps: *bitrate, KeyframeInterval: *kf, Threads: *threads,
		GopSize: *gopSize, LowDelay: *lag == 0 || *gopSize == 1,
		DenoiseLevel: *denoise, FilmGrain: *grain, FilmGrainTable: *grainTable,
		ErrorResilient: *errRes, SwitchFrameInterval: *sframe, ShortRefs: *shortRefs,
		StillPicture: *still, ReducedStillHeader: *reducedStill, NoIntraBC: *noIntraBC,
		ResizeMode: gav1n.ResizeMode(*resizeMode), ResizeDenom: *resizeDenom, ResizeKFDenom: *resizeKFDenom,
		SuperresMode: gav1n.SuperresMode(*srMode), SuperresDenom: *srDenom, SuperresQThreshold: *srQThresh,
		AnnexB: *annexb,
	}
	if *speed == 0 {
		opts.Speed = 1
	}
	sm, err := gav1n.ParseScalabilityMode(*scal)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	opts.ScalabilityMode = sm
	switch *timingInfo {
	case "":
	case "constant":
		opts.TimingInfo = true
	case "model":
		opts.TimingInfo, opts.DecoderModel = true, true
	default:
		fmt.Fprintf(os.Stderr, "unknown -timing-info %q\n", *timingInfo)
		os.Exit(2)
	}
	opts.Level, opts.HighTier, opts.DisplayDelay = *level, *highTier, *displayDelay
	opts.TileColsLog2, opts.TileRowsLog2, opts.TileGroups, opts.FrameIDs = *tileCols, *tileRows, *tileGroups, *frameIDs
	opts.Superblock128, opts.ForwardKeyframes = *sbSize == 128, *fwdKF
	parseList := func(s string) []int {
		var out []int
		for _, f := range strings.Split(s, ",") {
			if f = strings.TrimSpace(f); f == "" {
				continue
			}
			v, err := strconv.Atoi(f)
			if err != nil || v <= 0 {
				fmt.Fprintf(os.Stderr, "bad tile size %q\n", f)
				os.Exit(2)
			}
			out = append(out, v)
		}
		return out
	}
	opts.TileWidthsSB, opts.TileHeightsSB = parseList(*tileWidths), parseList(*tileHeights)
	opts.AQMode, opts.DeltaLF, opts.QuantMatrix = gav1n.AQMode(*aqMode), *deltaLF, *qm
	switch *tune {
	case "psnr":
		opts.Tune = gav1n.TunePSNR
	case "ssim":
		opts.Tune = gav1n.TuneSSIM
	default:
		log.Fatalf("unknown --tune %q", *tune)
	}
	switch *endUsage {
	case "q":
		opts.RateControl = gav1n.RateCQP
	case "cq":
		opts.RateControl = gav1n.RateCRF
	case "vbr":
		opts.RateControl = gav1n.RateVBR
	case "cbr":
		opts.RateControl = gav1n.RateCBR
	default:
		log.Fatalf("unknown --end-usage %q", *endUsage)
	}
	if *crf >= 0 {
		opts.Quality = *crf
		if *endUsage == "q" {
			opts.RateControl = gav1n.RateCRF
		}
	}
	if opts.Quality == 0 && !*lossless {
		opts.Lossless = true
	}

	inf, err := os.Open(*in)
	if err != nil {
		log.Fatal(err)
	}
	defer inf.Close()
	yr, err := y4m.NewReader(bufio.NewReaderSize(inf, 1<<20))
	if err != nil {
		log.Fatal(err)
	}
	h := yr.Header
	if h.BitDepth != 8 && h.BitDepth != 10 && h.BitDepth != 12 {
		log.Fatalf("unsupported bit depth %d", h.BitDepth)
	}
	opts.Width, opts.Height, opts.BitDepth = h.Width, h.Height, h.BitDepth
	switch h.Chroma {
	case y4m.C420:
		opts.Format = gav1n.Chroma420
	case y4m.C422:
		opts.Format = gav1n.Chroma422
	case y4m.C444:
		opts.Format = gav1n.Chroma444
	case y4m.Mono:
		opts.Format = gav1n.Chroma400
	}
	opts.FrameRateNum, opts.FrameRateDen = h.FPSNum, h.FPSDen
	if opts.FrameRateNum <= 0 || opts.FrameRateDen <= 0 {
		opts.FrameRateNum, opts.FrameRateDen = 30, 1
	}
	opts.Color.FullRange = h.ColorRange == "FULL"

	opts.MinQuantizer, opts.MaxQuantizer = *minQ, *maxQ
	opts.BufferInitialMs, opts.BufferOptimalMs, opts.BufferSizeMs = *bufInit, *bufOpt, *bufSz
	opts.UndershootPct, opts.OvershootPct, opts.DropFrameThresh = *under, *over, *drop
	if *passes == 2 || *pass != 0 {
		if *pass == 2 {
			b, err := os.ReadFile(*fpf)
			if err != nil {
				log.Fatal(err)
			}
			opts.FirstPassStats = b
		} else {
			t0 := time.Now()
			opts.FirstPassStats = runFirstPass(*in, opts, *limit)
			if !*quiet {
				fmt.Fprintf(os.Stderr, "first pass: %.2fs\n", time.Since(t0).Seconds())
			}
			if *fpf != "" {
				if err := os.WriteFile(*fpf, opts.FirstPassStats, 0o644); err != nil {
					log.Fatal(err)
				}
			}
			if *pass == 1 {
				return
			}
		}
		opts.Pass = 2
	}
	encoder.CLISpeedOverrides, encoder.CLIIntraSpeedOverrides = *speedOv, *speedOvIntra
	enc, err := gav1n.NewEncoder(opts)
	if err != nil {
		log.Fatal(err)
	}
	defer enc.Close()

	of, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer of.Close()
	bw := bufio.NewWriterSize(of, 1<<20)
	var iw *ivf.Writer
	if !*annexb {
		iw, err = ivf.NewWriter(bw, ivf.Header{
			FourCC: [4]byte{'A', 'V', '0', '1'},
			Width:  uint16(h.Width), Height: uint16(h.Height),
			TimebaseDen: uint32(opts.FrameRateNum), TimebaseNum: uint32(opts.FrameRateDen),
		})
		if err != nil {
			log.Fatal(err)
		}
	}

	var ps *psnrState
	if *doPSNR {
		dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{})
		if err != nil {
			log.Fatal(err)
		}
		defer dec.Close()
		ps = &psnrState{dec: dec, quiet: *quiet, maxVal: float64(int(1)<<h.BitDepth - 1), nplanes: 3}
		if opts.Format == gav1n.Chroma400 {
			ps.nplanes = 1
		}
	}

	var totalBytes int64
	write := func(pkts []gav1n.Packet) {
		for _, p := range pkts {
			if iw != nil {
				err = iw.WriteFrame(p.PTS, p.Data)
			} else {
				_, err = bw.Write(p.Data)
			}
			if err != nil {
				log.Fatal(err)
			}
			totalBytes += int64(len(p.Data))
			if ps != nil {
				ps.feed(p.Data)
			}
		}
	}

	start := time.Now()
	var buf []byte
	n := 0
	for *limit == 0 || n < *limit {
		buf, err = yr.ReadFrame(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			log.Fatal(err)
		}
		f := frameFromY4M(h, opts.Format, buf)
		f.PTS = int64(n)
		if ps != nil {
			ps.queue = append(ps.queue, frameFromY4M(h, opts.Format, append([]byte(nil), buf...)))
		}
		pkts, err := enc.Encode(f)
		if err != nil {
			log.Fatalf("frame %d: %v", n, err)
		}
		write(pkts)
		n++
	}
	pkts, err := enc.Flush()
	if err != nil {
		log.Fatal(err)
	}
	write(pkts)
	if iw != nil {
		if err := iw.Close(); err != nil {
			log.Fatal(err)
		}
	}
	if err := bw.Flush(); err != nil {
		log.Fatal(err)
	}
	el := time.Since(start)
	if !*quiet {
		kbps := 0.0
		if n > 0 {
			kbps = float64(totalBytes) * 8 / 1000 / (float64(n) * float64(opts.FrameRateDen) / float64(opts.FrameRateNum))
		}
		fmt.Fprintf(os.Stderr, "%d frames, %d bytes, %.2f kb/s, %.2f fps\n",
			n, totalBytes, kbps, float64(n)/el.Seconds())
	}
	if ps != nil {
		ps.report()
	}
}

func frameFromY4M(h y4m.Header, format gav1n.ChromaFormat, buf []byte) *gav1n.Frame {
	f := &gav1n.Frame{Width: h.Width, Height: h.Height, BitDepth: h.BitDepth, Format: format}
	planes := h.Planes(buf)
	cw, ch := h.ChromaSize()
	np := f.NumPlanes()
	for p := 0; p < np; p++ {
		w, ht := h.Width, h.Height
		if p > 0 {
			w, ht = cw, ch
		}
		pl := &f.Planes[p]
		pl.Width, pl.Height, pl.Stride = w, ht, w
		if h.BitDepth == 8 {
			pl.Pix8 = planes[p]
		} else {
			src := planes[p]
			pl.Pix16 = make([]uint16, w*ht)
			for i := range pl.Pix16 {
				pl.Pix16[i] = binary.LittleEndian.Uint16(src[2*i:])
			}
		}
	}
	return f
}

func (s *psnrState) feed(tu []byte) {
	if err := s.dec.Decode(tu); err != nil {
		log.Fatalf("psnr decode: %v", err)
	}
	for {
		f, err := s.dec.NextFrame()
		if errors.Is(err, gav1n.ErrNeedMoreData) {
			return
		}
		if err != nil {
			log.Fatalf("psnr decode: %v", err)
		}
		if len(s.queue) == 0 {
			log.Fatal("psnr: decoder produced more frames than input")
		}
		src := s.queue[0]
		s.queue = s.queue[1:]
		var mse [4]float64
		var all, cnt float64
		for p := 0; p < s.nplanes; p++ {
			se, c := planeSSE(&src.Planes[p], &f.Planes[p], src.BitDepth)
			mse[p] = se / c
			all += se
			cnt += c
		}
		mse[3] = all / cnt
		var db [4]float64
		for i := range db {
			db[i] = toDB(mse[i], s.maxVal)
			s.sum[i] += db[i]
		}
		if !s.quiet {
			if s.nplanes == 1 {
				fmt.Printf("frame %4d PSNR Y %.3f\n", s.n, db[0])
			} else {
				fmt.Printf("frame %4d PSNR all %.3f Y %.3f U %.3f V %.3f\n", s.n, db[3], db[0], db[1], db[2])
			}
		}
		s.n++
		f.Release()
	}
}

func (s *psnrState) report() {
	if s.n == 0 {
		return
	}
	k := float64(s.n)
	if s.nplanes == 1 {
		fmt.Printf("average PSNR Y %.3f\n", s.sum[0]/k)
		return
	}
	fmt.Printf("average PSNR all %.3f Y %.3f U %.3f V %.3f\n", s.sum[3]/k, s.sum[0]/k, s.sum[1]/k, s.sum[2]/k)
}

func planeSSE(a, b *gav1n.Plane, bd int) (float64, float64) {
	var sse float64
	for y := 0; y < a.Height; y++ {
		for x := 0; x < a.Width; x++ {
			var d float64
			if bd == 8 {
				d = float64(int(a.Pix8[y*a.Stride+x]) - int(b.Pix8[y*b.Stride+x]))
			} else {
				d = float64(int(a.Pix16[y*a.Stride+x]) - int(b.Pix16[y*b.Stride+x]))
			}
			sse += d * d
		}
	}
	return sse, float64(a.Width * a.Height)
}

func toDB(mse, maxVal float64) float64 {
	if mse == 0 {
		return 100
	}
	return 10 * math.Log10(maxVal*maxVal/mse)
}

func usage(rt bool) gav1n.Usage {
	if rt {
		return gav1n.UsageRealtime
	}
	return gav1n.UsageGoodQuality
}
