package gav1n

import (
	"fmt"
	"strings"

	"github.com/taigrr/gav1n/obu"

	"github.com/taigrr/gav1n/internal/encoder"
)

// RateControl selects the encoder rate control mode.
type RateControl int

// Rate control modes.
const (
	// RateCQP encodes every frame at a constant quantizer.
	RateCQP RateControl = iota
	// RateCRF targets constant perceptual quality.
	RateCRF
	// RateVBR targets an average bitrate.
	RateVBR
	// RateCBR targets a constant bitrate.
	RateCBR
)

// Tune selects the distortion metric the encoder optimizes for.
type Tune int

// Tuning modes.
const (
	TunePSNR Tune = iota
	TuneSSIM
)

// Usage selects the encoder's search strategy.
type Usage int

// Usage modes.
const (
	// UsageGoodQuality runs the rate-distortion search at Speed 1..10.
	UsageGoodQuality Usage = iota
	// UsageRealtime codes low delay without look-ahead using variance
	// based partitioning and model-RD mode decision, like aomenc --rt;
	// Speed is 5..10 (0 = 7).
	UsageRealtime
)

// AQMode selects adaptive quantization.
type AQMode int

// Adaptive quantization modes (libaom aq-mode / deltaq-mode equivalents).
const (
	AQNone       AQMode = iota
	AQVariance          // segments by block variance (aq-mode=1)
	AQComplexity        // low-complexity superblock boost on anchors (aq-mode=2)
	AQCyclic            // cyclic refresh, intended for CBR (aq-mode=3)
	AQDeltaQ            // TPL-driven per-superblock delta q (deltaq-mode=1)
)

