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

const (
	rcBuckets  = 7
	rcRateExp  = 1.2
	rcRateBase = 150.0
)

// bucketOf groups frames with similar rate behaviour.
func bucketOf(kind rcFrameKind, layer int) int {
	switch kind {
	case rcKey:
		return 0
	case rcAltref:
		return 1
	case rcLeaf:
		return 6
	}
	return 1 + clampInt(layer, 1, 4)
}

var rcCorrPrior = [rcBuckets]float64{1, 0.5, 0.3, 0.2, 0.15, 0.12, 0.08}

// rateControl: CQP/CRF use fixed per-kind step offsets around QIndex.
// VBR/CBR steer one continuous base level qb; every frame's q is the same
// per-kind step offset applied to qb, and qb is chosen so the modelled
// bits per displayed frame (bits = corr[b]*pixels*A/qstep^1.2 per bucket,
// weighted by how often each bucket is coded) meet the budget corrected
// by the buffer level.
type rateControl struct {
	mode      int
	baseQ     int
	pixels    float64
	frameBits float64 // target bits per displayed frame
	keyInt    int

	corr    [rcBuckets]float64
	seen    [rcBuckets]bool
	count   [rcBuckets]float64 // decayed coded-frame counts
	shown   float64            // decayed displayed-frame count
	qb      float64
	started bool
	updates int

	buffer    float64 // bits; positive = under budget
	bufTarget float64
	bufSize   float64

	avgCplx, lastCplx float64
	lastBucket        int
}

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
	fps := float64(num) / float64(den)
	rc.frameBits = float64(max(cfg.BitrateKbps, 1)) * 1000 / fps
	rc.corr = rcCorrPrior
	if rc.mode == RCCBR {
		rc.bufSize = rc.frameBits * fps
		rc.bufTarget = 0
	} else {
		rc.bufSize = rc.frameBits * fps * 4
	}
	// Prior frame mix: one key per KeyInt, the rest plain inter.
	ki := float64(rc.keyInt)
	if ki <= 0 || ki > 300 {
		ki = 300
	}
	const priorN = 8
	rc.shown = priorN
	rc.count[0] = priorN / ki
	rc.count[2] = priorN
	return rc
}

func (rc *rateControl) cplxScale(complexity float64) float64 {
	if complexity <= 0 || rc.avgCplx <= 0 {
		return 1
	}
	return math.Max(0.25, math.Min(4, complexity/rc.avgCplx))
}

func (rc *rateControl) predictBits(b int, q int, cscale float64) float64 {
	return rc.corr[b] * rcRateBase * rc.pixels * cscale / math.Pow(qstepOf(q), rcRateExp)
}

func qFromLevel(qb float64, kind rcFrameKind, layer int) int {
	step := 4 * math.Exp(qb*math.Log(457.0)/255.0) * stepFactor(kind, layer)
	return qindexForStep(step)
}

var bucketRep = [rcBuckets]struct {
	kind  rcFrameKind
	layer int
}{{rcKey, 0}, {rcAltref, 0}, {rcInter, 1}, {rcInter, 2}, {rcInter, 3}, {rcInter, 4}, {rcLeaf, 4}}

// expectedBits returns modelled bits per displayed frame at level qb.
func (rc *rateControl) expectedBits(qb float64) float64 {
	var sum float64
	for b := range rcBuckets {
		if rc.count[b] <= 0 {
			continue
		}
		r := bucketRep[b]
		sum += rc.count[b] / rc.shown * rc.predictBits(b, qFromLevel(qb, r.kind, r.layer), 1)
	}
	return sum
}

func (rc *rateControl) solveLevel(target float64) float64 {
	lo, hi := 0.0, 255.0
	for range 30 {
		mid := (lo + hi) / 2
		if rc.expectedBits(mid) > target {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

func (rc *rateControl) frameQ(kind rcFrameKind, layer int, complexity float64) int {
	rc.lastBucket = bucketOf(kind, layer)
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
		step *= math.Pow(rc.cplxScale(complexity), 0.15)
	}
	return qindexForStep(step)
}

func (rc *rateControl) bitrateQ(kind rcFrameKind, layer int, complexity float64) int {
	horizon := rc.bufSize * 0.5
	if rc.mode == RCCBR {
		horizon = rc.bufSize * 0.4
	}
	adj := 1 + (rc.buffer-rc.bufTarget)/horizon
	adj = math.Max(0.3, math.Min(2.5, adj))
	want := rc.solveLevel(rc.frameBits * adj)
	if !rc.started {
		rc.qb = want
		rc.started = true
	} else {
		maxD := 1.5
		if rc.mode == RCCBR {
			maxD = 1.5
			if rc.buffer < -rc.bufSize*0.5 {
				maxD = 12
			}
		}
		if rc.updates < 20 {
			maxD = 10
		}
		rc.qb += math.Max(-maxD, math.Min(maxD, want-rc.qb))
	}
	q := qFromLevel(rc.qb, kind, layer)
	if complexity > 0 && rc.avgCplx > 0 {
		q = qindexForStep(qstepOf(q) * math.Pow(rc.cplxScale(complexity), 0.3))
	}
	return clampInt(q, 1, 255)
}

func (rc *rateControl) tick(bits float64, shown bool) {
	if !shown {
		rc.buffer -= bits
	} else {
		rc.buffer += rc.frameBits - bits
		const decay = 0.98
		rc.shown = rc.shown*decay + 1
		for b := range rc.count {
			rc.count[b] *= decay
		}
	}
	if rc.buffer > rc.bufSize {
		rc.buffer = rc.bufSize
	}
	if rc.buffer < -2*rc.bufSize {
		rc.buffer = -2 * rc.bufSize
	}
}

// showExisting accounts a show_existing_frame header (a displayed frame).
func (rc *rateControl) showExisting(bytes int) {
	if rc.mode == RCVBR || rc.mode == RCCBR {
		rc.tick(float64(bytes*8), true)
	}
}

// update reports the coded size of the frame from the last frameQ call;
// show tells whether it was displayed (hidden frames consume budget only).
func (rc *rateControl) update(kind rcFrameKind, qIdx, bytes int, show bool) {
	bits := float64(bytes * 8)
	if rc.lastCplx > 0 {
		rc.avgCplx += (rc.lastCplx - rc.avgCplx) * 0.1
	}
	if rc.mode != RCVBR && rc.mode != RCCBR {
		return
	}
	rc.updates++
	b := rc.lastBucket
	q := clampInt(qIdx, 1, 255)
	pred := rc.predictBits(b, q, rc.cplxScale(rc.lastCplx))
	if pred > 0 && bits > 0 {
		ratio := math.Max(0.05, math.Min(20, bits/pred))
		damp := 0.35
		if !rc.seen[b] {
			damp = 1
		}
		rc.corr[b] = math.Max(1e-4, math.Min(100, rc.corr[b]*math.Pow(ratio, damp)))
		if !rc.seen[b] {
			// Unseen buckets inherit the observed scale.
			for o := range rcBuckets {
				if !rc.seen[o] && o != b {
					rc.corr[o] = rcCorrPrior[o] / rcCorrPrior[b] * rc.corr[b]
				}
			}
		}
		rc.seen[b] = true
	}
	rc.count[b]++
	rc.tick(bits, show)
}
