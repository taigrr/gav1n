// Package encoder implements the AV1 encoder core.
package encoder

import (
	"errors"
	"fmt"
	"runtime"
	"time"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/entropy"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Config configures an Encoder.
type Config struct {
	Width, Height int
	BitDepth      int
	SubX, SubY    int
	Mono          bool
	Speed         int
	// RTSpeed > 0 selects the real-time (non-RD) preset 5..10 instead of
	// the good-quality preset of Speed.
	RTSpeed int
	// QIndex is the base quantizer index (0..255) used for constant-q.
	QIndex                     int
	KeyInt                     int
	ColorRange                 int
	TileColsLog2, TileRowsLog2 int
	// TileWidthsSB/TileHeightsSB give explicit tile sizes in superblocks
	// (non-uniform tile spacing; repeated cyclically, clipped to the spec
	// limits). TileGroups > 1 splits each frame's tiles into that many tile
	// group OBUs after a frame header OBU.
	TileWidthsSB, TileHeightsSB []int
	TileGroups                  int
	// FrameIDs signals frame id numbers (frame_id_numbers_present_flag).
	FrameIDs bool
	// RateControl selects the rate control mode (RCCQP, RCCRF, RCVBR, RCCBR).
	RateControl int
	// BitrateKbps is the target bitrate for VBR/CBR.
	BitrateKbps int
	// FPSNum/FPSDen give the frame rate (used by VBR/CBR).
	FPSNum, FPSDen int
	// Threads bounds worker goroutines (0 = GOMAXPROCS).
	Threads int
	// Color description (written when ColorDescribed).
	// GopSize is the mini-GOP length for hierarchical (altref) coding;
	// 0 or 1 selects low-delay coding.
	GopSize int
	// Tune selects the distortion metric (TunePSNR, TuneSSIM).
	Tune int
	// KeepRecon records the reconstruction of every shown frame (tests).
	KeepRecon bool
	// AQMode selects adaptive quantization (AQNone, AQVariance, AQComplexity,
	// AQCyclic, AQDeltaQ).
	AQMode int
	// DeltaLF enables per-superblock loop filter deltas with delta q
	// (0 off, 1 single, 2 per edge/plane).
	DeltaLF int
	// QM enables quantizer matrices.
	QM                          bool
	ColorDescribed              bool
	Primaries, Transfer, Matrix int
	ChromaSamplePosition        int
	ToolConfig
	RCConfig
}

// Rate control modes.
const (
	RCCQP = iota
	RCCRF
	RCVBR
	RCCBR
)

// Packet is one coded temporal unit.
type Packet struct {
	Data     []byte
	PTS      int64
	Keyframe bool
}

// Picture is one input picture. Pix8 is used for 8-bit input, Pix16 otherwise.
type Picture struct {
	Pix8   [3][]uint8
	Pix16  [3][]uint16
	Stride [3]int
	// Metadata holds metadata OBU payloads (metadata_obu() including
	// trailing bits) sent in the temporal unit that shows this frame.
	Metadata [][]byte
}

// ErrConfig reports an invalid configuration.
var ErrConfig = errors.New("encoder: invalid configuration")

// Encoder produces AV1 temporal units.
type Encoder struct {
	cfg      Config
	seq      seqParams
	core     frameCore
	frameNum int
	screenOn bool // allow_screen_content_tools decided at the last key frame

	gop       gopState
	rcQ       func(key bool, layer int) int
	rc        *rateControl
	qDelta    int
	tplActive bool
	keyTPL    bool
	dpbRefs   [8]any
	cores     []frameCore
	spPlan    *speedCfg
	pipe      *jobPipe // cross-GOP job pipeline (pipeline.go), nil when off
	aqs       aqEncState
	tplMapCur *tplMap
	tplKeyMap *tplMap
	ext       encExt
	rcs       rcState
	svc       svcState
	sp        *speedCfg // speed preset (encoder-level decisions)
}

type frameCore interface {
	encode(pic *Picture, fp *frameParams) ([]byte, error)
	reconPlane(p int) ([]uint16, int, int)
	refReconPlane(ref any, p int) []uint16
	newRef() any
	setThreads(n int)
	setTokens(t chan struct{})
}

func (e *Encoder) newCoreSameType() frameCore { return e.newCoreFor(&e.cfg) }

// newCoreFor returns a core for cfg (which may differ from e.cfg, e.g. in
// width for superres).
func (e *Encoder) newCoreFor(cfg *Config) frameCore {
	if cfg.BitDepth == 8 {
		return newCore[uint8](e, cfg)
	}
	return newCore[uint16](e, cfg)
}

// New returns an encoder for cfg.
func New(cfg Config) (*Encoder, error) {
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 65536 || cfg.Height > 65536 {
		return nil, fmt.Errorf("%w: size %dx%d", ErrConfig, cfg.Width, cfg.Height)
	}
	switch cfg.BitDepth {
	case 8, 10, 12:
	default:
		return nil, fmt.Errorf("%w: bit depth %d", ErrConfig, cfg.BitDepth)
	}
	if cfg.QIndex < 0 || cfg.QIndex > 255 {
		return nil, fmt.Errorf("%w: qindex %d", ErrConfig, cfg.QIndex)
	}
	sl, tl, err := svcLayers(cfg.Scalability)
	if err != nil {
		return nil, err
	}
	if cfg.StillPicture || cfg.ReducedStillHeader {
		// a still picture is a single shown key frame: no layers
		sl, tl = 1, 1
	}
	if sl*tl > 1 {
		// layered streams use the low-delay structure
		cfg.GopSize = 1
	}
	if sl > 1 && (cfg.ResizeMode != 0 || cfg.SuperresMode != 0 || cfg.RateControl == RCVBR || cfg.RateControl == RCCBR || cfg.Pass != 0) {
		return nil, fmt.Errorf("%w: spatial layers with resize, superres or bitrate control", ErrConfig)
	}
	if cfg.Threads != 1 && cfg.TileColsLog2 == 0 && cfg.TileRowsLog2 == 0 {
		th := cfg.Threads
		if th <= 0 {
			th = runtime.GOMAXPROCS(0)
		}
		sbCols := (cfg.Width + 63) / 64
		sbRows := (cfg.Height + 63) / 64
		th = max(1, th/autoTileRowThreads)
		for (1 << uint(cfg.TileColsLog2+cfg.TileRowsLog2+1)) <= th {
			switch {
			case sbCols>>uint(cfg.TileColsLog2+1) >= 4:
				cfg.TileColsLog2++
			case sbRows>>uint(cfg.TileRowsLog2+1) >= 4:
				cfg.TileRowsLog2++
			default:
				th = 0
			}
		}
	}
	e := &Encoder{cfg: cfg}
	e.svc = svcState{spatial: sl, temporal: tl}
	s := &e.seq
	s.opIdc = e.svc.opIdc()
	s.width, s.height = cfg.Width, cfg.Height
	s.widthBits = bitsFor(cfg.Width)
	s.heightBits = bitsFor(cfg.Height)
	s.bitDepth = cfg.BitDepth
	s.mono = cfg.Mono
	s.subX, s.subY = cfg.SubX, cfg.SubY
	if cfg.Mono {
		s.subX, s.subY = 1, 1
	}
	s.numPlanes = 3
	if cfg.Mono {
		s.numPlanes = 1
	}
	switch {
	case cfg.BitDepth == 12 || (s.subX == 1 && s.subY == 0):
		s.profile = 2
	case s.subX == 0 && s.subY == 0 && !cfg.Mono:
		s.profile = 1
	default:
		s.profile = 0
	}
	if s.subX == 0 && s.subY == 1 {
		return nil, fmt.Errorf("%w: 4:4:0 subsampling", ErrConfig)
	}
	s.filterIntra = true
	s.intraEdge = true
	s.cdef = true
	s.restoration = true
	s.orderHint = true
	s.refFrameMvs = true
	sp := presetFor(&cfg)
	applySpeedOverrides(sp, CLISpeedOverrides)
	applySpeedOverrides(sp, cfg.SpeedOverrides)
	e.sp = sp
	s.masked = sp.compound && sp.compTypes
	s.jntComp = s.masked
	s.interIntra = sp.interIntra
	s.warped = true
	s.dualFilter = sp.dualFilterSearch && sp.interpSearch
	s.orderHintBits = 7
	s.colorRange = cfg.ColorRange
	s.colorDescribed = cfg.ColorDescribed
	s.primaries, s.transfer, s.matrix = cfg.Primaries, cfg.Transfer, cfg.Matrix
	s.samplePos = cfg.ChromaSamplePosition
	if err := e.setupTools(); err != nil {
		return nil, err
	}
	if err := e.setupRC(); err != nil {
		return nil, err
	}
	s.frameIDs = cfg.FrameIDs && !s.reducedStill
	s.forceSC, s.forceIntMv = cfg.SeqScreenContent, cfg.SeqIntegerMV
	e.setupLevel()
	if cfg.BitDepth == 8 {
		e.core = newCore[uint8](e, &e.cfg)
	} else {
		e.core = newCore[uint16](e, &e.cfg)
	}
	return e, nil
}

// SequenceHeader returns the sequence header OBU.
func (e *Encoder) SequenceHeader() []byte {
	return writeOBU(nil, obuSequenceHeader, e.seq.write())
}

// Recon returns the reconstructed plane p of the last frame as 16-bit
// samples with its visible width and height.
func (e *Encoder) Recon(p int) ([]uint16, int, int) { return e.core.reconPlane(p) }

func alignUp(v, a int) int { return (v + a - 1) &^ (a - 1) }

func newCore[P pixel.Pixel](e *Encoder, cfg *Config) *frameEnc[P] {
	fe := &frameEnc[P]{seq: &e.seq}
	fe.bitDepth = cfg.BitDepth
	fe.subX, fe.subY = e.seq.subX, e.seq.subY
	fe.numPlanes = e.seq.numPlanes
	fe.miCols = 2 * ((cfg.Width + 7) >> 3)
	fe.miRows = 2 * ((cfg.Height + 7) >> 3)
	fe.sbSize = spec.BLOCK_64X64
	fe.sbSize4 = 16
	fe.sbMask = 15
	if e.seq.use128 {
		fe.sbSize = spec.BLOCK_128X128
		fe.sbSize4 = 32
		fe.sbMask = 31
	}
	fe.spInter = presetFor(cfg)
	fe.spIntra = presetFor(cfg)
	if cfg.Speed >= 6 {
		// key frames are rare and expensive in bits: search them harder
		fe.spIntra.modePrune = max(fe.spIntra.modePrune, 4)
		fe.spIntra.txDepth = max(fe.spIntra.txDepth, 1)
	}
	for _, o := range []string{CLISpeedOverrides, cfg.SpeedOverrides} {
		applySpeedOverrides(fe.spInter, o)
		applySpeedOverrides(fe.spIntra, o)
	}
	applySpeedOverrides(fe.spIntra, CLIIntraSpeedOverrides)
	applySpeedOverrides(fe.spIntra, cfg.IntraSpeedOverrides)
	fe.sp = fe.spInter
	fe.threads = cfg.Threads
	fe.tune = cfg.Tune
	aw := alignUp(fe.miCols*4, 128)
	ah := alignUp(fe.miRows*4, 128)
	for p := 0; p < fe.numPlanes; p++ {
		sx, sy := fe.planeSub(p)
		fe.src[p] = newPlane[P](aw>>uint(sx), ah>>uint(sy))
		fe.rec[p] = newPlane[P](aw>>uint(sx), ah>>uint(sy))
		fe.visW[p] = (cfg.Width + sx) >> uint(sx)
		fe.visH[p] = (cfg.Height + sy) >> uint(sy)
	}
	fe.grid.mi = make([]miInfo, fe.miRows*fe.miCols)
	fe.grid.stride = fe.miCols
	fe.grid.miRows, fe.grid.miCols = fe.miRows, fe.miCols
	fe.cc.alloc(fe.miCols, fe.miRows)
	fe.acc.alloc(fe.miCols, fe.miRows)
	for i := range fe.part {
		fe.part[i] = make([]uint8, fe.miRows*fe.miCols)
	}
	fe.cdefStride = (fe.miCols + 15) >> 4
	return fe
}

func (fe *frameEnc[P]) loadSource(pic *Picture) error {
	for p := 0; p < fe.numPlanes; p++ {
		dst := &fe.src[p]
		vw, vh := fe.visW[p], fe.visH[p]
		st := pic.Stride[p]
		var z P
		_, is8 := any(z).(uint8)
		for y := 0; y < dst.h; y++ {
			sy := min(y, vh-1)
			row := dst.pix[y*dst.stride : y*dst.stride+dst.w]
			if is8 {
				if len(pic.Pix8[p]) < (vh-1)*st+vw {
					return fmt.Errorf("%w: plane %d too small", ErrConfig, p)
				}
				srow := pic.Pix8[p][sy*st : sy*st+vw]
				for x := range row {
					row[x] = P(srow[min(x, vw-1)])
				}
			} else {
				if len(pic.Pix16[p]) < (vh-1)*st+vw {
					return fmt.Errorf("%w: plane %d too small", ErrConfig, p)
				}
				srow := pic.Pix16[p][sy*st : sy*st+vw]
				for x := range row {
					row[x] = P(srow[min(x, vw-1)])
				}
			}
		}
	}
	return nil
}

func (fe *frameEnc[P]) reconPlane(p int) ([]uint16, int, int) {
	pb := &fe.rec[p]
	w, h := fe.visW[p], fe.visH[p]
	out := make([]uint16, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out[y*w+x] = uint16(pb.pix[y*pb.stride+x])
		}
	}
	return out, w, h
}

