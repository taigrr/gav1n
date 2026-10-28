package mc

import (
	"sync"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

type interScratch [maxInterRows * MaxBlock]int32

// scratchPool avoids zeroing a large intermediate buffer on every call.
var scratchPool = sync.Pool{New: func() any { return new(interScratch) }}

// filterIndex maps InterpFilter to the Subpel_Filters row, substituting the
// 4-tap variants for blocks of size <= 4 in the filtered direction.
func filterIndex(interpFilter, size int) int {
	if size <= 4 {
		switch interpFilter {
		case spec.EIGHTTAP, spec.EIGHTTAP_SHARP:
			return 4
		case spec.EIGHTTAP_SMOOTH:
			return 5
		}
	}
	return interpFilter
}

// BlockInterPred is the block inter prediction process (7.11.3.4).
//
// dst receives h rows of w prediction values (stride dstStride). ref/refStride
// is the reference plane, lastX/lastY its clamping bounds. x, y are the block
// position in 1/1024 sample units (startX/startY from ScaleMV) and xStep,
// yStep the step sizes. filterX is InterpFilters[..][1] (horizontal), filterY
// is InterpFilters[..][0] (vertical).
func BlockInterPred[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY, x, y, xStep, yStep, w, h, filterX, filterY int, rnd Rounding) {
	fx := filterIndex(filterX, w)
	fy := filterIndex(filterY, h)
	if xStep == scaleOne && yStep == scaleOne {
		predUnscaled(dst, dstStride, ref, refStride, lastX, lastY, x, y, w, h, fx, fy, rnd)
		return
	}
	predScaled(dst, dstStride, ref, refStride, lastX, lastY, x, y, xStep, yStep, w, h, fx, fy, rnd)
}

// loadRow widens src[start .. start+len(row)) into row, clamping indices
// into [0, last].
func loadRow[P pixel.Pixel](row []int32, src []P, start, last int) {
	n := len(row)
	if start >= 0 && start+n-1 <= last {
		s := src[start : start+n]
		for i, v := range s {
			row[i] = int32(v)
		}
		return
	}
	for i := range row {
		row[i] = int32(src[clampInt(start+i, 0, last)])
	}
}

// emuScratch holds an edge-emulated copy of a reference block; it is
// reinterpreted as []uint8 or []uint16 depending on the pixel size.
type emuScratch [(MaxBlock + 7) * (MaxBlock + 7)]uint16

var emuPool = sync.Pool{New: func() any { return new(emuScratch) }}

func emuSlice[P pixel.Pixel](e *emuScratch) []P {
	var z P
	n := len(e) * 2 / int(unsafe.Sizeof(z))
	return unsafe.Slice((*P)(unsafe.Pointer(&e[0])), n)
}

func predUnscaled[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY, x, y, w, h, fx, fy int, rnd Rounding) {
	x0 := x >> spec.SCALE_SUBPEL_BITS
	y0 := y >> spec.SCALE_SUBPEL_BITS
	phaseX := (x >> 6) & spec.SUBPEL_MASK
	phaseY := (y >> 6) & spec.SUBPEL_MASK
	r0, r1 := rnd.Round0, rnd.Round1

	bl, br := 0, 0
	if phaseX != 0 {
		bl, br = 3, 4
	}
	bt, bb := 0, 0
	if phaseY != 0 {
		bt, bb = 3, 4
	}
	src, stride := ref, refStride
	base := y0*refStride + x0
	if x0-bl < 0 || x0+w-1+br > lastX || y0-bt < 0 || y0+h-1+bb > lastY {
		e := emuPool.Get().(*emuScratch)
		defer emuPool.Put(e)
		emu := emuSlice[P](e)
		ew := w + 7
		for r := range h + 7 {
			srcRow := ref[clampInt(y0+r-3, 0, lastY)*refStride:]
			d := emu[r*ew : r*ew+ew]
			for i := range d {
				d[i] = srcRow[clampInt(x0-3+i, 0, lastX)]
			}
		}
		src, stride = emu, ew
		base = 3*ew + 3
	}

	switch {
	case phaseX == 0 && phaseY == 0:
		// Integer MV: Round2(Round2(p<<7, r0)<<7, r1) == p << InterPostRound.
		widenBlock(dst, dstStride, src[base:], stride, w, h, uint(rnd.PostRound))
	case phaseY == 0:
		hf := &spec.Subpel_Filters[fx][phaseX]
		r2 := r1 - spec.FILTER_BITS
		hBlock(dst, dstStride, src[base-3:], stride, w, h, hf, r0, r2)
	default:
		scratch := scratchPool.Get().(*interScratch)
		defer scratchPool.Put(scratch)
		inter := scratch[:]
		vf := &spec.Subpel_Filters[fy][phaseY]
		if phaseX == 0 {
			widenBlock(inter, w, src[base-3*stride:], stride, w, h+7, uint(spec.FILTER_BITS-r0))
		} else {
			hf := &spec.Subpel_Filters[fx][phaseX]
			hBlock(inter, w, src[base-3*stride-3:], stride, w, h+7, hf, r0, 0)
		}
		vFilter(dst, dstStride, inter[:(h+7)*w], w, h, vf, r1)
	}
}

func widenBlockScalar[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, sh uint) {
	for r := range h {
		widenScalar(d[r*dStride:r*dStride+w], s[r*sStride:r*sStride+w], sh)
	}
}

// hBlockScalar horizontally filters h rows; s points at column -3 of row 0.
func hBlockScalar[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, f *[8]int16, r0, r2 int) {
	var row [MaxBlock + 8]int32
	for r := range h {
		widenScalar(row[:w+7], s[r*sStride:r*sStride+w+7], 0)
		hFilter2(d[r*dStride:r*dStride+w], row[:w+7], f, r0, r2)
	}
}

func widenScalar[P pixel.Pixel](d []int32, s []P, sh uint) {
	s = s[:len(d)]
	for i, v := range s {
		d[i] = int32(v) << sh
	}
}

func hFilterScalar(out, row []int32, f *[8]int16, r0, r2 int) {
	f0, f1, f2, f3 := int32(f[0]), int32(f[1]), int32(f[2]), int32(f[3])
	f4, f5, f6, f7 := int32(f[4]), int32(f[5]), int32(f[6]), int32(f[7])
	for c := range out {
		s := row[c : c+8 : c+8]
		sum := f0*s[0] + f1*s[1] + f2*s[2] + f3*s[3] + f4*s[4] + f5*s[5] + f6*s[6] + f7*s[7]
		out[c] = round2(round2(sum, r0), r2)
	}
}

func vFilterScalar(dst []int32, dstStride int, inter []int32, w, h int, f *[8]int16, r1 int) {
	f0, f1, f2, f3 := int32(f[0]), int32(f[1]), int32(f[2]), int32(f[3])
	f4, f5, f6, f7 := int32(f[4]), int32(f[5]), int32(f[6]), int32(f[7])
	for r := range h {
		s0 := inter[r*w : r*w+w]
		s1 := inter[(r+1)*w : (r+1)*w+w]
		s2 := inter[(r+2)*w : (r+2)*w+w]
		s3 := inter[(r+3)*w : (r+3)*w+w]
		s4 := inter[(r+4)*w : (r+4)*w+w]
		s5 := inter[(r+5)*w : (r+5)*w+w]
		s6 := inter[(r+6)*w : (r+6)*w+w]
		s7 := inter[(r+7)*w : (r+7)*w+w]
		d := dst[r*dstStride : r*dstStride+w]
		for c := range d {
			sum := f0*s0[c] + f1*s1[c] + f2*s2[c] + f3*s3[c] + f4*s4[c] + f5*s5[c] + f6*s6[c] + f7*s7[c]
			d[c] = round2(sum, r1)
		}
	}
}

func predScaled[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY, x, y, xStep, yStep, w, h, fx, fy int, rnd Rounding) {
	if predScaledSIMD(dst, dstStride, ref, refStride, lastX, lastY, x, y, xStep, yStep, w, h, fx, fy, rnd) {
		return
	}
	scratch := scratchPool.Get().(*interScratch)
	defer scratchPool.Put(scratch)
	inter := scratch[:]
	var colBase [MaxBlock]int
	var colFilt [MaxBlock]*[8]int16
	interH := (((h-1)*yStep + scaleOne - 1) >> spec.SCALE_SUBPEL_BITS) + 8
	for c := range w {
		p := x + xStep*c
		colBase[c] = (p >> spec.SCALE_SUBPEL_BITS) - 3
		colFilt[c] = &spec.Subpel_Filters[fx][(p>>6)&spec.SUBPEL_MASK]
	}
	y0 := y >> spec.SCALE_SUBPEL_BITS
	r0, r1 := rnd.Round0, rnd.Round1
	for r := range interH {
		srcRow := ref[clampInt(y0+r-3, 0, lastY)*refStride:]
		out := inter[r*w : r*w+w]
		for c := range out {
			f := colFilt[c]
			base := colBase[c]
			var sum int32
			if base >= 0 && base+7 <= lastX {
				s := srcRow[base : base+8 : base+8]
				for t := range 8 {
					sum += int32(f[t]) * int32(s[t])
				}
			} else {
				for t := range 8 {
					sum += int32(f[t]) * int32(srcRow[clampInt(base+t, 0, lastX)])
				}
			}
			out[c] = round2(sum, r0)
		}
	}
	for r := range h {
		p := (y & (scaleOne - 1)) + yStep*r
		f := &spec.Subpel_Filters[fy][(p>>6)&spec.SUBPEL_MASK]
		base := (p >> spec.SCALE_SUBPEL_BITS) * w
		d := dst[r*dstStride : r*dstStride+w]
		for c := range d {
			var sum int32
			for t := range 8 {
				sum += int32(f[t]) * inter[base+t*w+c]
			}
			d[c] = round2(sum, r1)
		}
	}
}

// PredictSingle fuses BlockInterPred and Put for a single-reference,
// non-interintra prediction (rnd must be RoundingVars(bitDepth, false)):
// integer-MV unscaled blocks fully inside the reference become a plain copy.
func PredictSingle[P pixel.Pixel](dst []P, dstStride int, ref []P, refStride, lastX, lastY, x, y, xStep, yStep, w, h, filterX, filterY, bitDepth int, rnd Rounding) {
	if xStep == scaleOne && yStep == scaleOne && x&(scaleOne-1) < 64 && y&(scaleOne-1) < 64 {
		x0 := x >> spec.SCALE_SUBPEL_BITS
		y0 := y >> spec.SCALE_SUBPEL_BITS
		if x0 >= 0 && x0+w-1 <= lastX && y0 >= 0 && y0+h-1 <= lastY {
			for r := range h {
				o := (y0+r)*refStride + x0
				copy(dst[r*dstStride:r*dstStride+w], ref[o:o+w])
			}
			return
		}
	}
	scratch := scratchPool.Get().(*interScratch)
	defer scratchPool.Put(scratch)
	pred := scratch[:w*h]
	BlockInterPred(pred, w, ref, refStride, lastX, lastY, x, y, xStep, yStep, w, h, filterX, filterY, rnd)
	Put(dst, dstStride, pred, w, w, h, bitDepth)
}
