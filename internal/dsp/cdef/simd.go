//go:build goexperiment.simd && (amd64 || arm64)

package cdef

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

// loadRows loads 8 lanes: one row of 8 (w == 8) or two rows of 4.
func loadRows(src []uint16, o, stride, w int) archsimd.Int16x8 {
	if w == 8 {
		return archsimd.LoadUint16x8(src[o : o+8]).ConvertToInt16()
	}
	return ld4x2(src, o, o+stride)
}

// vconstrain is constrain(): sign(d)*min(|d|, max(0, thr-(|d|>>adj))),
// computed as d clamped to [-r, r] with r = max(0, thr-(|d|>>adj)).
func vconstrain(diff archsimd.Int16x8, thr archsimd.Int16x8, adj shiftArg, zero archsimd.Int16x8) archsimd.Int16x8 {
	r := thr.Sub(sra16(diff.Abs(), adj)).Max(zero)
	return diff.Min(r).Max(zero.Sub(r))
}

func filterSIMD[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
	if w == 8 {
		filterSIMD8(dst, dstOff, dstStride, src, srcOff, srcStride, w, h, pr, offs)
	} else {
		filterSIMD4(dst, dstOff, dstStride, src, srcOff, srcStride, w, h, pr, offs)
	}
}

// filterSIMD8 / filterSIMD4 are the filter specialized for 8-wide blocks
// (one row per vector) and 4-wide blocks (two rows per vector), so that
// the tap loads inline.
func filterSIMD8[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
	zero := archsimd.BroadcastInt16x8(0)
	vl := archsimd.BroadcastInt16x8(VeryLarge)
	priThr := archsimd.BroadcastInt16x8(int16(pr.priStr))
	secThr := archsimd.BroadcastInt16x8(int16(pr.secStr))
	priAdj, secAdj := mkShift(uint64(pr.priAdj)), mkShift(uint64(pr.secAdj))
	sh15, sh4 := mkShift(15), mkShift(4)
	priTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.priTap0)), archsimd.BroadcastInt16x8(int16(pr.priTap1))}
	secTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.secTap0)), archsimd.BroadcastInt16x8(int16(pr.secTap1))}
	eight := archsimd.BroadcastInt16x8(8)
	rowsPer := 1
	hasPri, hasSec := pr.priStr != 0, pr.secStr != 0
	// As in libaom, the min/max clamp only matters when both primary and
	// secondary taps are active; with one kind of tap the result already
	// lies within the neighbourhood range.
	clip := hasPri && hasSec
	var out [8]int16
	// Primary taps (t=0) for k=0,1 and both signs; secondary taps t=1,2.
	po := [4]int{offs[0], -offs[0], offs[1], -offs[1]}
	so := [8]int{offs[2], -offs[2], offs[3], -offs[3], offs[4], -offs[4], offs[5], -offs[5]}
	// all tap positions lie inside the padded source (see package doc), so
	// the loads skip bounds checks
	_ = src[srcOff+(h-1)*srcStride+7]
	base := unsafe.Pointer(&src[0])
	po0, po1 := offs[0], offs[1]
	so0, so1, so2, so3 := offs[2], offs[3], offs[4], offs[5]
	pt0, pt1, st0, st1 := priTap[0], priTap[1], secTap[0], secTap[1]
	for i := 0; i < h; i += rowsPer {
		o := srcOff + i*srcStride
		x := ld8(base, o)
		sum, mx, mn := zero, x, x
		if clip {
			var p archsimd.Int16x8
			p = ld8(base, o+po0)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-po0)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+po1)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-po1)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+so0)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-so0)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+so1)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-so1)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+so2)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-so2)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+so3)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld8(base, o+-so3)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
		} else if hasPri {
			for j, d := range po {
				p := ld8(base, o+d)
				sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(priTap[j>>1]))
			}
		} else if hasSec {
			for j, d := range so {
				p := ld8(base, o+d)
				sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(secTap[(j>>1)&1]))
			}
		}
		y := x.Add(sra16(sum.Add(eight).Add(sra16(sum, sh15)), sh4))
		if clip {
			y = y.Max(mn).Min(mx)
		}
		do := dstOff + i*dstStride
		if storeOut(dst, do, dstStride, w, y) {
			continue
		}
		y.StoreArray(&out)
		if w == 8 {
			d := dst[do : do+8 : do+8]
			for j := range 8 {
				d[j] = P(out[j])
			}
		} else {
			d := dst[do : do+4 : do+4]
			for j := range 4 {
				d[j] = P(out[j])
			}
			d = dst[do+dstStride : do+dstStride+4 : do+dstStride+4]
			for j := range 4 {
				d[j] = P(out[4+j])
			}
		}
	}
}