func (fe *frameEnc[P]) setupFrame(fp *frameParams) {
	fe.fp = fp
	fe.upW = fe.visW[0]
	if fp.superresDenom != 0 {
		fe.upW = fp.codedUpW(fe.seq)
	}
	fe.sp = fe.spInter
	if fp.frameIsIntra && fe.spIntra != nil {
		fe.sp = fe.spIntra
	}
	fe.setupAQ(fp)
	fe.qIdx = fp.baseQIdx
	fe.lossless = fp.codedLossless
	bdIdx := (fe.bitDepth - 8) >> 1
	dq := [3][2]int{{fp.dqYDc, 0}, {fp.dqUDc, fp.dqUAc}, {fp.dqVDc, fp.dqVAc}}
	for p := 0; p < 3; p++ {
		fe.dcQ[p] = int(spec.Dc_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][0], 0), 255)])
		fe.acQ[p] = int(spec.Ac_Qlookup[bdIdx][min(max(fe.qIdx+dq[p][1], 0), 255)])
	}
	fe.lambda = lambdaFor(fe.qIdx, fe.bitDepth)
	if fp.lambdaPct > 0 {
		fe.lambda = max(fe.lambda*int64(fp.lambdaPct)/100, 1)
	}
	fe.frameLambda = fe.lambda
	if fe.tune == TuneSSIM && !fe.lossless {
		buildSSIMMap(&fe.ssim, &fe.src[0], fe.miRows, fe.miCols, fe.bitDepth)
	} else {
		fe.ssim.factor = nil
	}
	fe.cfg = frameCfg{
		txModeSelect:   fp.txModeSelect && !fp.codedLossless,
		enableFilterIn: fe.seq.filterIntra,
		cdefBits:       fp.cdefBits,
		cdefEnabled:    fe.seq.cdef,
		lossless:       fp.codedLossless,
		subX:           fe.subX,
		subY:           fe.subY,
		numPlanes:      fe.numPlanes,
		use128:         fe.seq.use128,
	}
	fe.setupScreen(fp)
	if fp.codedLossless {
		fp.txModeSelect = false
	}
	fe.blocks = fe.blocks[:0]
	fe.txbs = fe.txbs[:0]
	fe.coefs = fe.coefs[:0]
	if fe.seq.cdef && len(fe.cdefIdx) == 0 {
		fe.cdefIdx = make([]int8, fe.cdefStride*((fe.miRows+15)>>4))
	}
}

