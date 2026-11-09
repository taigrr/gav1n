package encoder

import "math"

// statAt returns first-pass stats for display index d, if known.
func (rc *rateControl) statAt(d int) *fpStats {
	if rc.stats != nil {
		if d >= 0 && d < len(rc.stats) {
			return &rc.stats[d]
		}
		return nil
	}
	if s, ok := rc.look[d]; ok {
		return &s
	}
	return nil
}

func (rc *rateControl) addLookahead(d int, s fpStats) {
	if rc.look == nil {
		rc.look = map[int]fpStats{}
	}
	rc.look[d] = s
	delete(rc.look, d-64)
}

func (rc *rateControl) cplxFor(d int, key bool) float64 {
	s := rc.statAt(d)
	if s == nil {
		return 0
	}
	if key {
		return s.intraErr
	}
	return s.codedErr
}

// setTwoPass installs first-pass stats for the second pass.
func (rc *rateControl) setTwoPass(st []fpStats) {
	rc.stats = st
	rc.modErr = make([]float64, len(st))
	var av float64
	for i := range st {
		av += st[i].codedErr
	}
	av = math.Max(av/math.Max(float64(len(st)), 1), 1e-3)
	for i := range st {
		// libaom calculate_modified_err (vbrmax 2000%) with a 0.3 bias, which
		// measured better than libaom's 0.5 on our first-pass errors.
		m := av * math.Pow(math.Max(st[i].codedErr, 1e-3)/av, 0.3)
		rc.modErr[i] = math.Min(m, 20*av)
	}
	rc.totalBits = rc.avgBits * float64(len(st))
}

// forcedKey reports a two-pass scene-cut key frame at d: a viable key
// frame (sceneCut with look-ahead) whose scene lasts at least minScene
// frames (no further cut candidate before then). Key frames at shorter
// scene cuts measured clearly worse than coding the cut as an inter frame
// (up to 20% BD-rate on montage content), so they stay inter coded.
func (rc *rateControl) forcedKey(d, lastKey, minScene int) bool {
	if rc.stats == nil || d-lastKey < 4 || d <= 0 || d+minScene > len(rc.stats) {
		return false
	}
	if !sceneCut(&rc.stats[d-1], &rc.stats[d], rc.stats[d+1:]) {
		return false
	}
	for k := d + 1; k < min(d+minScene, len(rc.stats)); k++ {
		if sceneCut(&rc.stats[k-1], &rc.stats[k], nil) {
			return false
		}
	}
	return true
}

// lowDelayExt returns look-ahead frames used to size a low-delay group.
func (rc *rateControl) lowDelayExt(d int) []rcFrame {
	k := int(math.Max(1, math.Round(rc.fps)))
	var ext []rcFrame
	for i := 1; i <= k; i++ {
		c := rc.emaInter
		if rc.stats != nil {
			if d+i >= len(rc.stats) {
				break
			}
			c = rc.stats[d+i].codedErr
		}
		ext = append(ext, rcFrame{kind: rcInter, layer: 1, disp: d + i, cplx: c, lowDelay: true})
	}
	return ext
}