func filterSIMD4[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
	zero := archsimd.BroadcastInt16x8(0)
	vl := archsimd.BroadcastInt16x8(VeryLarge)
	priThr := archsimd.BroadcastInt16x8(int16(pr.priStr))
	secThr := archsimd.BroadcastInt16x8(int16(pr.secStr))
	priAdj, secAdj := mkShift(uint64(pr.priAdj)), mkShift(uint64(pr.secAdj))
	sh15, sh4 := mkShift(15), mkShift(4)
	priTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.priTap0)), archsimd.BroadcastInt16x8(int16(pr.priTap1))}
	secTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.secTap0)), archsimd.BroadcastInt16x8(int16(pr.secTap1))}
	eight := archsimd.BroadcastInt16x8(8)
	rowsPer := 2
	hasPri, hasSec := pr.priStr != 0, pr.secStr != 0
	// As in libaom, the min/max clamp only matters when both primary and
	// secondary taps are active; with one kind of tap the result already
	// lies within the neighbourhood range.
	clip := hasPri && hasSec
	var out [8]int16
	// Primary taps (t=0) for k=0,1 and both signs; secondary taps t=1,2.
	po := [4]int{offs[0], -offs[0], offs[1], -offs[1]}
	so := [8]int{offs[2], -offs[2], offs[3], -offs[3], offs[4], -offs[4], offs[5], -offs[5]}
	// all tap positions lie inside the padded source (see package doc), so
	// the loads skip bounds checks
	_ = src[srcOff+(h-1)*srcStride+3]
	base := unsafe.Pointer(&src[0])
	po0, po1 := offs[0], offs[1]
	so0, so1, so2, so3 := offs[2], offs[3], offs[4], offs[5]
	pt0, pt1, st0, st1 := priTap[0], priTap[1], secTap[0], secTap[1]
	for i := 0; i < h; i += rowsPer {
		o := srcOff + i*srcStride
		x := ld4x2u(base, srcStride, o)
		sum, mx, mn := zero, x, x
		if clip {
			var p archsimd.Int16x8
			p = ld4x2u(base, srcStride, o+po0)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-po0)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+po1)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-po1)
			sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(pt1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+so0)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-so0)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+so1)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-so1)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+so2)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-so2)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st0))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+so3)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
			p = ld4x2u(base, srcStride, o+-so3)
			sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(st1))
			mx = mx.Max(p.Masked(p.NotEqual(vl)))
			mn = mn.Min(p)
		} else if hasPri {
			for j, d := range po {
				p := ld4x2u(base, srcStride, o+d)
				sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(priTap[j>>1]))
			}
		} else if hasSec {
			for j, d := range so {
				p := ld4x2u(base, srcStride, o+d)
				sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(secTap[(j>>1)&1]))
			}
		}
		y := x.Add(sra16(sum.Add(eight).Add(sra16(sum, sh15)), sh4))
		if clip {
			y = y.Max(mn).Min(mx)
		}
		do := dstOff + i*dstStride
		if storeOut(dst, do, dstStride, w, y) {
			continue
		}
		y.StoreArray(&out)
		if w == 8 {
			d := dst[do : do+8 : do+8]
			for j := range 8 {
				d[j] = P(out[j])
			}
		} else {
			d := dst[do : do+4 : do+4]
			for j := range 4 {
				d[j] = P(out[j])
			}
			d = dst[do+dstStride : do+dstStride+4 : do+dstStride+4]
			for j := range 4 {
				d[j] = P(out[4+j])
			}
		}
	}
}

func ld8(base unsafe.Pointer, o int) archsimd.Int16x8 {
	return archsimd.LoadUint16x8Array((*[8]uint16)(unsafe.Add(base, 2*o))).ConvertToInt16()
}

// ld4x2u loads 4 samples at o (lanes 0-3) and 4 at o+stride (lanes 4-7).
func ld4x2u(base unsafe.Pointer, stride, o int) archsimd.Int16x8 {
	x0 := *(*uint64)(unsafe.Add(base, 2*o))
	x1 := *(*uint64)(unsafe.Add(base, 2*(o+stride)))
	return archsimd.LoadUint64x2Array(&[2]uint64{x0, x1}).ReshapeToUint16s().BitsToInt16()
}
