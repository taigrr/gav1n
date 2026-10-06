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
	var t [8]uint16
	copy(t[:4], src[o:o+4])
	copy(t[4:], src[o+stride:o+stride+4])
	return archsimd.LoadUint16x8Array(&t).ConvertToInt16()
}

func vconstrain(diff archsimd.Int16x8, thr archsimd.Int16x8, adj uint64, zero archsimd.Int16x8) archsimd.Int16x8 {
	a := diff.Abs()
	r := thr.Sub(a.ShiftAllRight(adj)).Max(zero).Min(a)
	return r.Neg().IfElse(diff.Less(zero), r)
}

func filterSIMD[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
	zero := archsimd.BroadcastInt16x8(0)
	vl := archsimd.BroadcastInt16x8(VeryLarge)
	priThr := archsimd.BroadcastInt16x8(int16(pr.priStr))
	secThr := archsimd.BroadcastInt16x8(int16(pr.secStr))
	priAdj, secAdj := uint64(pr.priAdj), uint64(pr.secAdj)
	priTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.priTap0)), archsimd.BroadcastInt16x8(int16(pr.priTap1))}
	secTap := [2]archsimd.Int16x8{archsimd.BroadcastInt16x8(int16(pr.secTap0)), archsimd.BroadcastInt16x8(int16(pr.secTap1))}
	eight := archsimd.BroadcastInt16x8(8)
	rowsPer := 8 / w
	hasPri, hasSec := pr.priStr != 0, pr.secStr != 0
	var out [8]int16
	for i := 0; i < h; i += rowsPer {
		o := srcOff + i*srcStride
		x := loadRows(src, o, srcStride, w)
		sum, mx, mn := zero, x, x
		for k := range 2 {
			for t := range 3 {
				d := offs[t*2+k]
				for _, oo := range [2]int{o + d, o - d} {
					p := loadRows(src, oo, srcStride, w)
					if t == 0 {
						if hasPri {
							sum = sum.Add(vconstrain(p.Sub(x), priThr, priAdj, zero).Mul(priTap[k]))
						}
					} else if hasSec {
						sum = sum.Add(vconstrain(p.Sub(x), secThr, secAdj, zero).Mul(secTap[k]))
					}
					mx = mx.Max(p.Masked(p.NotEqual(vl)))
					mn = mn.Min(p)
				}
			}
		}
		y := x.Add(sum.Add(eight).Add(sum.ShiftAllRight(15)).ShiftAllRight(4)).Max(mn).Min(mx)
		y.StoreArray(&out)
		do := dstOff + i*dstStride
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