func (fe *frameEnc[P]) frameCDF() CDFContext {
	var c CDFContext
	c.InitNonCoeff()
	c.InitCoeff(fe.qIdx)
	return c
}

func (fe *frameEnc[P]) setTile(fp *frameParams, tr, tc int) {
	fe.grid.tileRow0, fe.grid.tileRow1 = fp.miRowStarts[tr], fp.miRowStarts[tr+1]
	fe.grid.tileCol0, fe.grid.tileCol1 = fp.miColStarts[tc], fp.miColStarts[tc+1]
}

func (fe *frameEnc[P]) encode(pic *Picture, fp *frameParams) ([]byte, error) {
	if err := fe.loadSource(pic); err != nil {
		return nil, err
	}
	for i, r := range fp.refPics {
		if r == nil {
			fe.refs[i] = nil
			continue
		}
		fe.refs[i] = r.(*refPic[P])
	}
	if !fp.frameIsIntra {
		for _, i := range fp.refFrameIdx {
			<-fe.refs[i].done
		}
	}
	fe.setupFrame(fp)
	fe.stackUsed = 0
	fe.frameSeq++
	fp.tileLayout(fe.seq)
	frameCDF := fe.frameCDF()
	fe.setupRefs(fp, &frameCDF)
	fe.setupGlobalMotion(fp)

	// search
	t0 := time.Now()
	fe.searchTiles(fp, &frameCDF)
	fe.lambda = fe.frameLambda
	fe.finishAQSearch()
	t1 := time.Now()
	var t2 time.Time
	if fp.lst {
		// camera tiles are decoded without in-loop filtering (7.3.2)
		fp.lfLevel = [4]int{}
		fp.cdefDamping, fp.cdefBits = 3, 0
		fp.cdefY, fp.cdefUV = [8][2]int{}, [8][2]int{}
		fp.lrType = [3]int{}
		t2 = time.Now()
	} else {
		fe.pickLoopFilter()
		t2 = time.Now()
		fe.saveLRCur()
		fe.pickCdef()
		fe.pickLR()
	}
	t3 := time.Now()
	defer func() {
		if debugTiming {
			t4 := time.Now()
			stageTimes[0] += t1.Sub(t0)
			stageTimes[1] += t2.Sub(t1)
			stageTimes[2] += t3.Sub(t2)
			stageTimes[3] += t4.Sub(t3)
		}
	}()

	// pack
	w := bitio.NewWriter()
	fp.writeHeader(w, fe.seq)
	numTiles := fp.tileCols * fp.tileRows
	groups := min(max(fp.tileGroups, 1), numTiles)
	fp.tgs = fp.tgs[:0]
	var tiles [][]byte
	if groups > 1 {
		w.TrailingBits()
	} else {
		w.ByteAlign()
		if numTiles > 1 {
			w.Bit(0) // tile_start_and_end_present_flag
			w.ByteAlign()
		}
	}
	out := append([]byte(nil), w.Bytes()...)
	var enc entropy.Encoder
	cursor := 0
	var tileBuf []byte
	for tr := 0; tr < fp.tileRows; tr++ {
		for tc := 0; tc < fp.tileCols; tc++ {
			fe.setTile(fp, tr, tc)
			cdf := frameCDF
			enc.Init(fp.disableCDFUpd)
			fe.acc.clearAbove()
			tw := sbWriter[P]{fe: fe, s: sink{enc: &enc}, cdf: &cdf, cc: &fe.acc, cursor: cursor}
			for r := fe.grid.tileRow0; r < fe.grid.tileRow1; r += fe.sbSize4 {
				fe.acc.clearLeft()
				for c := fe.grid.tileCol0; c < fe.grid.tileCol1; c += fe.sbSize4 {
					tw.writeSB(r, c)
				}
			}
			cursor = tw.cursor
			if tr*fp.tileCols+tc == fp.ctxUpdateTile {
				fe.endCDF = cdf
			}
			tileBuf = enc.Finish(tileBuf[:0])
			if fp.lst {
				fp.lstTiles = append(fp.lstTiles, append([]byte(nil), tileBuf...))
			}
			if groups > 1 {
				tiles = append(tiles, append([]byte(nil), tileBuf...))
				continue
			}
			if tr*fp.tileCols+tc < numTiles-1 {
				sz := len(tileBuf) - 1
				for i := 0; i < fp.tileSizeBytes; i++ {
					out = append(out, byte(sz>>(8*uint(i))))
				}
			}
			out = append(out, tileBuf...)
		}
	}
	if fp.aq != nil {
		fe.resetBlockQuant()
	}
	fe.updateRefs(fp, &frameCDF)
	if groups > 1 {
		fp.tgs = tileGroups(fp, tiles, groups)
	}
	return out, nil
}

