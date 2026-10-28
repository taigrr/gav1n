package encoder

import (
	"math"
	"os"
	"runtime"
	"strconv"
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/dsp/fdct"
	"github.com/taigrr/gav1n/internal/dsp/ipred"
	"github.com/taigrr/gav1n/internal/dsp/itx"
	"github.com/taigrr/gav1n/internal/spec"
)

// tplFrame describes one frame of a GOP in coding order.
type tplFrame struct {
	disp  int   // display index into frames
	refs  []int // display indices of references
	layer int
	q     int // qindex the frame is analysed at
}

// tplResult holds per-frame qindex deltas, indexed like order.
type tplResult struct {
	qDelta []int
	r0     []float64
	maps   []*tplMap
}

// tplMap holds the propagated TPL costs of one frame on a grid of bs x bs
// full-resolution blocks. For block k, dist is the cost-scaled recon
// distortion, dep the propagated dependency cost (RDCOST of mc_dep_rate,
// mc_dep_dist) and w the srcrf distortion weight (libaom cbcmp).
type tplMap struct {
	bs, cols, rows int
	dist, dep, w   []float64
	r0             float64 // frame ratio (cpi->rd.r0)
}

// rk returns libaom's ratio over the map blocks covering the pixel
// rectangle, rk = exp(sum w*(log d - log(d+dep)) / sum w), and the
// regularised rb (3*d in the denominator). ok is false without data.
func (t *tplMap) rk(x0, y0, w, h int) (rk, rb float64, ok bool) {
	var li, lm, lr, ws float64
	for r := y0 / t.bs; r < min((y0+h+t.bs-1)/t.bs, t.rows); r++ {
		for c := x0 / t.bs; c < min((x0+w+t.bs-1)/t.bs, t.cols); c++ {
			k := r*t.cols + c
			d := t.dist[k]
			wk := t.w[k]
			li += math.Log(d) * wk
			lm += math.Log(d+t.dep[k]) * wk
			lr += math.Log(3*d+t.dep[k]) * wk
			ws += wk
		}
	}
	if ws <= 0 {
		return 1, 1, false
	}
	return math.Exp((li - lm) / ws), math.Exp((li - lr) / ws), true
}

const tplBlock = 16

// tplBlockStats are the libaom TplDepStats fields this model uses.
// Distortions are pixel SSE, rates in 1/512 bit.
type tplBlockStats struct {
	intraCost, interCost float64
	srcrfDist, recrfDist float64
	srcrfRate, recrfRate float64
	mcDepDist, mcDepRate float64
	ref                  int // display index of the reference, -1 intra
	mvx, mvy             int // full-pel
}

// tplFrameState is the per-frame working state.
type tplFrameState struct {
	f     tplFrame
	src   *padPlane
	srcDS *padPlane
	rec   padPlane
	st    []tplBlockStats
	coded bool // false: reference-only anchor (not propagated into)
}

type tplCtx struct {
	w, h, bs   int // analysed plane size and block size
	cols, rows int
	bitDepth   int
	fast       bool
	threads    int
	frames     map[int]*tplFrameState
}

