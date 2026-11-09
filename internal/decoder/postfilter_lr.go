package decoder

import (
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

var lrScratchPool = sync.Pool{New: func() any { return new(lrScratch) }}

type lrScratch struct {
	s     lr.Scratch
	src8  []uint8
	src16 []uint16
}

func planePix[P pixel.Pixel](f *Frame, p int) []P {
	var z P
	if _, ok := any(z).(uint8); ok {
		return any(f.Pix8[p]).([]P)
	}
	return any(f.Pix16[p]).([]P)
}

func scratchBuf[P pixel.Pixel](sc *lrScratch, n int) []P {
	var z P
	if _, ok := any(z).(uint8); ok {
		if cap(sc.src8) < n {
			sc.src8 = make([]uint8, n)
		}
		return any(sc.src8[:n]).([]P)
	}
	if cap(sc.src16) < n {
		sc.src16 = make([]uint16, n)
	}
	return any(sc.src16[:n]).([]P)
}

// allocLike returns a pooled frame of size w x h with f's format. Pixel
// contents are stale; MI, pool and refs belong to the new frame.
func (d *Decoder) allocLike(f *Frame, w, h int) *Frame {
	n := d.allocFrame(w, h, f.BitDepth, f.SubX, f.SubY, f.NumPlanes)
	n.RenderW, n.RenderH = f.RenderW, f.RenderH
	n.FrameType, n.ShowableFrame, n.FilmGrain = f.FrameType, f.ShowableFrame, f.FilmGrain
	return n
}

// lrParallel runs fn(i) for i in [0, n) on up to d.threads() goroutines,
// giving each worker its own lrScratch.
func (d *Decoder) lrParallel(n int, fn func(sc *lrScratch, i int)) {
	workers := min(d.innerThreads(), n)
	if workers <= 1 {
		sc := lrScratchPool.Get().(*lrScratch)
		for i := 0; i < n; i++ {
			fn(sc, i)
		}
		lrScratchPool.Put(sc)
		return
	}
	var next atomic.Int32
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc := lrScratchPool.Get().(*lrScratch)
			defer lrScratchPool.Put(sc)
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(sc, i)
			}
		}()
	}
	wg.Wait()
}

// upscaleAndRestore performs super-resolution upscaling (7.16) of the CDEF
// output and of the deblocked frame d.cur, followed by loop restoration
// (7.17). It returns LrFrame (cdef itself when neither applies).
func (d *Decoder) upscaleAndRestore(cdef *Frame) *Frame {
	if !d.fh.UseSuperres && !d.fh.UsesLr {
		return cdef
	}
	if cdef.BitDepth == 8 {
		return upscaleAndRestore[uint8](d, cdef)
	}
	return upscaleAndRestore[uint16](d, cdef)
}

func upscaleAndRestore[P pixel.Pixel](d *Decoder, cdef *Frame) *Frame {
	fh := &d.fh
	cur := d.cur
	if cur == nil {
		cur = cdef
	}
	upCdef, upCur := cdef, cur
	if fh.UseSuperres {
		upCdef = d.allocLike(cdef, fh.UpscaledWidth, fh.FrameHeight)
		jobs := []upscaleJob{{cdef, upCdef}}
		if cur == cdef {
			upCur = upCdef
		} else if fh.UsesLr {
			upCur = d.allocLike(cur, fh.UpscaledWidth, fh.FrameHeight)
			jobs = append(jobs, upscaleJob{cur, upCur})
		}
		upscaleFrames[P](d, jobs)
	}
	if !fh.UsesLr {
		return upCdef
	}
	out := d.allocLike(upCdef, fh.UpscaledWidth, fh.FrameHeight)
	numStripes := (fh.FrameHeight + 8 + 63) / 64
	np := cdef.NumPlanes
	d.lrParallel(np*numStripes, func(sc *lrScratch, i int) {
		RestoreStripe[P](d, sc, out, upCdef, upCur, i%np, i/np)
	})
	if fh.UseSuperres {
		if upCur != upCdef {
			upCur.Unref()
		}
		upCdef.Unref()
	}
	return out
}

type upscaleJob struct{ in, out *Frame }

const upscaleBand = 32

func upscaleFrames[P pixel.Pixel](d *Decoder, jobs []upscaleJob) {
	fh := &d.fh
	type item struct{ job, plane, y0 int }
	var items []item
	for j, jb := range jobs {
		for p := 0; p < jb.in.NumPlanes; p++ {
			subY := 0
			if p > 0 {
				subY = jb.in.SubY
			}
			planeH := (fh.FrameHeight + subY) >> subY
			for y := 0; y < planeH; y += upscaleBand {
				items = append(items, item{j, p, y})
			}
		}
	}
	d.lrParallel(len(items), func(sc *lrScratch, i int) {
		it := items[i]
		UpscaleRows[P](d, sc, jobs[it.job].in, jobs[it.job].out, it.plane, it.y0, it.y0+upscaleBand)
	})
}

