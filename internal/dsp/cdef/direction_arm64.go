//go:build goexperiment.simd

package cdef

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

func fromB(v archsimd.Uint8x16) archsimd.Int16x8 { return v.ReshapeToUint16s().BitsToInt16() }

// spread places the 8 lanes of r at lanes i..i+7 of a 16-lane (lo, hi) pair.
func spread(r archsimd.Int16x8, i int) (archsimd.Int16x8, archsimd.Int16x8) {
	b := r.ToBits().ReshapeToUint8s()
	var z archsimd.Uint8x16
	switch i {
	case 0:
		return r, archsimd.Int16x8{}
	case 1:
		return fromB(b.ConcatShiftBytesRight(z, 14)), fromB(z.ConcatShiftBytesRight(b, 14))
	case 2:
		return fromB(b.ConcatShiftBytesRight(z, 12)), fromB(z.ConcatShiftBytesRight(b, 12))
	case 3:
		return fromB(b.ConcatShiftBytesRight(z, 10)), fromB(z.ConcatShiftBytesRight(b, 10))
	case 4:
		return fromB(b.ConcatShiftBytesRight(z, 8)), fromB(z.ConcatShiftBytesRight(b, 8))
	case 5:
		return fromB(b.ConcatShiftBytesRight(z, 6)), fromB(z.ConcatShiftBytesRight(b, 6))
	case 6:
		return fromB(b.ConcatShiftBytesRight(z, 4)), fromB(z.ConcatShiftBytesRight(b, 4))
	case 7:
		return fromB(b.ConcatShiftBytesRight(z, 2)), fromB(z.ConcatShiftBytesRight(b, 2))
	}
	panic("cdef: bad spread")
}

type acc16 struct{ lo, hi archsimd.Int16x8 }

func (a *acc16) add(r archsimd.Int16x8, i int) {
	lo, hi := spread(r, i)
	a.lo, a.hi = a.lo.Add(lo), a.hi.Add(hi)
}

// Per-lane weights of the direction costs (7.15.2); they are symmetric, so
// mirrored accumulators use them unchanged.
var (
	wDiag = func() (w [16]int32) {
		for k := range 7 {
			w[k] = int32(spec.Div_Table[k+1])
			w[14-k] = w[k]
		}
		w[7] = 105
		return
	}()
	wOdd = func() (w [16]int32) {
		for k := range 3 {
			w[k] = int32(spec.Div_Table[2*k+2])
			w[10-k] = w[k]
		}
		for k := 3; k < 8; k++ {
			w[k] = 105
		}
		return
	}()
	wFlat = [16]int32{105, 105, 105, 105, 105, 105, 105, 105}
)

func sqDot(v archsimd.Int16x8, w *[16]int32, o int) archsimd.Int32x4 {
	lo := v.MulWidenLo(v).Mul(archsimd.LoadInt32x4Array((*[4]int32)(w[o : o+4])))
	h := v.HiToLo()
	return lo.Add(h.MulWidenLo(h).Mul(archsimd.LoadInt32x4Array((*[4]int32)(w[o+4 : o+8]))))
}

func (a *acc16) cost(w *[16]int32) int {
	return int(sqDot(a.lo, w, 0).Add(sqDot(a.hi, w, 8)).ReduceSum())
}

func loadRow8[P pixel.Pixel](row []P, sh uint64, k128 archsimd.Int16x8) archsimd.Int16x8 {
	_ = row[7]
	p := unsafe.Pointer(unsafe.SliceData(row))
	var v archsimd.Int16x8
	if unsafe.Sizeof(P(0)) == 1 {
		v = archsimd.BroadcastUint64x2(*(*uint64)(p)).ReshapeToUint8s().ExtendLo8ToUint16().BitsToInt16()
	} else {
		v = archsimd.LoadUint16x8Array((*[8]uint16)(p)).ShiftAllRight(sh).BitsToInt16()
	}
	return v.Sub(k128)
}

// directionSIMD is Direction with the partial sums accumulated as shifted
// rows in 16-bit lanes (|sum| <= 8*128) and the costs as weighted dot
// products in 32-bit lanes (the weights scale as 1/count, so every cost is
// below 840*64*128^2 < 2^31).
func directionSIMD[P pixel.Pixel](px []P, off, stride, bitDepth int) (dir, variance int, ok bool) {
	sh := uint64(bitDepth - 8)
	k128 := archsimd.BroadcastInt16x8(128)
	var p0, p1, p3, p4, p5, p7 acc16
	var p6 archsimd.Int16x8
	var zero archsimd.Int16x8
	var cost [8]int
	c2 := 0
	for i := range 8 {
		r := loadRow8(px[off+i*stride:off+i*stride+8], sh, k128)
		rs := int(r.ReduceSum())
		c2 += rs * rs
		p6 = p6.Add(r)
		pr := r.ConcatAddPairs(zero)
		p0.add(r, i)
		p4.add(r, 7-i)
		p1.add(pr, i)
		p3.add(pr, 7-i)
		p5.add(r, 3-i/2)
		p7.add(r, i/2)
	}
	cost[0] = p0.cost(&wDiag)
	cost[4] = p4.cost(&wDiag)
	cost[2] = c2 * 105
	cost[6] = int(sqDot(p6, &wFlat, 0).ReduceSum())
	cost[1] = p1.cost(&wOdd)
	cost[3] = p3.cost(&wOdd)
	cost[5] = p5.cost(&wOdd)
	cost[7] = p7.cost(&wOdd)
	best := 0
	for i := range 8 {
		if cost[i] > best {
			best = cost[i]
			dir = i
		}
	}
	variance = (best - cost[(dir+4)&7]) >> 10
	return dir, variance, true
}