// tplAnalysis is the libaom tpl_model.c dependency model: every frame of
// the GOP is coded in coding order with a simplified encoder (per block
// the best intra mode from reconstructed neighbours or one full-pel inter
// prediction, a single DCT at the frame's qindex); the reconstruction is
// the reference of later frames, and the distortion / rate that each
// block's reference region saves its dependents is propagated backwards
// (mc_dep_dist / mc_dep_rate). Referenced frames not in order (the
// previous anchor) are first coded intra-only so they have a recon.
// speed >= 8 runs on 2x-downsampled luma with 8x8 blocks, speed <= 2
// uses 8x8 blocks. The result does not depend on threads.
func tplAnalysis(sc *srcCache, frames []*Picture, order []tplFrame, w, h, bitDepth, baseQ, speed, threads int) tplResult {
	res := tplResult{qDelta: make([]int, len(order)), r0: make([]float64, len(order))}
	if baseQ <= 0 || len(order) == 0 {
		return res
	}
	if sc == nil {
		sc = newSrcCache(w, h, 1, 1)
		defer sc.release()
	}
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	t := &tplCtx{bitDepth: bitDepth, fast: speed >= 8, threads: threads, frames: map[int]*tplFrameState{}}
	t.bs, t.w, t.h = tplBlock, w, h
	if t.fast {
		t.bs, t.w, t.h = tplBlock/2, (w+1)>>1, (h+1)>>1
	} else if speed <= 2 {
		t.bs = tplBlock / 2
	}
	t.cols, t.rows = (t.w+t.bs-1)/t.bs, (t.h+t.bs-1)/t.bs
	get := func(d int) (*padPlane, *padPlane) {
		if t.fast {
			return sc.lumaDS(frames[d]), nil
		}
		return sc.plane(frames[d], 0), sc.lumaDS(frames[d])
	}
	pad := srcPad
	if t.fast {
		pad = srcPadDS
	}
	newState := func(f tplFrame, coded bool) *tplFrameState {
		fs := &tplFrameState{f: f, coded: coded}
		fs.src, fs.srcDS = get(f.disp)
		fs.rec = newPadPlane(t.w, t.h, pad)
		fs.st = make([]tplBlockStats, t.cols*t.rows)
		return fs
	}
	defer func() {
		for _, fs := range t.frames {
			putU16(fs.rec.buf)
		}
	}()
	inOrder := map[int]bool{}
	for i := range order {
		if order[i].q <= 0 {
			order[i].q = baseQ
		}
		inOrder[order[i].disp] = true
	}
	// Frames only read their references' finished recon, so each frame is
	// coded as soon as its references are done (independent frames of a
	// layer run concurrently); states are created up front in coding order.
	var seq []*tplFrameState
	for _, f := range order {
		for _, rd := range f.refs {
			if !inOrder[rd] && t.frames[rd] == nil {
				fs := newState(tplFrame{disp: rd, q: f.q}, false)
				t.frames[rd] = fs
				seq = append(seq, fs)
			}
		}
		fs := newState(f, true)
		t.frames[f.disp] = fs
		seq = append(seq, fs)
	}
	done := make(map[*tplFrameState]chan struct{}, len(seq))
	for _, fs := range seq {
		done[fs] = make(chan struct{})
	}
	var wg sync.WaitGroup
	for _, fs := range seq {
		var deps []chan struct{}
		for _, rd := range fs.f.refs {
			if r := t.frames[rd]; r != nil && r != fs {
				deps = append(deps, done[r])
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, d := range deps {
				<-d
			}
			t.codeFrame(fs)
			close(done[fs])
		}()
	}
	wg.Wait()
	for i := len(order) - 1; i >= 0; i-- {
		t.propagate(t.frames[order[i].disp])
	}
	bdIdx := (bitDepth - 8) >> 1
	baseStep := float64(spec.Ac_Qlookup[bdIdx][min(baseQ, 255)])
	scale := 1
	if t.fast {
		scale = 2
	}
	for i, f := range order {
		m := t.mapFor(t.frames[f.disp], scale)
		res.r0[i] = m.r0
		res.maps = append(res.maps, m)
		target := baseStep * math.Sqrt(m.r0)
		q := baseQ
		for q > 1 && float64(spec.Ac_Qlookup[bdIdx][q-1]) >= target {
			q--
		}
		res.qDelta[i] = max(q-baseQ, -baseQ/2)
	}
	return res
}

// lambda returns the RD multiplier of qindex q (cost units of fe.rd).
func (t *tplCtx) lambda(q int) float64 { return float64(lambdaFor(min(max(q, 1), 255), t.bitDepth)) }

// tplCost is fe.rd in float: dist << (costShift+4) + lambda * rate.
func tplCost(lambda, rate, dist float64) float64 {
	return dist*float64(int64(1)<<(costShift+4)) + lambda*rate
}

// mapFor builds the frame's tplMap and r0 (get_frame_importance).
func (t *tplCtx) mapFor(fs *tplFrameState, scale int) *tplMap {
	n := len(fs.st)
	m := &tplMap{bs: t.bs * scale, cols: t.cols, rows: t.rows, dist: make([]float64, n), dep: make([]float64, n), w: make([]float64, n)}
	lam := t.lambda(fs.f.q)
	var li, lm float64
	ws := 1.0
	for k := range fs.st {
		s := &fs.st[k]
		d := max(tplCost(lam, 0, s.recrfDist), 1)
		dep := max(tplCost(lam, s.mcDepRate, s.mcDepDist), 0)
		m.dist[k], m.dep[k], m.w[k] = d, dep, s.srcrfDist
		li += math.Log(d) * s.srcrfDist
		lm += math.Log(d+dep) * s.srcrfDist
		ws += s.srcrfDist
	}
	m.r0 = math.Exp((li - lm) / ws)
	return m
}

// codeFrame runs mode estimation over the frame in a row wavefront (block
// (r, c) starts once row r-1 finished block c+1) and pads the recon.
func (t *tplCtx) codeFrame(fs *tplFrameState) {
	nw := min(t.threads, t.rows)
	if nw <= 1 {
		var s tplScratch
		for r := 0; r < t.rows; r++ {
			for c := 0; c < t.cols; c++ {
				t.codeBlock(fs, r, c, &s)
			}
		}
	} else {
		rs := newRowSync(t.rows)
		var next int
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := 0; i < nw; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var s tplScratch
				for {
					mu.Lock()
					r := next
					next++
					mu.Unlock()
					if r >= t.rows {
						return
					}
					for c := 0; c < t.cols; c++ {
						rs.wait(r-1, min(c+2, t.cols))
						t.codeBlock(fs, r, c, &s)
						rs.done(r, c+1)
					}
				}
			}()
		}
		wg.Wait()
	}
	fs.rec.extend()
}