// beginGroup starts a group of coded frames (coding order) covering the
// displayed frames shown; ext frames only size the budget.
func (rc *rateControl) beginGroup(frames []rcFrame, shown []int, ext []rcFrame) {
	rc.group, rc.ext, rc.gi, rc.gSpent = frames, ext, 0, 0
	if !rc.rated {
		return
	}
	n := float64(len(shown) + len(ext))
	base := n * rc.avgBits
	var b float64
	switch {
	case rc.stats != nil:
		first := len(rc.modErr)
		var gErr float64
		for _, d := range shown {
			first = min(first, d)
			if d < len(rc.modErr) {
				gErr += rc.modErr[d]
			}
		}
		for _, f := range ext {
			if f.disp < len(rc.modErr) {
				gErr += rc.modErr[f.disp]
			}
		}
		var remErr float64
		for _, m := range rc.modErr[min(first, len(rc.modErr)):] {
			remErr += m
		}
		remBits := rc.totalBits - rc.spent
		b = base
		if remErr > 0 {
			b = remBits * gErr / remErr
		}

		b = math.Max(0.2*base, math.Min(5*base, b))
	case rc.mode == RCCBR:
		// libaom av1_calc_pframe_target_size_one_pass_cbr
		t := rc.avgBits
		diff := rc.bufOptimal - rc.bufLevel
		one := 1 + rc.bufOptimal/100
		if diff > 0 {
			t -= t * math.Min(diff/one, rc.underPct) / 200
		} else {
			t += t * math.Min(-diff/one, rc.overPct) / 200
		}
		// Steer the buffer back within about a second when it drains below
		// its starting level or overfills past optimal (libaom raises
		// active_worst_quality as the buffer drains). Steering towards an
		// optimal level above the initial one would undershoot the target.
		ref := math.Min(rc.bufOptimal, rc.bufInitial)
		if rc.bufLevel > rc.bufOptimal {
			ref = rc.bufOptimal
		} else if rc.bufLevel > ref {
			ref = rc.bufLevel
		}
		t += (rc.bufLevel - ref) / math.Max(rc.fps, 1)
		b = math.Max(n*math.Max(rc.avgBits/16, 200), n*t)
	default:
		horizon := math.Max(n, rc.fps/2)
		corr := rc.offTarget * n / horizon
		b = base + math.Max(-0.5*base, math.Min(0.5*base, corr))
	}
	rc.gBudget = b
	l := rc.solve(append(append([]rcFrame(nil), frames...), ext...), b)
	if rc.started && len(frames) == 1 {
		step := 12.0
		if rc.mode == RCCBR && rc.bufLevel < rc.bufOptimal {
			step += 48 * math.Min(1, (rc.bufOptimal-rc.bufLevel)/math.Max(rc.bufOptimal, 1))
		}
		if frames[0].kind == rcKey {
			step = 40
		}
		l = math.Max(rc.level-step, math.Min(rc.level+step, l))
	}
	rc.started = true
	rc.gLevel = l
	rc.level = l
}

func (rc *rateControl) remaining() []rcFrame {
	return append(append([]rcFrame(nil), rc.group[rc.gi:]...), rc.ext...)
}

func (rc *rateControl) levelDelta() float64 {
	if rc.mode == RCCBR {
		return 32
	}
	return 20
}

// nextQ returns the qindex of the next coded frame of the group.
func (rc *rateControl) nextQ() int {
	f := &rc.group[min(rc.gi, len(rc.group)-1)]
	if !rc.rated {
		if rc.crfQ == 0 {
			rc.curQ = 0
			return 0
		}
		rc.curQ = int(math.Round(rc.qOf(float64(rc.crfQ), f)))
		return rc.curQ
	}
	l := rc.gLevel
	if rc.gi > 0 {
		l = rc.solve(rc.remaining(), rc.gBudget-rc.gSpent)
		d := rc.levelDelta()
		if over := rc.gSpent / math.Max(rc.gBudget, 1); over > 1 {
			d += 40 * (over - 1)
		}
		l = math.Max(rc.gLevel-d, math.Min(rc.gLevel+d, l))
	}
	rc.level = l
	rc.curQ = clampInt(int(math.Round(rc.qOf(l, f))), 1, 255)
	rc.curPred = rc.predict(f, float64(rc.curQ))
	return rc.curQ
}

// observe updates the rate model with the coded size of the current
// frame and returns a new qindex when the frame should be recoded.
func (rc *rateControl) observe(bytes, attempt int) (int, bool) {
	if !rc.rated || rc.gi >= len(rc.group) {
		return 0, false
	}
	f := &rc.group[rc.gi]
	bits := float64(bytes * 8)
	b := bucketOf(f.kind, f.layer)
	if rc.curPred <= 0 || bits <= 0 {
		return 0, false
	}
	ratio := math.Max(0.02, math.Min(50, bits/rc.curPred))
	old := rc.corr
	rc.corr[b] *= ratio
	nl := rc.solve(rc.remaining(), rc.gBudget-rc.gSpent)
	nq := clampInt(int(math.Round(rc.qOf(nl, f))), rc.curQ-24, rc.curQ+24)
	nq = clampInt(nq, 1, 255)
	rc.corr = old
	damp := 0.35
	if !rc.seen[b] {
		damp = 1
	}
	lim := ratio
	if rc.seen[b] {
		lim = math.Max(1.0/3, math.Min(3, ratio))
	}
	rc.corr[b] = math.Max(1e-4, math.Min(100, rc.corr[b]*math.Pow(lim, damp)))
	if !rc.seen[b] && rc.seen == [rcBuckets]bool{} {
		for o := range rcBuckets {
			if !rc.seen[o] && o != b {
				rc.corr[o] = rcCorrPrior[o] / rcCorrPrior[b] * rc.corr[b]
			}
		}
	}
	rc.seen[b] = true
	big := f.kind == rcKey || f.kind == rcAltref
	if attempt < rc.maxRecode && ((big && (ratio > 1.4 || ratio < 0.6)) || ratio > 2.5) && abs(nq-rc.curQ) >= 3 {
		rc.curQ = nq
		rc.curPred = rc.predict(f, float64(nq))
		return nq, true
	}
	return 0, false
}