// EncoderOptions configures an Encoder.
type EncoderOptions struct {
	Width, Height int
	// BitDepth is 8, 10 or 12 (0 = 8).
	BitDepth int
	Format   ChromaFormat
	// Speed trades quality for speed, 1 (slowest) .. 10 (fastest);
	// 0 selects the default (6, or 7 for UsageRealtime).
	Speed int
	// Usage selects good-quality (default) or real-time encoding.
	Usage Usage
	// RateControl selects the rate control mode.
	RateControl RateControl
	// Quality is the quantizer for CQP/CRF, 0..63 as in aomenc --cq-level
	// (0 = default 32 unless Lossless).
	Quality int
	// Lossless forces lossless coding (qindex 0).
	Lossless bool
	// BitrateKbps is the target bitrate for VBR/CBR.
	BitrateKbps int
	// KeyframeInterval is the maximum distance between keyframes (0 = 9999).
	KeyframeInterval int
	// Threads bounds worker goroutines (0 = GOMAXPROCS).
	Threads int
	// Tune selects the metric the encoder optimizes: TunePSNR (default) or
	// TuneSSIM, which shifts bits from textured to flat regions.
	Tune Tune
	// AQMode selects adaptive quantization (default AQNone).
	AQMode AQMode
	// DeltaLF adds per-superblock loop filter deltas to delta q coding
	// (0 off, 1 one delta, 2 per plane/direction).
	DeltaLF int
	// QuantMatrix enables quantizer matrices.
	QuantMatrix bool
	// DenoiseLevel (0..50) denoises the input before coding (25 removes
	// the estimated noise). FilmGrain estimates the input noise and signals
	// film grain so that decoders resynthesise it; FilmGrainTable instead
	// signals the parameters of a libaom-format film grain table file.
	DenoiseLevel   int
	FilmGrain      bool
	FilmGrainTable string
	// ErrorResilient codes inter frames in error resilient mode;
	// SwitchFrameInterval > 0 inserts an S-frame every n frames (low-delay
	// only); ShortRefs uses frame_refs_short_signaling.
	ErrorResilient      bool
	SwitchFrameInterval int
	ShortRefs           bool
	// StillPicture encodes a single still picture (ReducedStillHeader uses
	// the reduced still picture sequence header).
	StillPicture       bool
	ReducedStillHeader bool
	// NoIntraBC disables intra block copy for screen content.
	NoIntraBC bool
	// ScalabilityMode selects a layered (SVC) structure. Streams carry one
	// operating point per decodable layer prefix (DecoderOptions.
	// OperatingPoint 0 = all layers, the highest spatial layer is output;
	// AllLayers outputs every spatial layer). Spatial layers code each
	// input frame at 1/2 (and 1/4) size first and predict the larger layers
	// from it through scaled references; they need constant-quality coding
	// and no resize/superres.
	ScalabilityMode ScalabilityMode
	// TileColsLog2/TileRowsLog2 force a tile layout (0 = automatic).
	TileColsLog2, TileRowsLog2 int
	// TileWidthsSB/TileHeightsSB give explicit (non-uniform) tile sizes in
	// superblocks, repeated cyclically; TileGroups > 1 sends each frame's
	// tiles in that many tile group OBUs.
	TileWidthsSB, TileHeightsSB []int
	TileGroups                  int
	// FrameIDs signals frame id numbers (frame_id_numbers_present_flag).
	FrameIDs bool
	// Superblock128 uses 128x128 superblocks. ForwardKeyframes codes key
	// frames as hidden anchors of the preceding mini-GOP, shown later with
	// show_existing_frame.
	Superblock128    bool
	ForwardKeyframes bool
	// ResizeMode codes frames at a reduced resolution (other frames refer
	// to them through scaled prediction): ResizeNone, ResizeFixed (every
	// frame scaled by 8/ResizeDenom, key frames by 8/ResizeKFDenom),
	// ResizeRandom (testing) or ResizeDynamic (driven by rate control).
	// Denominators are 8..16 (0 = 16 for ResizeFixed).
	ResizeMode    ResizeMode
	ResizeDenom   int
	ResizeKFDenom int
	// SuperresMode codes frames at a reduced width that the decoder
	// upscales before loop restoration: SuperresNone, SuperresFixed
	// (SuperresDenom 9..16, 0 = 16) or SuperresQThresh (frames with a
	// qindex above SuperresQThreshold, 0 = 128, are downscaled more the
	// higher the qindex).
	SuperresMode       SuperresMode
	SuperresDenom      int
	SuperresQThreshold int
	// Level forces the Annex A level as major*10+minor (e.g. 51 for 5.1;
	// LevelMax for the maximum parameters level). 0 picks the smallest
	// level whose limits hold for the size, frame rate, tiles and target
	// bitrate. HighTier signals seq_tier 1 (levels 4.0 and up).
	Level    int
	HighTier bool
	// TimingInfo writes timing_info (constant frame rate); DecoderModel
	// also writes decoder_model_info with per operating point buffer
	// delays; DisplayDelay signals initial_display_delay.
	TimingInfo, DecoderModel, DisplayDelay bool
	// AnnexB makes packets Annex B length-delimited temporal units
	// (temporal_unit(sz)) instead of low-overhead OBU sequences.
	AnnexB bool
	// Metadata is sent in every key frame temporal unit (stream-level
	// metadata such as HDR mastering display / content light level).
	// Per-frame metadata goes in Frame.Metadata.
	Metadata []Metadata
	// FrameRateNum/FrameRateDen give the frame rate (default 30/1).
	FrameRateNum, FrameRateDen int
	// Color is written into the sequence header when any field is non-zero.
	Color ColorInfo
	// GopSize is the hierarchical mini-GOP length (frames between altrefs);
	// 0 selects the default (16). LowDelay disables frame reordering.
	GopSize  int
	LowDelay bool
	// MinQuantizer/MaxQuantizer bound the quantizer, 0..63 as in aomenc
	// --min-q/--max-q (MaxQuantizer 0 = 63).
	MinQuantizer, MaxQuantizer int
	// CBR buffer model in milliseconds (0 = aomenc defaults 4000/5000/6000).
	BufferInitialMs, BufferOptimalMs, BufferSizeMs int
	// UndershootPct/OvershootPct bound CBR target adjustments (0 = 50).
	UndershootPct, OvershootPct int
	// DropFrameThresh lets low-delay CBR drop frames while the buffer is
	// below this percentage of its optimal level (0 = never drop).
	DropFrameThresh int
	// Pass selects two-pass encoding: 0 encodes in a single pass, 1 only
	// collects first-pass statistics (Encode returns no packets; read them
	// with Encoder.FirstPassStats after Flush), 2 encodes using
	// FirstPassStats from a pass-1 run over the same input.
	Pass           int
	FirstPassStats []byte
}

