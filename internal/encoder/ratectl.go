package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

type rcFrameKind int

const (
	rcKey rcFrameKind = iota
	rcInter
	rcGolden
	rcAltref
	rcLeaf
	rcNumKinds
)

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// rcFrame describes one frame of a rate-control group.
type rcFrame struct {
	kind     rcFrameKind
	layer    int
	disp     int
	cplx     float64 // first-pass error (0 = unknown)
	tpl      bool
	tplDq    int
	golden   bool
	lowDelay bool
}

const rcBuckets = 7

func bucketOf(kind rcFrameKind, layer int) int {
	switch kind {
	case rcKey:
		return 0
	case rcAltref, rcGolden:
		return 1
	case rcLeaf:
		return 6
	}
	return 1 + clampInt(layer, 1, 4)
}

var rcCorrPrior = [rcBuckets]float64{1, 0.5, 0.35, 0.25, 0.2, 0.15, 0.12}

// rateControl implements libaom-style rate control: a rate model
// bits = corr[bucket] * bits_per_mb(q) * mbs * cplxScale, per-group bit
// budgets (1-pass: average plus buffer correction; 2-pass: remaining bits
// split by modified first-pass error), a group base level solved so the
// modelled group size meets the budget (frame q follow the CQP layer/TPL
// offsets of that level), per-frame re-solves and a recode loop.
type rateControl struct {
	mode       int
	rated      bool // a bitrate target is active
	crfQ       int
	minQ, maxQ int
	bdIdx      int
	mbs        float64
	avgBits    float64
	fps        float64
	maxRecode  int

	corr    [rcBuckets]float64
	seen    [rcBuckets]bool
	level   float64
	started bool

	offTarget  float64 // budget minus spent bits so far
	bufLevel   float64 // CBR decoder buffer fullness
	bufOptimal float64
	bufInitial float64 // starting fullness: the steering reference while below optimal
	bufSize    float64
	underPct   float64
	overPct    float64
	dropThresh float64
	spent      float64
	emaInter   float64
	emaIntra   float64

	// two-pass
	stats     []fpStats
	modErr    []float64
	totalBits float64
	look      map[int]fpStats

	group   []rcFrame
	ext     []rcFrame
	gi      int
	gBudget float64
	gSpent  float64
	gLevel  float64
	curQ    int
	curPred float64
}

func newRateControl(cfg *Config) *rateControl {
	rc := &rateControl{
		mode:  cfg.RateControl,
		rated: cfg.RateControl == RCVBR || cfg.RateControl == RCCBR || (cfg.RateControl == RCCRF && cfg.BitrateKbps > 0),
		crfQ:  clampInt(cfg.QIndex, 0, 255),
		minQ:  max(clampInt(cfg.MinQIndex, 0, 255), 1),
		maxQ:  255,
		bdIdx: (max(cfg.BitDepth, 8) - 8) >> 1,
		mbs:   float64(max(cfg.Width, 1)*max(cfg.Height, 1)) / 256,
	}
	if cfg.MaxQIndex > 0 {
		rc.maxQ = clampInt(cfg.MaxQIndex, rc.minQ, 255)
	}
	num, den := cfg.FPSNum, cfg.FPSDen
	if num <= 0 || den <= 0 {
		num, den = 30, 1
	}
	rc.fps = float64(num) / float64(den)
	rate := float64(max(cfg.BitrateKbps, 1)) * 1000
	rc.avgBits = rate / rc.fps
	ms := func(v, def int) float64 { return float64(defInt(v, def)) * rate / 1000 }
	rc.bufLevel = ms(cfg.BufInitialMs, 4000)
	rc.bufInitial = rc.bufLevel
	rc.bufOptimal = ms(cfg.BufOptimalMs, 5000)
	rc.bufSize = ms(cfg.BufSizeMs, 6000)
	rc.underPct = float64(defInt(cfg.UndershootPct, 50))
	rc.overPct = float64(defInt(cfg.OvershootPct, 50))
	rc.dropThresh = float64(cfg.DropFrameThresh)
	rc.corr = rcCorrPrior
	rc.level = float64(rc.crfQ)
	if rc.rated && rc.mode != RCCRF {
		rc.level = 128
	}
	rc.maxRecode = 1
	if cfg.Speed <= 4 {
		rc.maxRecode = 2
	}
	return rc
}

func defInt(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

// rawQ maps a (continuous) base level to the frame's qindex using the
// same offsets as constant-q coding (layer offsets or TPL deltas).
func rawQ(level float64, f *rcFrame) float64 {
	switch {
	case f.tpl:
		return level + float64(f.tplDq)
	case f.kind == rcKey:
		return level - level*float64(keyQPercent)/100
	case f.lowDelay:
		if f.golden {
			return level - level*float64(goldenQPercent)/100
		}
		return level
	}
	return level + float64(layerOffsets[min(f.layer, 4)])*level/100
}

// qOf applies the q bounds: --min-q/--max-q, and for CRF (aomenc
// --end-usage=cq) the cq-level as the best allowed quality.
func (rc *rateControl) qOf(level float64, f *rcFrame) float64 {
	q := rawQ(level, f)
	if rc.mode == RCCRF {
		q = math.Max(q, rawQ(float64(rc.crfQ), f))
	}
	return math.Max(float64(rc.minQ), math.Min(float64(rc.maxQ), q))
}

// bitsPerMB follows libaom av1_rc_bits_per_mb (in bits, not 1/512 units).
func (rc *rateControl) bitsPerMB(key bool, q float64) float64 {
	q = math.Max(1, math.Min(255, q))
	lo := int(q)
	hi := min(lo+1, 255)
	t := q - float64(lo)
	ac := float64(spec.Ac_Qlookup[rc.bdIdx][lo])*(1-t) + float64(spec.Ac_Qlookup[rc.bdIdx][hi])*t
	qv := ac / float64(int(4)<<uint(2*rc.bdIdx))
	en := 1.5e6
	if key {
		en = 2e6
	}
	en += en * qv / 4096
	return en / qv / 512
}

func (rc *rateControl) cplxScale(f *rcFrame) float64 {
	if f.cplx <= 0 {
		return 1
	}
	ref := 40.0
	if f.kind == rcKey {
		ref = 300
	}
	return math.Max(0.05, math.Min(20, math.Pow(f.cplx/ref, 0.6)))
}

func (rc *rateControl) predict(f *rcFrame, q float64) float64 {
	return rc.corr[bucketOf(f.kind, f.layer)] * rc.bitsPerMB(f.kind == rcKey, q) * rc.mbs * rc.cplxScale(f)
}

func (rc *rateControl) groupBits(fs []rcFrame, level float64) float64 {
	var s float64
	for i := range fs {
		s += rc.predict(&fs[i], rc.qOf(level, &fs[i]))
	}
	return s
}

// solve returns the base level whose modelled size of fs meets budget.
func (rc *rateControl) solve(fs []rcFrame, budget float64) float64 {
	lo, hi := 0.0, 255.0
	for range 32 {
		mid := (lo + hi) / 2
		if rc.groupBits(fs, mid) > budget {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}
