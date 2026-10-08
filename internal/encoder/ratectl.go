package encoder

import "math"

type rcFrameKind int

const (
	rcKey rcFrameKind = iota
	rcInter
	rcGolden
	rcAltref
	rcLeaf
	rcNumKinds
)

// qstepOf approximates the 8-bit AC quantizer step for a qindex
// (ac_qlookup spans ~4..1828 roughly exponentially).
func qstepOf(q int) float64 {
	return 4 * math.Exp(float64(q)*math.Log(457.0)/255.0)
}

// qindexForStep inverts qstepOf, clamped to 1..255.
func qindexForStep(step float64) int {
	if step <= 4 {
		return 1
	}
	q := int(math.Round(math.Log(step/4) * 255.0 / math.Log(457.0)))
	return clampInt(q, 1, 255)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// stepFactor is the quantizer-step multiplier relative to the base level
// for a frame kind and pyramid layer (key/altref finer, deep layers coarser),
// mirroring libaom's frame-type qdelta behaviour in --end-usage=q.
func stepFactor(kind rcFrameKind, layer int) float64 {
	switch kind {
	case rcKey:
		return 0.55
	case rcAltref:
		return 0.70
	case rcGolden:
		return 0.80
	}
	if layer < 1 {
		layer = 1
	}
	f := math.Pow(1.12, float64(layer-1))
	if kind == rcLeaf {
		f *= 1.10
	}
	return f
}

// sizeWeight is the expected relative coded size of a frame kind/layer
// versus an average inter frame (used to split the bit budget).
func sizeWeight(kind rcFrameKind, layer int) float64 {
	switch kind {
	case rcKey:
		return 7
	case rcAltref:
		return 3
	case rcGolden:
		return 2.2
	}
	if layer < 1 {
		layer = 1
	}
	w := math.Pow(0.8, float64(layer-1))
	if kind == rcLeaf {
		w *= 0.8
	}
	return w
}

type rateControl struct {
	mode       int
	baseQ      int
	pixels     float64
	frameBits  float64 // average target bits per frame
	keyInt     int
	corr       [rcNumKinds]float64
	lastQ      [rcNumKinds]int
	haveQ      [rcNumKinds]bool
	buffer     float64 // bits; positive = under budget
	bufTarget  float64
	bufSize    float64
	meanWeight float64
	weightSum  float64
	weightN    float64
	prior      float64
	avgCplx    float64
	lastCplx   float64
	frames     int
}

// bppEnumerator mirrors libaom's bits_per_mb enumerator scaled per pixel:
// bits/pixel ≈ corr * enum / qstep.
const bppEnumerator = 1500000.0 / 256.0 / 4.0

func newRateControl(cfg *Config) *rateControl {
	rc := &rateControl{
		mode:   cfg.RateControl,
		baseQ:  clampInt(cfg.QIndex, 0, 255),
		pixels: float64(max(cfg.Width, 1) * max(cfg.Height, 1)),
		keyInt: cfg.KeyInt,
	}
	num, den := cfg.FPSNum, cfg.FPSDen
	if num <= 0 || den <= 0 {
		num, den = 30, 1
	}
	rc.frameBits = float64(max(cfg.BitrateKbps, 1)) * 1000 * float64(den) / float64(num)
	for i := range rc.corr {
		rc.corr[i] = 1
	}
	rc.corr[rcKey] = 1.4
	if rc.mode == RCCBR {
		rc.bufSize = rc.frameBits * float64(num) / float64(den)
		rc.bufTarget = rc.bufSize * 0.5
	} else {
		rc.bufSize = rc.frameBits * 4 * float64(num) / float64(den)
	}
	rc.buffer = rc.bufTarget
	// Initial mean weight guess: one key per KeyInt, rest inter at ~0.85.
	ki := float64(rc.keyInt)
	if ki <= 0 {
		ki = 150
	}
	rc.meanWeight = (sizeWeight(rcKey, 0) + (ki-1)*0.85) / ki
	rc.prior = rc.meanWeight
	return rc
}

func (rc *rateControl) meanWeight0() float64 { return rc.prior }

func (rc *rateControl) cplxScale(complexity float64) float64 {
	if complexity <= 0 || rc.avgCplx <= 0 {
		return 1
	}
	return math.Max(0.25, math.Min(4, complexity/rc.avgCplx))
}

// predictBits estimates coded bits at qindex q.
func (rc *rateControl) predictBits(kind rcFrameKind, q int, cscale float64) float64 {
	return rc.corr[kind] * bppEnumerator * rc.pixels * cscale / qstepOf(q)
}

func (rc *rateControl) frameQ(kind rcFrameKind, layer int, complexity float64) int {
	if complexity > 0 {
		rc.lastCplx = complexity
		if rc.avgCplx <= 0 {
			rc.avgCplx = complexity
		}
	} else {
		rc.lastCplx = 0
	}
	switch rc.mode {
	case RCVBR, RCCBR:
		return rc.bitrateQ(kind, layer, complexity)
	}
	if rc.baseQ == 0 {
		return 0
	}
	step := qstepOf(rc.baseQ) * stepFactor(kind, layer)
	if rc.mode == RCCRF && complexity > 0 && rc.avgCplx > 0 {
		// Spend slightly more on complex frames (masking is weaker than the
		// bits it would cost to keep them at equal step) — mild tweak.
		step *= math.Pow(rc.cplxScale(complexity), 0.15)
	}
	return qindexForStep(step)
}

func (rc *rateControl) bitrateQ(kind rcFrameKind, layer int, complexity float64) int {
	w := sizeWeight(kind, layer)
	rc.weightSum += w
	rc.weightN++
	ki := float64(max(rc.keyInt, 30))
	rc.meanWeight = (rc.meanWeight0()*ki + rc.weightSum) / (ki + rc.weightN)
	target := rc.frameBits * w / rc.meanWeight
	// Buffer feedback: correct the deviation over a horizon.
	var horizon float64
	if rc.mode == RCCBR {
		horizon = rc.bufSize * 0.25
	} else {
		horizon = rc.bufSize * 0.5
	}
	adj := 1 + (rc.buffer-rc.bufTarget)/horizon
	if rc.mode == RCCBR {
		adj = math.Max(0.2, math.Min(2.0, adj))
	} else {
		adj = math.Max(0.5, math.Min(1.5, adj))
	}
	target *= adj
	if rc.mode == RCCBR {
		// Never plan a frame larger than the remaining buffer headroom.
		headroom := rc.buffer + rc.frameBits
		if kind == rcKey {
			headroom += rc.bufSize * 0.5
		}
		target = math.Min(target, math.Max(headroom, rc.frameBits*0.1))
	}
	target = math.Max(target, 64)
	cs := rc.cplxScale(complexity)
	// Solve corr*enum*pix*cs/qstep = target for qstep.
	step := rc.corr[kind] * bppEnumerator * rc.pixels * cs / target
	q := qindexForStep(step)
	if rc.haveQ[kind] {
		up, down := 12, 12
		if rc.mode == RCCBR {
			up, down = 32, 16
			if rc.buffer < 0 {
				up = 64
			}
		}
		q = clampInt(q, rc.lastQ[kind]-down, rc.lastQ[kind]+up)
	}
	return clampInt(q, 1, 255)
}

func (rc *rateControl) update(kind rcFrameKind, qIdx, bytes int) {
	bits := float64(bytes * 8)
	rc.frames++
	if rc.lastCplx > 0 {
		rc.avgCplx += (rc.lastCplx - rc.avgCplx) * 0.1
	}
	if rc.mode != RCVBR && rc.mode != RCCBR {
		return
	}
	q := clampInt(qIdx, 1, 255)
	pred := rc.predictBits(kind, q, rc.cplxScale(rc.lastCplx))
	if pred > 0 && bits > 0 {
		ratio := math.Max(0.1, math.Min(10, bits/pred))
		damp := 0.5
		if !rc.haveQ[kind] {
			damp = 1
		}
		c := rc.corr[kind] * math.Pow(ratio, damp)
		rc.corr[kind] = math.Max(0.02, math.Min(50, c))
		// Propagate inter-family learning to unseen inter kinds.
		if kind != rcKey {
			for k := rcInter; k < rcNumKinds; k++ {
				if !rc.haveQ[k] {
					rc.corr[k] = rc.corr[kind]
				}
			}
		}
	}
	rc.lastQ[kind] = q
	rc.haveQ[kind] = true
	rc.buffer += rc.frameBits - bits
	if rc.buffer > rc.bufSize {
		rc.buffer = rc.bufSize
	}
	if rc.mode == RCVBR && rc.buffer < -rc.bufSize {
		rc.buffer = -rc.bufSize
	}
}
