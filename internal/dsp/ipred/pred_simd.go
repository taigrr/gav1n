//go:build goexperiment.simd && (amd64 || arm64)

package ipred

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

// loadP loads n (4 or 8) pixels of row widened to 16-bit lanes.
func loadP[P pixel.Pixel](row []P, n int) u16 {
	_ = row[n-1]
	p := unsafe.Pointer(unsafe.SliceData(row))
	if unsafe.Sizeof(P(0)) == 1 {
		if n == 8 {
			return loadU8x8((*[8]uint8)(p))
		}
		return loadU8x4((*[4]uint8)(p))
	}
	if n == 8 {
		return archsimd.LoadUint16x8Array((*[8]uint16)(p))
	}
	var t [8]uint16
	copy(t[:4], (*[4]uint16)(p)[:])
	return archsimd.LoadUint16x8Array(&t)
}

func loadI16(a []int16, n int) archsimd.Int16x8 {
	if n == 8 {
		return archsimd.LoadInt16x8Array((*[8]int16)(a[:8]))
	}
	var t [8]int16
	copy(t[:4], a[:4])
	return archsimd.LoadInt16x8Array(&t)
}

func loadW(w []uint8, n int) archsimd.Int16x8 {
	if n == 8 {
		return loadU8x8((*[8]uint8)(w[:8])).ConvertToInt16()
	}
	return loadU8x4((*[4]uint8)(w[:4])).ConvertToInt16()
}

func smooth[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P) {
	if !useSIMD {
		var c smoothCoeffs
		smoothPrep(&c, mode, w, h, above, left)
		smoothScalar(dst, stride, w, h, &c)
		return
	}
	wx, wy := smWeights(w), smWeights(h)
	tr, bl := int32(above[w-1]), int32(left[h-1])
	step := min(w, 8)
	k256 := archsimd.BroadcastInt32x4(256)
	trv := archsimd.BroadcastInt32x4(tr)
	r128 := archsimd.BroadcastInt32x4(128)
	left = left[:h]
	wy = wy[:h]
	for j := 0; j < w; j += step {
		var aLo, aHi, wLo, wHi, cLo, cHi archsimd.Int32x4
		if mode != SmoothH {
			a := loadP(above[j:], step).ConvertToInt16()
			aLo, aHi = a.ExtendLo4ToInt32(), extHi16(a)
		}
		if mode != SmoothV {
			wv := loadW(wx[j:], step)
			wLo, wHi = wv.ExtendLo4ToInt32(), extHi16(wv)
			cLo, cHi = k256.Sub(wLo).Mul(trv), k256.Sub(wHi).Mul(trv)
		}
		switch mode {
		case SmoothPred:
			for i, l := range left {
				ra := archsimd.BroadcastInt32x4(int32(wy[i]))
				rb := archsimd.BroadcastInt32x4(int32(l))
				rc := archsimd.BroadcastInt32x4((256-int32(wy[i]))*bl + 256)
				lo := ra.Mul(aLo).Add(rb.Mul(wLo)).Add(rc.Add(cLo)).ShiftAllRight(9)
				hi := ra.Mul(aHi).Add(rb.Mul(wHi)).Add(rc.Add(cHi)).ShiftAllRight(9)
				put(dst[i*stride+j:], pack32(lo, hi), step)
			}
		case SmoothV:
			for i, wyi := range wy {
				ra := archsimd.BroadcastInt32x4(int32(wyi))
				rc := archsimd.BroadcastInt32x4((256-int32(wyi))*bl + 128)
				lo := ra.Mul(aLo).Add(rc).ShiftAllRight(8)
				hi := ra.Mul(aHi).Add(rc).ShiftAllRight(8)
				put(dst[i*stride+j:], pack32(lo, hi), step)
			}
		default:
			cLo, cHi = cLo.Add(r128), cHi.Add(r128)
			for i, l := range left {
				rb := archsimd.BroadcastInt32x4(int32(l))
				lo := rb.Mul(wLo).Add(cLo).ShiftAllRight(8)
				hi := rb.Mul(wHi).Add(cHi).ShiftAllRight(8)
				put(dst[i*stride+j:], pack32(lo, hi), step)
			}
		}
	}
}

// paeth works in int16 lanes: |above+left-2*topLeft| <= 2*4095.
func paeth[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, topLeft P) {
	if !useSIMD {
		paethScalar(dst, stride, w, h, above, left, topLeft)
		return
	}
	step := min(w, 8)
	tl := int16(topLeft)
	tlv := archsimd.BroadcastInt16x8(tl)
	var a, pl [8]archsimd.Int16x8
	for j := 0; j < w; j += step {
		v := loadP(above[j:], step).ConvertToInt16()
		a[j/8] = v
		pl[j/8] = v.Sub(tlv).Abs()
	}
	for i := range h {
		l := int16(left[i])
		lv := archsimd.BroadcastInt16x8(l)
		pTop := archsimd.BroadcastInt16x8(l - tl).Abs()
		off := archsimd.BroadcastInt16x8(l - 2*tl)
		row := dst[i*stride : i*stride+w]
		for j := 0; j < w; j += step {
			av := a[j/8]
			pTL := av.Add(off).Abs()
			r := av.IfElse(pTop.LessEqual(pTL), tlv)
			r = lv.IfElse(pl[j/8].LessEqual(pTop.Min(pTL)), r)
			put(row[j:], r.ConvertToUint16(), step)
		}
	}
}

func cflPredict[P pixel.Pixel](dst []P, stride, w, h int, ac []int16, alpha, bitDepth int) {
	if !useSIMD {
		cflScalar(dst, stride, w, h, ac, alpha, bitDepth)
		return
	}
	step := min(w, 8)
	if bitDepth == 8 {
		// |ac| <= 255<<3, so alpha*ac fits int16.
		av := archsimd.BroadcastInt16x8(int16(alpha))
		r32 := archsimd.BroadcastInt16x8(32)
		zero := archsimd.BroadcastInt16x8(0)
		mx := archsimd.BroadcastInt16x8(255)
		for i := range h {
			row := dst[i*stride : i*stride+w]
			a := ac[i*w : i*w+w]
			for j := 0; j < w; j += step {
				s := loadI16(a[j:], step).Mul(av)
				m := s.Abs().Add(r32).ShiftAllRight(6)
				m = m.IfElse(s.GreaterEqual(zero), zero.Sub(m))
				d := loadP(row[j:], step).ConvertToInt16().Add(m).Max(zero).Min(mx)
				put(row[j:], d.ConvertToUint16(), step)
			}
		}
		return
	}
	av := archsimd.BroadcastInt32x4(int32(alpha))
	r32 := archsimd.BroadcastInt32x4(32)
	zero := archsimd.BroadcastInt32x4(0)
	mx := archsimd.BroadcastInt32x4(int32(1)<<uint(bitDepth) - 1)
	f := func(q, d archsimd.Int32x4) archsimd.Int32x4 {
		s := q.Mul(av)
		m := s.Abs().Add(r32).ShiftAllRight(6)
		m = m.IfElse(s.GreaterEqual(zero), zero.Sub(m))
		return d.Add(m).Max(zero).Min(mx)
	}
	for i := range h {
		row := dst[i*stride : i*stride+w]
		a := ac[i*w : i*w+w]
		for j := 0; j < w; j += step {
			q := loadI16(a[j:], step)
			d := loadP(row[j:], step).ConvertToInt16()
			lo := f(q.ExtendLo4ToInt32(), d.ExtendLo4ToInt32())
			hi := f(extHi16(q), extHi16(d))
			put(row[j:], pack32(lo, hi), step)
		}
	}
}
