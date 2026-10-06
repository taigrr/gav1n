//go:build goexperiment.simd && (amd64 || arm64)

package ipred

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
)

func smooth[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P) {
	var c smoothCoeffs
	smoothPrep(&c, mode, w, h, above, left)
	if !useSIMD {
		smoothScalar(dst, stride, w, h, &c)
		return
	}
	var out [4]int32
	for i := 0; i < h; i++ {
		ra := archsimd.BroadcastInt32x4(c.rA[i])
		rb := archsimd.BroadcastInt32x4(c.rB[i])
		rc := archsimd.BroadcastInt32x4(c.rC[i])
		row := dst[i*stride : i*stride+w]
		for j := 0; j < w; j += 4 {
			ca := archsimd.LoadInt32x4Array((*[4]int32)(c.cA[j : j+4]))
			cb := archsimd.LoadInt32x4Array((*[4]int32)(c.cB[j : j+4]))
			cc := archsimd.LoadInt32x4Array((*[4]int32)(c.cC[j : j+4]))
			v := ra.Mul(ca).Add(rb.Mul(cb)).Add(rc.Add(cc)).ShiftAllRight(uint64(c.sh))
			v.StoreArray(&out)
			r := row[j : j+4 : j+4]
			r[0], r[1], r[2], r[3] = P(out[0]), P(out[1]), P(out[2]), P(out[3])
		}
	}
}

func paeth[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, topLeft P) {
	if !useSIMD {
		paethScalar(dst, stride, w, h, above, left, topLeft)
		return
	}
	tl := int32(topLeft)
	var a, pl [64]int32
	for j := 0; j < w; j++ {
		a[j] = int32(above[j])
		pl[j] = a[j] - tl
		if pl[j] < 0 {
			pl[j] = -pl[j]
		}
	}
	tlv := archsimd.BroadcastInt32x4(tl)
	var out [4]int32
	for i := 0; i < h; i++ {
		l := int32(left[i])
		lv := archsimd.BroadcastInt32x4(l)
		ptop := archsimd.BroadcastInt32x4(l - tl).Abs()
		off := archsimd.BroadcastInt32x4(l - 2*tl)
		row := dst[i*stride : i*stride+w]
		for j := 0; j < w; j += 4 {
			av := archsimd.LoadInt32x4Array((*[4]int32)(a[j : j+4]))
			plv := archsimd.LoadInt32x4Array((*[4]int32)(pl[j : j+4]))
			ptl := av.Add(off).Abs()
			r := av.IfElse(ptop.LessEqual(ptl), tlv)
			r = lv.IfElse(plv.LessEqual(ptop.Min(ptl)), r)
			r.StoreArray(&out)
			d := row[j : j+4 : j+4]
			d[0], d[1], d[2], d[3] = P(out[0]), P(out[1]), P(out[2]), P(out[3])
		}
	}
}

func cflPredict[P pixel.Pixel](dst []P, stride, w, h int, ac []int16, alpha, bitDepth int) {
	if !useSIMD {
		cflScalar(dst, stride, w, h, ac, alpha, bitDepth)
		return
	}
	av := archsimd.BroadcastInt32x4(int32(alpha))
	rnd := archsimd.BroadcastInt32x4(32)
	zero := archsimd.BroadcastInt32x4(0)
	maxV := archsimd.BroadcastInt32x4(int32(1)<<uint(bitDepth) - 1)
	var in, out [4]int32
	for i := 0; i < h; i++ {
		row := dst[i*stride : i*stride+w]
		a := ac[i*w : i*w+w]
		for j := 0; j < w; j += 4 {
			q := a[j : j+4 : j+4]
			d := row[j : j+4 : j+4]
			in = [4]int32{int32(q[0]), int32(q[1]), int32(q[2]), int32(q[3])}
			s := archsimd.LoadInt32x4Array(&in).Mul(av)
			m := s.Abs().Add(rnd).ShiftAllRight(6)
			m = m.IfElse(s.GreaterEqual(zero), zero.Sub(m))
			in = [4]int32{int32(d[0]), int32(d[1]), int32(d[2]), int32(d[3])}
			v := archsimd.LoadInt32x4Array(&in).Add(m).Max(zero).Min(maxV)
			v.StoreArray(&out)
			d[0], d[1], d[2], d[3] = P(out[0]), P(out[1]), P(out[2]), P(out[3])
		}
	}
}
