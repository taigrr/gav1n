package encoder

import (
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// lrMaxSpeed is the fastest speed preset that searches loop restoration.
const lrMaxSpeed = 6

// lrUnit holds the coded parameters of one restoration unit.
type lrUnit struct {
	typ    uint8
	wiener [2][3]int8
	sgrSet uint8
	xqd    [2]int8
}

// lrSeg is a run of plane rows of one unit row inside one LR stripe.
type lrSeg struct{ y0, y1, stripe int }

type lrPlane struct {
	frameType            int
	unitSize, rows, cols int
	planeW, planeH       int
	units                []lrUnit
	segs                 [][]lrSeg
}

// lrState is the per-frame loop restoration state of the encoder.
type lrState[P pixel.Pixel] struct {
	active bool
	cur    [3][]P // deblocked, pre-CDEF reconstruction
	out    [3][]P
	planes [3]lrPlane
	frame  [3]lrFrame[P]
	// superres: upscaled CDEF output / deblocked frame; out is then the
	// full-size reference.
	superres      bool
	upCdef, upCur [3][]P
}

func (fe *frameEnc[P]) lrAllowed() bool {
	return fe.seq.restoration && !fe.lossless && !fe.sp.noLR && fe.lrFrameOK()
}

// saveLRCur keeps a copy of the deblocked frame for the stripe boundaries.
func (fe *frameEnc[P]) saveLRCur() {
	if fe.lr == nil {
		fe.lr = &lrState[P]{}
	}
	fe.lr.active = false
	if !fe.lrAllowed() {
		return
	}
	for p := 0; p < fe.numPlanes; p++ {
		fe.lr.cur[p] = append(fe.lr.cur[p][:0], fe.rec[p].pix...)
	}
}

func lrCountUnits(unitSize, size int) int {
	return max((size+(unitSize>>1))/unitSize, 1)
}

func (fe *frameEnc[P]) lrNewPlane(p, unitSize int) *lrPlane {
	lp := &lrPlane{}
	_, subY := fe.planeSub(p)
	lp.unitSize = unitSize
	lp.planeW, lp.planeH = fe.lr.frame[p].w, fe.lr.frame[p].h
	lp.rows = lrCountUnits(unitSize, lp.planeH)
	lp.cols = lrCountUnits(unitSize, lp.planeW)
	lp.units = make([]lrUnit, lp.rows*lp.cols)
	lp.segs = make([][]lrSeg, lp.rows)
	numRows := (fe.seq.height + spec.MI_SIZE - 1) / spec.MI_SIZE
	for r := 0; r < numRows; r++ {
		ur := min(lp.rows-1, ((r*spec.MI_SIZE+8)>>uint(subY))/unitSize)
		stripe := (r + 2) / 16
		y0 := (r * spec.MI_SIZE) >> uint(subY)
		y1 := min(((r+1)*spec.MI_SIZE)>>uint(subY), lp.planeH)
		if y1 <= y0 {
			continue
		}
		s := lp.segs[ur]
		if n := len(s); n > 0 && s[n-1].stripe == stripe && s[n-1].y1 == y0 {
			s[n-1].y1 = y1
		} else {
			s = append(s, lrSeg{y0, y1, stripe})
		}
		lp.segs[ur] = s
	}
	return lp
}

func (lp *lrPlane) unitX(uc int) (int, int) {
	x0 := uc * lp.unitSize
	x1 := min((uc+1)*lp.unitSize, lp.planeW)
	if uc == lp.cols-1 {
		x1 = lp.planeW
	}
	return x0, x1
}

// lrSource builds the padded get-source-sample block of segment sg.
func (fe *frameEnc[P]) lrSource(dst []P, p int, sg lrSeg, x0, w int) {
	_, subY := fe.planeSub(p)
	f := &fe.lr.frame[p]
	planeW, planeH := f.w, f.h
	sf := &lr.SourceFrame[P]{
		Cdef: f.cdef, CdefStride: f.stride,
		Cur: f.cur, CurStride: f.stride,
		PlaneEndX: planeW - 1, PlaneEndY: planeH - 1,
	}
	sf.StripeStartY = (-8 + sg.stripe*64) >> uint(subY)
	sf.StripeEndY = sf.StripeStartY + (64 >> uint(subY)) - 1
	lr.BuildSource(dst, w+2*lr.Pad, sf, x0, sg.y0, w, sg.y1-sg.y0)
}

// lrParallel runs fn(i) for i in [0, n) on fe.threads workers.
func lrParallel[W any](threads, n int, fn func(ws *W, i int)) {
	workers := max(min(threads, n), 1)
	var next atomic.Int32
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ws := new(W)
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(ws, i)
			}
		}()
	}
	wg.Wait()
}

type lrApplyWork[P pixel.Pixel] struct {
	s   lr.Scratch
	src []P
}

// lrApply filters fe.rec with the chosen unit parameters (spec 7.17).
func (fe *frameEnc[P]) lrApply() {
	st := fe.lr
	type job struct{ p, ur int }
	var jobs []job
	for p := 0; p < fe.numPlanes; p++ {
		if st.planes[p].frameType == spec.RESTORE_NONE && !st.superres {
			continue
		}
		st.out[p] = append(st.out[p][:0], st.frame[p].cdef...)
		if st.planes[p].frameType == spec.RESTORE_NONE {
			continue
		}
		for ur := range st.planes[p].rows {
			jobs = append(jobs, job{p, ur})
		}
	}
	lrParallel(fe.threads, len(jobs), func(ws *lrApplyWork[P], i int) {
		p, ur := jobs[i].p, jobs[i].ur
		lp := &st.planes[p]
		stride := st.frame[p].stride
		for uc := range lp.cols {
			u := &lp.units[ur*lp.cols+uc]
			if u.typ == spec.RESTORE_NONE {
				continue
			}
			x0, x1 := lp.unitX(uc)
			w := x1 - x0
			for _, sg := range lp.segs[ur] {
				h := sg.y1 - sg.y0
				ss := w + 2*lr.Pad
				if n := ss * (h + 2*lr.Pad); cap(ws.src) < n {
					ws.src = make([]P, n)
				}
				fe.lrSource(ws.src, p, sg, x0, w)
				o := st.out[p][sg.y0*stride+x0:]
				switch u.typ {
				case spec.RESTORE_WIENER:
					v := [3]int{int(u.wiener[0][0]), int(u.wiener[0][1]), int(u.wiener[0][2])}
					hc := [3]int{int(u.wiener[1][0]), int(u.wiener[1][1]), int(u.wiener[1][2])}
					lr.Wiener(o, stride, ws.src, ss, w, h, v, hc, fe.bitDepth, &ws.s)
				case spec.RESTORE_SGRPROJ:
					lr.SelfGuided(o, stride, ws.src, ss, w, h, int(u.sgrSet),
						[2]int{int(u.xqd[0]), int(u.xqd[1])}, fe.bitDepth, &ws.s)
				}
			}
		}
	})
	for p := 0; p < fe.numPlanes; p++ {
		if st.planes[p].frameType != spec.RESTORE_NONE && !st.superres {
			copy(fe.rec[p].pix, st.out[p])
		}
	}
}