// Packet is one coded temporal unit.
type Packet struct {
	Data     []byte
	PTS      int64
	Keyframe bool
}

// Encoder encodes frames into AV1 temporal units.
type Encoder struct {
	opts   EncoderOptions
	enc    *encoder.Encoder
	closed bool
}

var quantizerToQIndex = [64]int{
	0, 4, 8, 12, 16, 20, 24, 28, 32, 36, 40, 44, 48,
	52, 56, 60, 64, 68, 72, 76, 80, 84, 88, 92, 96, 100,
	104, 108, 112, 116, 120, 124, 128, 132, 136, 140, 144, 148, 152,
	156, 160, 164, 168, 172, 176, 180, 184, 188, 192, 196, 200, 204,
	208, 212, 216, 220, 224, 228, 232, 236, 240, 244, 249, 255,
}

// QualityToQIndex maps an aomenc-style quantizer (0..63) to a qindex (0..255).
func QualityToQIndex(q int) int {
	return quantizerToQIndex[max(0, min(63, q))]
}

// NewEncoder returns an encoder configured by o.
func NewEncoder(o EncoderOptions) (*Encoder, error) {
	if o.BitDepth == 0 {
		o.BitDepth = 8
	}
	if o.Usage != UsageGoodQuality && o.Usage != UsageRealtime {
		return nil, fmt.Errorf("%w: usage %d", encoder.ErrConfig, o.Usage)
	}
	if o.Speed == 0 {
		o.Speed = 6
		if o.Usage == UsageRealtime {
			o.Speed = 7
		}
	}
	if o.Speed < 0 || o.Speed > 10 || (o.Usage == UsageRealtime && o.Speed < 5) {
		return nil, fmt.Errorf("%w: speed %d", encoder.ErrConfig, o.Speed)
	}
	if o.Quality == 0 && !o.Lossless {
		o.Quality = 32
	}
	if o.Quality < 0 || o.Quality > 63 {
		return nil, fmt.Errorf("%w: quality %d", encoder.ErrConfig, o.Quality)
	}
	if o.KeyframeInterval <= 0 {
		o.KeyframeInterval = 9999
	}
	if o.FrameRateNum <= 0 || o.FrameRateDen <= 0 {
		o.FrameRateNum, o.FrameRateDen = 30, 1
	}
	if o.Format < Chroma420 || o.Format > Chroma400 {
		return nil, fmt.Errorf("%w: format %d", ErrUnsupported, o.Format)
	}
	if o.MinQuantizer < 0 || o.MaxQuantizer < 0 || o.MinQuantizer > 63 || o.MaxQuantizer > 63 ||
		(o.MaxQuantizer > 0 && o.MinQuantizer > o.MaxQuantizer) {
		return nil, fmt.Errorf("%w: quantizer bounds %d..%d", encoder.ErrConfig, o.MinQuantizer, o.MaxQuantizer)
	}
	if o.Pass < 0 || o.Pass > 2 || (o.Pass == 2 && len(o.FirstPassStats) == 0) {
		return nil, fmt.Errorf("%w: pass %d", encoder.ErrConfig, o.Pass)
	}
	if (o.RateControl == RateVBR || o.RateControl == RateCBR) && o.BitrateKbps <= 0 {
		return nil, fmt.Errorf("%w: bitrate required for VBR/CBR", encoder.ErrConfig)
	}
	if o.Tune != TunePSNR && o.Tune != TuneSSIM {
		return nil, fmt.Errorf("%w: tune %d", encoder.ErrConfig, o.Tune)
	}
	if o.AQMode < AQNone || o.AQMode > AQDeltaQ || o.DeltaLF < 0 || o.DeltaLF > 2 {
		return nil, fmt.Errorf("%w: aq mode %d delta lf %d", encoder.ErrConfig, o.AQMode, o.DeltaLF)
	}
	var rc int
	switch o.RateControl {
	case RateCQP:
		rc = encoder.RCCQP
	case RateCRF:
		rc = encoder.RCCRF
	case RateVBR:
		rc = encoder.RCVBR
	case RateCBR:
		rc = encoder.RCCBR
	default:
		return nil, fmt.Errorf("%w: rate control %d", encoder.ErrConfig, o.RateControl)
	}
	qidx := QualityToQIndex(o.Quality)
	if o.Lossless {
		qidx = 0
	}
	subX, subY := o.Format.subsampling()
	c := o.Color
	gop := o.GopSize
	if gop <= 0 {
		gop = 16
	}
	if o.LowDelay || o.Usage == UsageRealtime {
		gop = 1
	}
	speed, rtSpeed := o.Speed, 0
	if o.Usage == UsageRealtime {
		speed, rtSpeed = 10, o.Speed
	}
	cfg := encoder.Config{
		Width: o.Width, Height: o.Height, BitDepth: o.BitDepth,
		SubX: subX, SubY: subY, Mono: o.Format == Chroma400,
		Speed: speed, RTSpeed: rtSpeed, QIndex: qidx, KeyInt: o.KeyframeInterval,
		RateControl: rc, BitrateKbps: o.BitrateKbps,
		FPSNum: o.FrameRateNum, FPSDen: o.FrameRateDen,
		Threads: o.Threads, TileColsLog2: o.TileColsLog2, TileRowsLog2: o.TileRowsLog2,
		TileWidthsSB: o.TileWidthsSB, TileHeightsSB: o.TileHeightsSB, TileGroups: o.TileGroups, FrameIDs: o.FrameIDs,
		GopSize: gop,
		Tune:    int(o.Tune),
		AQMode:  int(o.AQMode), DeltaLF: o.DeltaLF, QM: o.QuantMatrix,
		ToolConfig: encoder.ToolConfig{
			DenoiseLevel: o.DenoiseLevel, FilmGrain: o.FilmGrain, FilmGrainTable: o.FilmGrainTable,
			ErrorResilient: o.ErrorResilient, SwitchFrameInterval: o.SwitchFrameInterval, ShortRefs: o.ShortRefs,
			StillPicture: o.StillPicture, ReducedStillHeader: o.ReducedStillHeader, NoIntraBC: o.NoIntraBC,
			SB128: o.Superblock128, FwdKF: o.ForwardKeyframes,
			Scalability: int(o.ScalabilityMode),
			ResizeMode:  int(o.ResizeMode), ResizeDenom: o.ResizeDenom, ResizeKFDenom: o.ResizeKFDenom,
			SuperresMode: int(o.SuperresMode), SuperresDenom: o.SuperresDenom, SuperresQThresh: o.SuperresQThreshold,
		},
		ColorDescribed: c.Primaries != 0 || c.Transfer != 0 || c.Matrix != 0,
		Primaries:      c.Primaries, Transfer: c.Transfer, Matrix: c.Matrix,
		ChromaSamplePosition: c.ChromaSamplePosition,
	}
	if c.FullRange {
		cfg.ColorRange = 1
	}
	if o.StillPicture || o.ReducedStillHeader || o.SwitchFrameInterval > 0 {
		cfg.GopSize = 1
	}
	cfg.RCConfig = encoder.RCConfig{
		MinQIndex: QualityToQIndex(o.MinQuantizer), BufInitialMs: o.BufferInitialMs,
		BufOptimalMs: o.BufferOptimalMs, BufSizeMs: o.BufferSizeMs,
		UndershootPct: o.UndershootPct, OvershootPct: o.OvershootPct,
		DropFrameThresh: o.DropFrameThresh, Pass: o.Pass, Stats: o.FirstPassStats,
	}
	if o.MaxQuantizer > 0 {
		cfg.MaxQIndex = QualityToQIndex(o.MaxQuantizer)
	}
	switch {
	case o.Level == LevelMax:
		cfg.Level = 32
	case o.Level != 0:
		major, minor := o.Level/10, o.Level%10
		if major < 2 || major > 7 || minor > 3 {
			return nil, fmt.Errorf("%w: level %d", encoder.ErrConfig, o.Level)
		}
		cfg.Level = (major-2)*4 + minor + 1
	}
	cfg.HighTier, cfg.TimingInfo, cfg.DecoderModel, cfg.DisplayDelay = o.HighTier, o.TimingInfo, o.DecoderModel, o.DisplayDelay
	md, err := marshalMetadata(o.Metadata)
	if err != nil {
		return nil, err
	}
	cfg.ToolConfig.Metadata = md
	enc, err := encoder.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Encoder{opts: o, enc: enc}, nil
}

