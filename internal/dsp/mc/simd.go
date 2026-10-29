//go:build goexperiment.simd && (amd64 || arm64)

package mc

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

func widenBlock[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, sh uint) {
	if simdOK && w >= 8 {
		switch src := any(s).(type) {
		case []uint8:
			for r := range h {
				dr := d[r*dStride : r*dStride+w]
				sr := src[r*sStride : r*sStride+w]
				if n := widenU8(dr, sr, sh); n < w {
					widenScalar(dr[n:], sr[n:], sh)
				}
			}
			return
		case []uint16:
			for r := range h {
				dr := d[r*dStride : r*dStride+w]
				sr := src[r*sStride : r*sStride+w]
				if n := widenU16(dr, sr, sh); n < w {
					widenScalar(dr[n:], sr[n:], sh)
				}
			}
			return
		}
	}
	widenBlockScalar(d, dStride, s, sStride, w, h, sh)
}

func hBlock[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, f *[8]int16, r0, r2 int) {
	if simdOK && w == 4 {
		if src, ok := any(s).([]uint8); ok && hBlockU8(d, dStride, src, sStride, w, h, f, r0, r2) {
			return
		}
	}
	if !simdOK || w < 8 {
		hBlockScalar(d, dStride, s, sStride, w, h, f, r0, r2)
		return
	}
	var row [MaxBlock + 8]int32
	n := w + 7
	switch src := any(s).(type) {
	case []uint8:
		if hBlockU8(d, dStride, src, sStride, w, h, f, r0, r2) {
			return
		}
		for r := range h {
			sr := src[r*sStride : r*sStride+n]
			if k := widenU8(row[:n], sr, 0); k < n {
				widenScalar(row[k:n], sr[k:], 0)
			}
			hFilter2(d[r*dStride:r*dStride+w], row[:n], f, r0, r2)
		}
	case []uint16:
		for r := range h {
			sr := src[r*sStride : r*sStride+n]
			if k := widenU16(row[:n], sr, 0); k < n {
				widenScalar(row[k:n], sr[k:], 0)
			}
			hFilter2(d[r*dStride:r*dStride+w], row[:n], f, r0, r2)
		}
	default:
		hBlockScalar(d, dStride, s, sStride, w, h, f, r0, r2)
	}
}

func hFilter2(out, row []int32, f *[8]int16, r0, r2 int) {
	w := len(out)
	if !simdOK || w < 4 {
		hFilterScalar(out, row, f, r0, r2)
		return
	}
	bias2 := archsimd.BroadcastInt32x4(int32(1) << r2 >> 1)
	sh2 := mkShift(uint64(r2))
	k0 := archsimd.BroadcastInt32x4(int32(f[0]))
	k1 := archsimd.BroadcastInt32x4(int32(f[1]))
	k2 := archsimd.BroadcastInt32x4(int32(f[2]))
	k3 := archsimd.BroadcastInt32x4(int32(f[3]))
	k4 := archsimd.BroadcastInt32x4(int32(f[4]))
	k5 := archsimd.BroadcastInt32x4(int32(f[5]))
	k6 := archsimd.BroadcastInt32x4(int32(f[6]))
	k7 := archsimd.BroadcastInt32x4(int32(f[7]))
	bias := archsimd.BroadcastInt32x4(int32(1) << (r0 - 1))
	sh := mkShift(uint64(r0))
	c := 0
	for ; c+4 <= w; c += 4 {
		s := row[c : c+11 : c+11]
		acc := archsimd.LoadInt32x4(s[0:4]).Mul(k0)
		acc = acc.Add(archsimd.LoadInt32x4(s[1:5]).Mul(k1))
		acc = acc.Add(archsimd.LoadInt32x4(s[2:6]).Mul(k2))
		acc = acc.Add(archsimd.LoadInt32x4(s[3:7]).Mul(k3))
		acc = acc.Add(archsimd.LoadInt32x4(s[4:8]).Mul(k4))
		acc = acc.Add(archsimd.LoadInt32x4(s[5:9]).Mul(k5))
		acc = acc.Add(archsimd.LoadInt32x4(s[6:10]).Mul(k6))
		acc = acc.Add(archsimd.LoadInt32x4(s[7:11]).Mul(k7))
		sra(sra(acc.Add(bias), sh).Add(bias2), sh2).Store(out[c : c+4])
	}
	if c < w {
		hFilterScalar(out[c:], row[c:], f, r0, r2)
	}
}

