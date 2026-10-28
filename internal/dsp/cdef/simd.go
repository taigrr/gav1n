//go:build goexperiment.simd && (amd64 || arm64)

package cdef

import (
	"simd/archsimd"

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
	zero := archsimd.BroadcastInt16x8(0)
	vl := archsimd.BroadcastInt16x8(VeryLarge)
	priThr := archsimd.BroadcastInt16x8(int16(pr.priStr))
	secThr := archsimd.BroadcastInt16x8(int16(pr.secStr))
	priAdj, secAdj := mkShift(uint64(pr.priAdj)), mkShift(uint64(pr.secAdj))
	sh15, sh4 := mkShift(15), mkShift(4)
	priTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.priTap0)), archsimd.BroadcastInt16x8(int16(pr.priTap1))}
	secTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.secTap0)), archsimd.BroadcastInt16x8(int16(pr.secTap1))}
	eight := archsimd.BroadcastInt16x8(8)
	rowsPer := 8 / w
	hasPri, hasSec := pr.priStr != 0, pr.secStr != 0
	// As in libaom, the min/max clamp only matters when both primary and
	// secondary taps are active; with one kind of tap the result already
	// lies within the neighbourhood range.
	clip := hasPri && hasSec
	var out [8]int16
	// Primary taps (t=0) for k=0,1 and both signs; secondary taps t=1,2.
	po := [4]int{offs[0], -offs[0], offs[1], -offs[1]}
	so := [8]int{offs[2], -offs[2], offs[3], -offs[3], offs[4], -offs[4], offs[5], -offs[5]}
	for i := 0; i < h; i += rowsPer {
		o := srcOff + i*srcStride
		x := loadRows(src, o, srcStride, w)
		sum, mx, mn := zero, x, x
		if clip {
			for j, d := range po {
				p := loadRows(src, o+d, srcStride, w)
				sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(priTap[j>>1]))
				mx = mx.Max(p.Masked(p.NotEqual(vl)))
				mn = mn.Min(p)
			}
			for j, d := range so {
				p := loadRows(src, o+d, srcStride, w)
				sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(secTap[(j>>1)&1]))
				mx = mx.Max(p.Masked(p.NotEqual(vl)))
				mn = mn.Min(p)
			}
		} else if hasPri {
			for j, d := range po {
				p := loadRows(src, o+d, srcStride, w)
				sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(priTap[j>>1]))
			}
		} else if hasSec {
			for j, d := range so {
				p := loadRows(src, o+d, srcStride, w)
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