type tplScratch struct {
	pred, tmp    [tplBlock * tplBlock]uint16
	resid        [tplBlock * tplBlock]int16
	coef, lv, dq [tplBlock * tplBlock]int32
	above, left  [2 * tplBlock]uint16
}

var tplIntraModes = []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.SMOOTH_PRED, spec.SMOOTH_V_PRED, spec.SMOOTH_H_PRED, spec.PAETH_PRED,
	spec.D45_PRED, spec.D135_PRED, spec.D113_PRED, spec.D157_PRED, spec.D203_PRED, spec.D67_PRED}

// codeBlock is libaom mode_estimation for one block.
func (t *tplCtx) codeBlock(fs *tplFrameState, r, c int, s *tplScratch) {
	bs := t.bs
	bx, by := c*bs, r*bs
	st := &fs.st[r*t.cols+c]
	*st = tplBlockStats{ref: -1}
	src := fs.src.row(bx, by)
	sst := fs.src.stride
	n := bs * bs
	pred := s.pred[:n]

	t.edges(fs, r, c, s)
	p := ipred.Params{HaveLeft: c > 0, HaveAbove: r > 0, AboveInFrame: t.w - bx, LeftInFrame: t.h - by}
	topLeft := t.topLeft(fs, r, c)
	bestIntra, bestMode := int64(math.MaxInt64), spec.DC_PRED
	for _, mode := range tplIntraModes {
		ipred.Predict(pred, bs, mode, bs, bs, s.above[:2*bs], s.left[:2*bs], topLeft, &p, t.bitDepth)
		if v := encdsp.SATD(src, sst, pred, bs, bs, bs); v < bestIntra {
			bestIntra, bestMode = v, mode
		}
	}
	st.intraCost = float64(max(bestIntra, 1))

	bestInter, bestRef, bmx, bmy := int64(math.MaxInt64), -1, 0, 0
	for _, rd := range fs.f.refs {
		ref := t.frames[rd]
		if ref == nil {
			continue
		}
		var mx, my int
		if t.fast {
			mx, my, _ = fullSearch(fs.src, ref.src, bx, by, bs, bs, 0, 0, 4)
		} else {
			mx, my = tplFullPel(fs.src, ref.src, fs.srcDS, ref.srcDS, bx, by, bs)
		}
		v := encdsp.SATD(src, sst, ref.src.row(bx+mx, by+my), ref.src.stride, bs, bs)
		if v < bestInter {
			bestInter, bestRef, bmx, bmy = v, rd, mx, my
		}
	}
	if bestRef >= 0 && bestInter < bestIntra {
		ref := t.frames[bestRef]
		st.ref, st.mvx, st.mvy = bestRef, bmx, bmy
		st.interCost = float64(max(bestInter, 1))
		copyU16(pred, bs, ref.src.row(bx+bmx, by+bmy), ref.src.stride, bs, bs)
		st.srcrfRate, st.srcrfDist = t.txfmQuant(fs, bx, by, pred, s, false)
		copyU16(pred, bs, ref.rec.row(bx+bmx, by+bmy), ref.rec.stride, bs, bs)
		st.recrfRate, st.recrfDist = t.txfmQuant(fs, bx, by, pred, s, true)
	} else {
		st.interCost = st.intraCost
		ipred.Predict(pred, bs, bestMode, bs, bs, s.above[:2*bs], s.left[:2*bs], topLeft, &p, t.bitDepth)
		st.recrfRate, st.recrfDist = t.txfmQuant(fs, bx, by, pred, s, true)
		st.srcrfRate, st.srcrfDist = st.recrfRate, st.recrfDist
	}
	st.recrfDist = max(st.recrfDist, st.srcrfDist)
	st.recrfRate = max(st.recrfRate, st.srcrfRate)
}