func vFilter(dst []int32, dstStride int, inter []int32, w, h int, f *[8]int16, r1 int) {
	if !simdOK || w < 4 {
		vFilterScalar(dst, dstStride, inter, w, h, f, r1)
		return
	}
	k0 := archsimd.BroadcastInt32x4(int32(f[0]))
	k1 := archsimd.BroadcastInt32x4(int32(f[1]))
	k2 := archsimd.BroadcastInt32x4(int32(f[2]))
	k3 := archsimd.BroadcastInt32x4(int32(f[3]))
	k4 := archsimd.BroadcastInt32x4(int32(f[4]))
	k5 := archsimd.BroadcastInt32x4(int32(f[5]))
	k6 := archsimd.BroadcastInt32x4(int32(f[6]))
	k7 := archsimd.BroadcastInt32x4(int32(f[7]))
	bias := archsimd.BroadcastInt32x4(int32(1) << (r1 - 1))
	sh := mkShift(uint64(r1))
	tail := w &^ 3
	for r := range h {
		base := r * w
		d := dst[r*dstStride : r*dstStride+w]
		for c := 0; c < tail; c += 4 {
			o := base + c
			acc := archsimd.LoadInt32x4(inter[o : o+4]).Mul(k0)
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k1))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k2))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k3))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k4))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k5))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k6))
			o += w
			acc = acc.Add(archsimd.LoadInt32x4(inter[o : o+4]).Mul(k7))
			sra(acc.Add(bias), sh).Store(d[c : c+4])
		}
		for c := tail; c < w; c++ {
			var sum int32
			for t := range 8 {
				sum += int32(f[t]) * inter[base+t*w+c]
			}
			d[c] = round2(sum, r1)
		}
	}
}

func avgRow(out, a, b []int32, sh int, maxv int32) {
	w := len(out)
	if !simdOK || w < 4 {
		avgRowScalar(out, a, b, sh, maxv)
		return
	}
	bias := archsimd.BroadcastInt32x4(int32(1) << (sh - 1))
	zero := archsimd.BroadcastInt32x4(0)
	hi := archsimd.BroadcastInt32x4(maxv)
	s := uint64(sh)
	c := 0
	for ; c+4 <= w; c += 4 {
		v := archsimd.LoadInt32x4(a[c : c+4]).Add(archsimd.LoadInt32x4(b[c : c+4]))
		v.Add(bias).ShiftAllRight(s).Max(zero).Min(hi).Store(out[c : c+4])
	}
	if c < w {
		avgRowScalar(out[c:], a[c:], b[c:], sh, maxv)
	}
}

func distRow(out, a, b []int32, fwd, bck int32, sh int, maxv int32) {
	w := len(out)
	if !simdOK || w < 4 {
		distRowScalar(out, a, b, fwd, bck, sh, maxv)
		return
	}
	kf := archsimd.BroadcastInt32x4(fwd)
	kb := archsimd.BroadcastInt32x4(bck)
	bias := archsimd.BroadcastInt32x4(int32(1) << (sh - 1))
	zero := archsimd.BroadcastInt32x4(0)
	hi := archsimd.BroadcastInt32x4(maxv)
	s := uint64(sh)
	c := 0
	for ; c+4 <= w; c += 4 {
		v := archsimd.LoadInt32x4(a[c : c+4]).Mul(kf).Add(archsimd.LoadInt32x4(b[c : c+4]).Mul(kb))
		v.Add(bias).ShiftAllRight(s).Max(zero).Min(hi).Store(out[c : c+4])
	}
	if c < w {
		distRowScalar(out[c:], a[c:], b[c:], fwd, bck, sh, maxv)
	}
}

// avgPixelsSIMD is AvgPixels with rounding-average lanes (URHADD / PAVG).
func avgPixelsSIMD[P pixel.Pixel](dst []P, dstStride int, a []P, aStride int, b []P, bStride, w, h int) bool {
	if !simdOK || w < 8 {
		return false
	}
	if unsafe.Sizeof(P(0)) == 1 {
		if w&15 != 0 {
			return false
		}
		for i := range h {
			d := unsafe.Slice((*uint8)(unsafe.Pointer(&dst[i*dstStride])), w)
			x := unsafe.Slice((*uint8)(unsafe.Pointer(&a[i*aStride])), w)
			y := unsafe.Slice((*uint8)(unsafe.Pointer(&b[i*bStride])), w)
			for j := 0; j < w; j += 16 {
				archsimd.LoadUint8x16(x[j : j+16]).Average(archsimd.LoadUint8x16(y[j : j+16])).Store(d[j : j+16])
			}
		}
		return true
	}
	if w&7 != 0 {
		return false
	}
	for i := range h {
		d := unsafe.Slice((*uint16)(unsafe.Pointer(&dst[i*dstStride])), w)
		x := unsafe.Slice((*uint16)(unsafe.Pointer(&a[i*aStride])), w)
		y := unsafe.Slice((*uint16)(unsafe.Pointer(&b[i*bStride])), w)
		for j := 0; j < w; j += 8 {
			archsimd.LoadUint16x8(x[j : j+8]).Average(archsimd.LoadUint16x8(y[j : j+8])).Store(d[j : j+8])
		}
	}
	return true
}
