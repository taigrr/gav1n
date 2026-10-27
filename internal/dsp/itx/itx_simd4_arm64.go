//go:build goexperiment.simd

package itx

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/spec"
)

func transpose4(a, b, c, d vec) (vec, vec, vec, vec) {
	p0, p1 := a.InterleaveLo(c), a.InterleaveHi(c)
	p2, p3 := b.InterleaveLo(d), b.InterleaveHi(d)
	return p0.InterleaveLo(p2), p0.InterleaveHi(p2), p1.InterleaveLo(p3), p1.InterleaveHi(p3)
}

var (
	k2896V   = broadcast(2896)
	k2048V   = broadcast(2048)
	kSh12V   = broadcast(-12)
	k8V      = broadcast(8)
	kSh4V    = broadcast(-4)
	zeroVec4 vec
)

// inverse2D4 is inverse2DSIMD for 4 lanes: the row pass loads 4x4 blocks
// and transposes them in registers instead of gathering through memory.
// NEON right shifts are shifts by a negated (hoisted) count vector.
func inverse2D4(res, coeffs []int32, txSz, rk, ck, bitDepth int) {
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	tw, th := min(w, 32), min(h, 32)
	rowShift := int32(spec.Transform_Row_Shift[txSz])
	rmax := int32(1)<<(bitDepth+7) - 1
	cmax := int32(1)<<(max(bitDepth+6, 16)-1) - 1
	rect := log2W-log2H == 1 || log2H-log2W == 1

	rlo, rhi := broadcast(-rmax-1), broadcast(rmax)
	clo, chi := broadcast(-cmax-1), broadcast(cmax)
	rrnd := broadcast(int32(1) << rowShift >> 1)
	rsh := broadcast(-rowShift)
	res = res[:w*h]
	coeffs = coeffs[:tw*th]

	var t [64]vec
	for i0 := 0; i0 < th; i0 += 4 {
		blk := coeffs[i0*tw : (i0+4)*tw]
		acc := zeroVec4
		for j := 0; j < len(blk); j += 4 {
			acc = acc.Or(archsimd.LoadInt32x4(blk[j:]))
		}
		if acc.ToBits().ReshapeToUint64s().GetElem(0)|acc.ToBits().ReshapeToUint64s().GetElem(1) == 0 {
			continue
		}
		r0, r1, r2, r3 := blk[:tw], blk[tw:2*tw], blk[2*tw:3*tw], blk[3*tw:]
		for j := 0; j < tw; j += 4 {
			a, b, c, d := transpose4(loadSlice(r0[j:]), loadSlice(r1[j:]), loadSlice(r2[j:]), loadSlice(r3[j:]))
			if rect {
				a = a.Mul(k2896V).Add(k2048V).Shift(kSh12V)
				b = b.Mul(k2896V).Add(k2048V).Shift(kSh12V)
				c = c.Mul(k2896V).Add(k2048V).Shift(kSh12V)
				d = d.Mul(k2896V).Add(k2048V).Shift(kSh12V)
			}
			t[j], t[j+1], t[j+2], t[j+3] = a, b, c, d
		}
		clear(blk)
		for j := tw; j < w; j++ {
			t[j] = zeroVec4
		}
		runVKernel(rk, log2W, &t, rlo, rhi)
		o0 := res[i0*w : (i0+1)*w]
		o1 := res[(i0+1)*w : (i0+2)*w]
		o2 := res[(i0+2)*w : (i0+3)*w]
		o3 := res[(i0+3)*w : (i0+4)*w]
		for j := 0; j < w; j += 4 {
			a := t[j].Add(rrnd).Shift(rsh).Max(clo).Min(chi)
			b := t[j+1].Add(rrnd).Shift(rsh).Max(clo).Min(chi)
			c := t[j+2].Add(rrnd).Shift(rsh).Max(clo).Min(chi)
			d := t[j+3].Add(rrnd).Shift(rsh).Max(clo).Min(chi)
			a, b, c, d = transpose4(a, b, c, d)
			a.Store(o0[j:])
			b.Store(o1[j:])
			c.Store(o2[j:])
			d.Store(o3[j:])
		}
	}

	for j0 := 0; j0 < w; j0 += 4 {
		for i := range h {
			t[i] = loadSlice(res[i*w+j0:])
		}
		runVKernel(ck, log2H, &t, clo, chi)
		for i := range h {
			t[i].Add(k8V).Shift(kSh4V).Store(res[i*w+j0:])
		}
	}
}