// Encode encodes f (using f.PTS) and returns zero or more packets.
func (e *Encoder) Encode(f *Frame) ([]Packet, error) {
	if e.closed {
		return nil, ErrClosed
	}
	pic, err := e.toPicture(f)
	if err != nil {
		return nil, err
	}
	pkts, err := e.enc.Encode(pic, f.PTS)
	if err != nil {
		return nil, err
	}
	return e.convertPackets(pkts)
}

// toPicture wraps a frame matching the encoder configuration.
func (e *Encoder) toPicture(f *Frame) (*encoder.Picture, error) {
	o := &e.opts
	if f == nil {
		return nil, fmt.Errorf("%w: nil frame", encoder.ErrConfig)
	}
	if f.Width != o.Width || f.Height != o.Height || f.BitDepth != o.BitDepth || f.Format != o.Format {
		return nil, fmt.Errorf("%w: frame %dx%d %d-bit %v does not match encoder %dx%d %d-bit %v",
			encoder.ErrConfig, f.Width, f.Height, f.BitDepth, f.Format, o.Width, o.Height, o.BitDepth, o.Format)
	}
	subX, subY := o.Format.subsampling()
	var pic encoder.Picture
	for p := 0; p < f.NumPlanes(); p++ {
		w, h := o.Width, o.Height
		if p > 0 {
			w, h = (w+subX)>>subX, (h+subY)>>subY
		}
		pl := &f.Planes[p]
		if pl.Stride < w {
			return nil, fmt.Errorf("%w: plane %d stride %d < width %d", encoder.ErrConfig, p, pl.Stride, w)
		}
		need := (h-1)*pl.Stride + w
		if o.BitDepth == 8 {
			if len(pl.Pix8) < need {
				return nil, fmt.Errorf("%w: plane %d too small", encoder.ErrConfig, p)
			}
			pic.Pix8[p] = pl.Pix8
		} else {
			if len(pl.Pix16) < need {
				return nil, fmt.Errorf("%w: plane %d too small", encoder.ErrConfig, p)
			}
			pic.Pix16[p] = pl.Pix16
		}
		pic.Stride[p] = pl.Stride
	}
	if len(f.Metadata) > 0 {
		md, err := marshalMetadata(f.Metadata)
		if err != nil {
			return nil, err
		}
		pic.Metadata = md
	}
	return &pic, nil
}