func copyU16(dst []uint16, dstStride int, src []uint16, srcStride, w, h int) {
	for y := 0; y < h; y++ {
		copy(dst[y*dstStride:y*dstStride+w], src[y*srcStride:y*srcStride+w])
	}
}

// edges gathers the intra edge samples of block (r, c) from the recon
// with the spec substitution rules (7.11.2).
func (t *tplCtx) edges(fs *tplFrameState, r, c int, s *tplScratch) {
	bs := t.bs
	bx, by := c*bs, r*bs
	base := 1 << uint(t.bitDepth-1)
	above, left := s.above[:2*bs], s.left[:2*bs]
	rec := &fs.rec
	haveA, haveL := r > 0, c > 0
	switch {
	case haveA:
		row := rec.row(bx, by-1)
		lim := min(bs, t.w-bx)
		if c+1 < t.cols {
			lim = min(2*bs, t.w-bx)
		}
		lim = max(lim, 1)
		copy(above[:lim], row[:lim])
		for i := lim; i < 2*bs; i++ {
			above[i] = above[lim-1]
		}
	case haveL:
		v := rec.row(bx-1, by)[0]
		for i := range above {
			above[i] = v
		}
	default:
		for i := range above {
			above[i] = uint16(base - 1)
		}
	}
	switch {
	case haveL:
		lim := max(min(bs, t.h-by), 1)
		for i := 0; i < lim; i++ {
			left[i] = rec.row(bx-1, by+i)[0]
		}
		for i := lim; i < 2*bs; i++ {
			left[i] = left[lim-1]
		}
	case haveA:
		v := rec.row(bx, by-1)[0]
		for i := range left {
			left[i] = v
		}
	default:
		for i := range left {
			left[i] = uint16(base + 1)
		}
	}
}

func (t *tplCtx) topLeft(fs *tplFrameState, r, c int) uint16 {
	bs := t.bs
	bx, by := c*bs, r*bs
	switch {
	case r > 0 && c > 0:
		return fs.rec.row(bx-1, by-1)[0]
	case r > 0:
		return fs.rec.row(bx, by-1)[0]
	case c > 0:
		return fs.rec.row(bx-1, by)[0]
	}
	return uint16(1 << uint(t.bitDepth-1))
}

// txfmQuant codes src - pred with one DCT at the frame's qindex and
// returns (rate, recon SSE); with recon the reconstruction is stored.
func (t *tplCtx) txfmQuant(fs *tplFrameState, bx, by int, pred []uint16, s *tplScratch, recon bool) (float64, float64) {
	bs := t.bs
	n := bs * bs
	src := fs.src.row(bx, by)
	sst := fs.src.stride
	encdsp.Residual(s.resid[:n], bs, src, sst, pred, bs, bs, bs)
	txSz := spec.TX_16X16
	if bs == 8 {
		txSz = spec.TX_8X8
	}
	fdct.Forward(s.coef[:n], s.resid[:n], bs, txSz, spec.DCT_DCT, t.bitDepth)
	bdIdx := (t.bitDepth - 8) >> 1
	q := min(max(fs.f.q, 1), 255)
	dcQ, acQ := int(spec.Dc_Qlookup[bdIdx][q]), int(spec.Ac_Qlookup[bdIdx][q])
	scan := scanFor(txSz, spec.DCT_DCT)
	eob := quantize(s.lv[:], s.coef[:n], n, scan, txSz, dcQ, acQ, 64, 48)
	rate := 1
	for i := 0; i < eob; i++ {
		a := s.lv[scan[i]]
		if a < 0 {
			a = -a
		}
		rate += msb(int(a)+1) + 1 + b2i(a > 0)
	}
	tmp := s.tmp[:n]
	copy(tmp, pred)
	if eob > 0 {
		dequantize(s.dq[:], s.lv[:], n, scan, eob, txSz, dcQ, acQ, t.bitDepth)
		itx.InvTxfmAdd(tmp, bs, s.dq[:n], txSz, spec.DCT_DCT, eob, false, t.bitDepth)
	}
	dist := encdsp.SSE(src, sst, tmp, bs, bs, bs)
	if recon {
		copyU16(fs.rec.row(bx, by), fs.rec.stride, tmp, bs, bs, bs)
	}
	return float64(rate << costShift), float64(max(dist, 1))
}

