package encoder

// Decoder model parameters signalled with Config.DecoderModel: buffer
// delays in 1/90000 s (libaom defaults: 0.5 s decoder / encoder delay).
const (
	decBufDelayBits = 16
	decRemovalBits  = 24
	decPresentBits  = 10
	decBufferDelay  = 45000
	encBufferDelay  = 45000
)

// levelLimits are the Annex A limits used to pick seq_level_idx.
type levelLimits struct {
	idx                       int
	maxPicSize, maxH, maxV    int
	maxDisplayRate, maxDecode float64
	mainMbps, highMbps        float64
	maxTiles, maxTileCols     int
}

var levelTable = []levelLimits{
	{0, 147456, 2048, 1152, 4423680, 5529600, 1.5, 0, 8, 4},
	{1, 278784, 2816, 1584, 8363520, 10454400, 3, 0, 8, 4},
	{4, 665856, 4352, 2448, 19975680, 24969600, 6, 0, 16, 6},
	{5, 1065024, 5504, 3096, 31950720, 39938400, 10, 0, 16, 6},
	{8, 2359296, 6144, 3456, 70778880, 77856768, 12, 30, 32, 8},
	{9, 2359296, 6144, 3456, 141557760, 155713536, 20, 50, 32, 8},
	{12, 8912896, 8192, 4352, 267386880, 273715200, 30, 100, 64, 8},
	{13, 8912896, 8192, 4352, 534773760, 547430400, 40, 160, 64, 8},
	{14, 8912896, 8192, 4352, 1069547520, 1094860800, 60, 240, 64, 8},
	{15, 8912896, 8192, 4352, 1069547520, 1176502272, 60, 240, 64, 8},
	{16, 35651584, 16384, 8704, 1069547520, 1176502272, 60, 240, 128, 16},
	{17, 35651584, 16384, 8704, 2139095040, 2189721600, 100, 480, 128, 16},
	{18, 35651584, 16384, 8704, 4278190080, 4379443200, 160, 800, 128, 16},
	{19, 35651584, 16384, 8704, 4278190080, 4706009088, 160, 800, 128, 16},
}

// pickLevel returns the smallest Annex A level (seq_level_idx) and tier
// whose picture size, sample rates, tile counts and (when known) bitrate
// limits hold. Lossless streams and anything beyond level 6.3 use 31
// (maximum parameters): their compression ratio is not bounded.
func pickLevel(w, h int, fps float64, tileCols, tileRows int, kbps int, lossless bool) (int, int) {
	if lossless {
		return 31, 0
	}
	pic := w * h
	rate := float64(pic) * fps
	mbps := float64(kbps) / 1000
	for _, l := range levelTable {
		if pic > l.maxPicSize || w > l.maxH || h > l.maxV || rate > l.maxDisplayRate || rate > l.maxDecode ||
			tileCols*tileRows > l.maxTiles || tileCols > l.maxTileCols {
			continue
		}
		switch {
		case mbps <= l.mainMbps:
			return l.idx, 0
		case mbps <= l.highMbps:
			return l.idx, 1
		}
	}
	return 31, 0
}

// setupLevel fills the level, tier, timing and decoder model fields of the
// sequence header.
func (e *Encoder) setupLevel() {
	cfg := &e.cfg
	s := &e.seq
	num, den := cfg.FPSNum, cfg.FPSDen
	if num <= 0 || den <= 0 {
		num, den = 30, 1
	}
	fps := float64(num) / float64(den)
	kbps := 0
	if cfg.RateControl == RCVBR || cfg.RateControl == RCCBR {
		kbps = cfg.BitrateKbps
	}
	switch {
	case cfg.Level > 0:
		s.levelIdx = cfg.Level - 1
		s.tier = b2i(cfg.HighTier && s.levelIdx > 7 && s.levelIdx != 31)
	default:
		// the actual tile layout (explicit sizes, clipping to the spec
		// limits) of a full-size frame
		fp := e.baseFrameParams(0)
		fp.tileLayout(s)
		s.levelIdx, s.tier = pickLevel(cfg.Width, cfg.Height, fps, fp.tileCols, fp.tileRows, kbps, cfg.QIndex == 0)
		if cfg.HighTier && s.levelIdx > 7 && s.levelIdx != 31 {
			s.tier = 1
		}
	}
	s.timing = cfg.TimingInfo || cfg.DecoderModel
	if s.timing {
		g := gcd(num, den)
		s.unitsPerTick, s.timeScale = den/g, num/g
	}
	s.decoderModel = cfg.DecoderModel
	if cfg.DisplayDelay {
		s.displayDelay = min(e.reorderDepth(), 16)
	}
}

// reorderDepth is the number of frames decoded before the first frame of
// a mini-GOP is shown (initial_display_delay).
func (e *Encoder) reorderDepth() int {
	n := e.gopSize()
	if n <= 1 {
		return 1
	}
	d := 0
	for _, st := range gopPlan(n) {
		d++
		if !st.hidden {
			break
		}
	}
	return d + 1
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