// tileGroups splits the coded tiles into groups tile_group_obu payloads
// (tile_start_and_end_present_flag = 1) of near-equal tile counts.
func tileGroups(fp *frameParams, tiles [][]byte, groups int) [][]byte {
	n := len(tiles)
	bits := fp.tileColsLog2 + fp.tileRowsLog2
	var out [][]byte
	for g := 0; g < groups; g++ {
		start, end := g*n/groups, (g+1)*n/groups-1
		w := bitio.NewWriter()
		w.Bit(1) // tile_start_and_end_present_flag
		w.F(start, bits)
		w.F(end, bits)
		w.ByteAlign()
		b := append([]byte(nil), w.Bytes()...)
		for t := start; t <= end; t++ {
			if t < end {
				sz := len(tiles[t]) - 1
				for i := 0; i < fp.tileSizeBytes; i++ {
					b = append(b, byte(sz>>(8*uint(i))))
				}
			}
			b = append(b, tiles[t]...)
		}
		out = append(out, b)
	}
	return out
}

// stageTimes accumulates search, deblock, cdef and pack time (debug).
var stageTimes [8]time.Duration

// StageTimes returns accumulated stage timings (GAV1N_TIMING with the
// gav1ndebug build tag).
func StageTimes() [8]time.Duration { return stageTimes }

// autoTileRowThreads is the number of row threads each automatic tile is
// sized for (row-MT supplies the remaining parallelism).
var autoTileRowThreads = 2

// CLISpeedOverrides / CLIIntraSpeedOverrides are applied to every encoder
// before Config.SpeedOverrides (set by gav1nenc -speed-overrides for
// experiments; the public API does not expose speed internals).
var CLISpeedOverrides, CLIIntraSpeedOverrides string