func (rc *rateControl) account(bits float64, show bool) {
	rc.spent += bits
	rc.gSpent += bits
	rc.offTarget -= bits
	rc.bufLevel -= bits
	if show {
		rc.offTarget += rc.avgBits
		rc.bufLevel += rc.avgBits
	}
	rc.bufLevel = math.Min(rc.bufLevel, rc.bufSize)
}

// finish accounts the final size of the current frame.
func (rc *rateControl) finish(bytes int, show bool) {
	if rc.gi < len(rc.group) {
		f := &rc.group[rc.gi]
		if f.cplx > 0 {
			if f.kind == rcKey {
				rc.emaIntra = ema(rc.emaIntra, f.cplx)
			} else {
				rc.emaInter = ema(rc.emaInter, f.cplx)
			}
		}
	}
	rc.account(float64(bytes*8), show)
	rc.gi++
}

func ema(a, v float64) float64 {
	if a <= 0 {
		return v
	}
	return a + (v-a)*0.2
}

// showExisting accounts a show_existing_frame header.
func (rc *rateControl) showExisting(bytes int) { rc.account(float64(bytes*8), true) }

// shouldDrop reports whether CBR frame dropping skips the next frame.
func (rc *rateControl) shouldDrop() bool {
	return rc.mode == RCCBR && rc.dropThresh > 0 && rc.bufLevel < rc.dropThresh/100*rc.bufOptimal
}

func (rc *rateControl) dropped() { rc.account(0, true) }

// baseLevel is the current base qindex (TPL / temporal filter strength).
func (rc *rateControl) baseLevel() int {
	return clampInt(int(math.Round(rc.level)), 1, 255)
}

// RCConfig holds rate-control options beyond the target bitrate.
type RCConfig struct {
	// MinQIndex/MaxQIndex bound the frame qindex (0 = 1/255).
	MinQIndex, MaxQIndex int
	// CBR decoder buffer model in milliseconds (0 = 4000/5000/6000).
	BufInitialMs, BufOptimalMs, BufSizeMs int
	// UndershootPct/OvershootPct bound the CBR target adjustment (0 = 50).
	UndershootPct, OvershootPct int
	// DropFrameThresh drops low-delay CBR frames while the buffer is below
	// this percentage of the optimal level (0 = never).
	DropFrameThresh int
	// Pass selects 0 (single pass), 1 (collect first-pass stats only) or
	// 2 (second pass using Stats).
	Pass  int
	Stats []byte
}

// planAhead returns the qindex of every remaining frame of the group from
// a single solve (no feedback until the frames are coded).
func (rc *rateControl) planAhead() []int {
	rem := rc.group[rc.gi:]
	qs := make([]int, len(rem))
	l := rc.gLevel
	if rc.rated && rc.gi > 0 {
		l = rc.solve(rc.remaining(), rc.gBudget-rc.gSpent)
		d := rc.levelDelta()
		if over := rc.gSpent / math.Max(rc.gBudget, 1); over > 1 {
			d += 40 * (over - 1)
		}
		l = math.Max(rc.gLevel-d, math.Min(rc.gLevel+d, l))
	}
	for i := range rem {
		if !rc.rated {
			qs[i] = int(math.Round(rc.qOf(float64(rc.crfQ), &rem[i])))
			if rc.crfQ == 0 {
				qs[i] = 0
			}
			continue
		}
		qs[i] = clampInt(int(math.Round(rc.qOf(l, &rem[i]))), 1, 255)
	}
	rc.level = l
	return qs
}

// prepare sets the q of the next frame to account (planned frames).
func (rc *rateControl) prepare(q int) {
	if rc.gi < len(rc.group) {
		rc.curQ = q
		rc.curPred = rc.predict(&rc.group[rc.gi], float64(q))
	}
}

// allSeen reports whether every remaining frame's bucket has been coded
// before (so look-ahead q decisions can be trusted).
func (rc *rateControl) allSeen() bool {
	for _, f := range rc.group[rc.gi:] {
		if !rc.seen[bucketOf(f.kind, f.layer)] {
			return false
		}
	}
	return true
}