// UpscaleRows upscales plane rows [y0, y1) of in into out (spec 7.16).
// Rows are independent, so disjoint ranges may run concurrently.
func UpscaleRows[P pixel.Pixel](d *Decoder, sc *lrScratch, in, out *Frame, p, y0, y1 int) {
	fh := &d.fh
	subX, subY := 0, 0
	if p > 0 {
		subX, subY = in.SubX, in.SubY
	}
	downW := (fh.FrameWidth + subX) >> subX
	upW := (fh.UpscaledWidth + subX) >> subX
	planeH := (fh.FrameHeight + subY) >> subY
	stepX, initX := lr.UpscaleParams(downW, upW)
	maxX := (fh.MiCols>>subX)*spec.MI_SIZE - 1
	src, dst := planePix[P](in, p), planePix[P](out, p)
	ss, ds := in.Stride[p], out.Stride[p]
	for y := y0; y < min(y1, planeH); y++ {
		lr.UpscaleRow(dst[y*ds:y*ds+upW], src[y*ss:y*ss+maxX+1], maxX, stepX, initX, in.BitDepth, &sc.s)
	}
}

func countUnits(unitSize, frameSize int) int {
	return max((frameSize+(unitSize>>1))/unitSize, 1)
}

// RestoreStripe produces the LrFrame rows of plane p that belong to loop
// restoration stripe stripeNum (luma rows [64*stripeNum-8, 64*stripeNum+56)),
// copying unfiltered samples from cdef. Different (plane, stripe) pairs write
// disjoint rows and may run concurrently; cdef and cur are only read.
func RestoreStripe[P pixel.Pixel](d *Decoder, sc *lrScratch, out, cdef, cur *Frame, p, stripeNum int) {
	fh := &d.fh
	subX, subY := 0, 0
	if p > 0 {
		subX, subY = cdef.SubX, cdef.SubY
	}
	planeW := (fh.UpscaledWidth + subX) >> subX
	planeH := (fh.FrameHeight + subY) >> subY
	numRows := (fh.FrameHeight + spec.MI_SIZE - 1) / spec.MI_SIZE
	rStart := max(0, 16*stripeNum-2)
	rEnd := min(16*stripeNum+14, numRows)
	if rStart >= rEnd {
		return
	}
	dst := planePix[P](out, p)
	ds := out.Stride[p]
	cpix := planePix[P](cdef, p)
	cs := cdef.Stride[p]
	if fh.FrameRestorationType[p] == spec.RESTORE_NONE {
		for y := (rStart * spec.MI_SIZE) >> subY; y < min((rEnd*spec.MI_SIZE)>>subY, planeH); y++ {
			copy(dst[y*ds:y*ds+planeW], cpix[y*cs:y*cs+planeW])
		}
		return
	}
	// Only units left unfiltered are copied from CdefFrame below.
	unitSize := fh.LoopRestorationSize[p]
	unitRows := countUnits(unitSize, planeH)
	unitCols := countUnits(unitSize, planeW)
	if d.fs.lrUnitCols[p] > 0 {
		unitCols = d.fs.lrUnitCols[p]
	}
	if d.fs.lrUnitRows[p] > 0 {
		unitRows = d.fs.lrUnitRows[p]
	}
	sf := &lr.SourceFrame[P]{
		Cdef: cpix, CdefStride: cs,
		Cur: planePix[P](cur, p), CurStride: cur.Stride[p],
		PlaneEndX: planeW - 1, PlaneEndY: planeH - 1,
	}
	sf.StripeStartY = (-8 + stripeNum*64) >> subY
	sf.StripeEndY = sf.StripeStartY + (64 >> subY) - 1
	bitDepth := cdef.BitDepth
	unitRowOf := func(r int) int { return min(unitRows-1, ((r*spec.MI_SIZE+8)>>subY)/unitSize) }
	for row := rStart; row < rEnd; {
		unitRow := unitRowOf(row)
		end := row + 1
		for end < rEnd && unitRowOf(end) == unitRow {
			end++
		}
		y0 := (row * spec.MI_SIZE) >> subY
		y1 := min((end*spec.MI_SIZE)>>subY, planeH)
		row = end
		if y1 <= y0 {
			continue
		}
		h := y1 - y0
		for uc := 0; uc < unitCols; uc++ {
			x0 := uc * unitSize
			x1 := min((uc+1)*unitSize, planeW)
			if uc == unitCols-1 {
				x1 = planeW
			}
			if x1 <= x0 {
				continue
			}
			idx := unitRow*unitCols + uc
			rType := int(d.fs.lrType[p][idx])
			if rType == spec.RESTORE_NONE {
				for y := y0; y < y1; y++ {
					copy(dst[y*ds+x0:y*ds+x1], cpix[y*cs+x0:y*cs+x1])
				}
				continue
			}
			w := x1 - x0
			stride := w + 2*lr.Pad
			src := scratchBuf[P](sc, stride*(h+2*lr.Pad))
			lr.BuildSource(src, stride, sf, x0, y0, w, h)
			o := dst[y0*ds+x0:]
			switch rType {
			case spec.RESTORE_WIENER:
				c := d.fs.lrWiener[p][idx]
				v := [3]int{int(c[0][0]), int(c[0][1]), int(c[0][2])}
				hc := [3]int{int(c[1][0]), int(c[1][1]), int(c[1][2])}
				lr.Wiener(o, ds, src, stride, w, h, v, hc, bitDepth, &sc.s)
			case spec.RESTORE_SGRPROJ:
				x := d.fs.lrSgrXqd[p][idx]
				lr.SelfGuided(o, ds, src, stride, w, h, int(d.fs.lrSgrSet[p][idx]),
					[2]int{int(x[0]), int(x[1])}, bitDepth, &sc.s)
			default:
				for y := y0; y < y1; y++ {
					copy(dst[y*ds+x0:y*ds+x1], cpix[y*cs+x0:y*cs+x1])
				}
			}
		}
	}
}