// EncodeLargeScaleTile encodes a large scale tile stream (AV1 spec 7.3,
// Annex D) on a fresh encoder: the anchor frames, then for every camera
// frame a tile list OBU with all its tiles, predicted only from
// anchors[anchorOf[i]]. The first camera temporal unit carries the shared
// camera frame header. Decode with DecoderOptions.LargeScaleTile. The
// frame size must be a multiple of 8 and divide into equal tiles
// (TileColsLog2 / TileRowsLog2); rate control must be constant quality.
func (e *Encoder) EncodeLargeScaleTile(anchors, cameras []*Frame, anchorOf []int) ([]Packet, error) {
	if e.closed {
		return nil, ErrClosed
	}
	conv := func(fs []*Frame) ([]*encoder.Picture, error) {
		var out []*encoder.Picture
		for _, f := range fs {
			p, err := e.toPicture(f)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	}
	ap, err := conv(anchors)
	if err != nil {
		return nil, err
	}
	cp, err := conv(cameras)
	if err != nil {
		return nil, err
	}
	res, err := e.enc.EncodeLargeScaleTile(ap, cp, anchorOf)
	if err != nil {
		return nil, err
	}
	pk := make([]encoder.Packet, len(res.TUs))
	for i, tu := range res.TUs {
		pk[i] = encoder.Packet{Data: tu, PTS: int64(i), Keyframe: i < len(anchors)}
	}
	return e.convertPackets(pk)
}

// Flush drains any delayed packets at end of stream.
func (e *Encoder) Flush() ([]Packet, error) {
	if e.closed {
		return nil, ErrClosed
	}
	pkts, err := e.enc.Flush()
	if err != nil {
		return nil, err
	}
	return e.convertPackets(pkts)
}

// SequenceHeader returns the sequence header OBU (e.g. for an av1C box).
func (e *Encoder) SequenceHeader() []byte {
	if e.closed {
		return nil
	}
	return e.enc.SequenceHeader()
}

// Close releases the encoder. Subsequent calls return ErrClosed.
func (e *Encoder) Close() error {
	if e.closed {
		return ErrClosed
	}
	e.closed = true
	e.enc = nil
	return nil
}

func (e *Encoder) convertPackets(in []encoder.Packet) ([]Packet, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]Packet, len(in))
	for i, p := range in {
		data := p.Data
		if e.opts.AnnexB {
			var err error
			if data, err = obu.AppendAnnexBTemporalUnit(nil, data); err != nil {
				return nil, err
			}
		}
		out[i] = Packet{Data: data, PTS: p.PTS, Keyframe: p.Keyframe}
	}
	return out, nil
}