func msb(v int) int {
	n := -1
	for v > 0 {
		v >>= 1
		n++
	}
	return n
}

// deltaRateCost is av1_delta_rate_cost (rates in 1/512 bit).
func deltaRateCost(deltaRate, recrfDist, srcrfDist float64, pixNum int) float64 {
	if srcrfDist*16 <= 128 {
		return deltaRate
	}
	beta := srcrfDist / recrfDist
	unit := float64(int(1) << costShift)
	dr := deltaRate / unit / float64(pixNum)
	logDen := math.Log2(beta) + 2*dr
	if logDen > math.Log2(10) {
		return math.Log2(1/beta) * float64(pixNum) / 2 * unit
	}
	num := math.Pow(2, logDen)
	den := num*beta + (1-beta)*beta
	return float64(pixNum) * math.Log2(num/den) / 2 * unit
}

// propagate is tpl_model_update for every block of a coded frame.
func (t *tplCtx) propagate(fs *tplFrameState) {
	if !fs.coded {
		return
	}
	bs := t.bs
	pix := bs * bs
	area := float64(pix)
	for k := range fs.st {
		s := &fs.st[k]
		if s.ref < 0 {
			continue
		}
		rs := t.frames[s.ref]
		if rs == nil || !rs.coded {
			continue
		}
		curDepDist := s.recrfDist - s.srcrfDist
		mcDepDist := s.mcDepDist * (s.recrfDist - s.srcrfDist) / s.recrfDist
		deltaRate := s.recrfRate - s.srcrfRate
		mcDepRate := deltaRateCost(s.mcDepRate, s.recrfDist, s.srcrfDist, pix)
		px := (k%t.cols)*bs + s.mvx
		py := (k/t.cols)*bs + s.mvy
		c0, r0 := floorDiv(px, bs), floorDiv(py, bs)
		for dr := 0; dr < 2; dr++ {
			for dc := 0; dc < 2; dc++ {
				cc, rr := c0+dc, r0+dr
				if cc < 0 || rr < 0 || cc >= t.cols || rr >= t.rows {
					continue
				}
				ox := bs - abs(px-cc*bs)
				oy := bs - abs(py-rr*bs)
				if ox <= 0 || oy <= 0 {
					continue
				}
				f := float64(ox*oy) / area
				d := &rs.st[rr*t.cols+cc]
				d.mcDepDist += (curDepDist + mcDepDist) * f
				d.mcDepRate += (deltaRate + mcDepRate) * f
			}
		}
	}
}

// tplFullPel: +-6 coarse search on the downsampled planes, then +-2
// full-pel refinement.
func tplFullPel(cur, ref, curDS, refDS *padPlane, bx, by, bs int) (int, int) {
	dmx, dmy, _ := fullSearch(curDS, refDS, bx/2, by/2, bs/2, bs/2, 0, 0, 6)
	cx, cy := dmx*2, dmy*2
	best := sadAt(cur, ref, bx, by, bs, bs, cx, cy)
	if z := sadAt(cur, ref, bx, by, bs, bs, 0, 0); z <= best {
		best, cx, cy = z, 0, 0
	}
	mx, my, s := fullSearch(cur, ref, bx, by, bs, bs, cx, cy, 2)
	if s < best {
		return mx, my
	}
	return cx, cy
}

func floorDiv(a, b int) int {
	if a >= 0 {
		return a / b
	}
	return -((-a + b - 1) / b)
}

// envPct reads an integer tuning knob from the environment.
func envPct(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}