// FirstPassStats returns the first-pass statistics of a Pass 1 encoder
// (complete after Flush).
func (e *Encoder) FirstPassStats() []byte { return e.enc.FirstPassStats() }

// ScalabilityMode is an AV1 scalability structure (scalability_mode_idc
// naming: L<spatial layers>T<temporal layers>).
type ScalabilityMode int

const (
	ScalabilityNone ScalabilityMode = iota // single layer
	ScalabilityL1T2                        // 2 temporal layers
	ScalabilityL1T3                        // 3 temporal layers
	ScalabilityL2T1                        // 2 spatial layers (half and full size)
	ScalabilityL2T2                        // 2 spatial x 2 temporal layers
	ScalabilityL3T3                        // 3 spatial (quarter, half, full) x 3 temporal
)

// ParseScalabilityMode parses "L1T2"-style names ("" and "none" = off).
func ParseScalabilityMode(s string) (ScalabilityMode, error) {
	switch strings.ToUpper(s) {
	case "", "NONE", "L1T1":
		return ScalabilityNone, nil
	case "L1T2":
		return ScalabilityL1T2, nil
	case "L1T3":
		return ScalabilityL1T3, nil
	case "L2T1":
		return ScalabilityL2T1, nil
	case "L2T2":
		return ScalabilityL2T2, nil
	case "L3T3":
		return ScalabilityL3T3, nil
	}
	return 0, fmt.Errorf("%w: scalability mode %q", ErrUnsupported, s)
}

// ResizeMode selects frame resizing (EncoderOptions.ResizeMode).
type ResizeMode int

const (
	// ResizeNone codes every frame at the configured size.
	ResizeNone ResizeMode = iota
	// ResizeFixed scales inter frames by 8/ResizeDenom and key frames by
	// 8/ResizeKFDenom.
	ResizeFixed
	// ResizeRandom picks a random denominator per frame (testing).
	ResizeRandom
	// ResizeDynamic lets rate control step the size down at high
	// quantizers and back up when quality recovers.
	ResizeDynamic
)

// SuperresMode selects superres coding (EncoderOptions.SuperresMode).
type SuperresMode int

const (
	// SuperresNone disables superres.
	SuperresNone SuperresMode = iota
	// SuperresFixed codes every frame at 8/SuperresDenom of its width.
	SuperresFixed
	// SuperresQThresh downscales frames whose qindex exceeds
	// SuperresQThreshold, more strongly the higher the qindex.
	SuperresQThresh
)

// LevelMax selects the maximum parameters level (seq_level_idx 31).
const LevelMax = 255
