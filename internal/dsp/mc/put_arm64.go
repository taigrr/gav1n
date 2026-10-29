//go:build goexperiment.simd

package mc

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

// putSIMD is Put with NEON: clip in 32-bit lanes, then narrow.
func putSIMD[P pixel.Pixel](dst []P, dstStride int, pred []int32, predStride, w, h, bitDepth int) bool {
	if w < 4 {
		return false
	}
	zero := archsimd.BroadcastInt32x4(0)
	mx := archsimd.BroadcastInt32x4(int32(1)<<bitDepth - 1)
	for i := range h {
		s := pred[i*predStride : i*predStride+w]
		d := dst[i*dstStride : i*dstStride+w]
		j := 0
		for ; j+8 <= w; j += 8 {
			lo := archsimd.LoadInt32x4(s[j : j+4]).Max(zero).Min(mx).SaturateToUint16()
			hi := archsimd.LoadInt32x4(s[j+4 : j+8]).Max(zero).Min(mx).SaturateToUint16()
			v := lo.ReshapeToUint64s().InterleaveLo(hi.ReshapeToUint64s())
			p := unsafe.Pointer(&d[j : j+8][0])
			if unsafe.Sizeof(P(0)) == 1 {
				*(*uint64)(p) = v.ReshapeToUint16s().TruncToUint8().ReshapeToUint64s().GetElem(0)
			} else {
				v.ReshapeToUint16s().StoreArray((*[8]uint16)(p))
			}
		}
		for ; j < w; j += 4 {
			v := archsimd.LoadInt32x4(s[j : j+4]).Max(zero).Min(mx).SaturateToUint16()
			p := unsafe.Pointer(&d[j : j+4][0])
			if unsafe.Sizeof(P(0)) == 1 {
				*(*uint32)(p) = v.TruncToUint8().ReshapeToUint32s().GetElem(0)
			} else {
				*(*uint64)(p) = v.ReshapeToUint64s().GetElem(0)
			}
		}
	}
	return true
}

func ld8u8(s []uint8) archsimd.Int16x8 {
	x := *(*uint64)(unsafe.Pointer(&s[:8][0]))
	return archsimd.BroadcastUint64x2(x).ReshapeToUint8s().ExtendLo8ToUint16().BitsToInt16()
}

// hBlockU8 is hBlock for 8-bit input in int16 lanes. All subpel filter
// taps are even and sum(|f|) <= 240, so sum/2 fits int16 and
// Round2(sum, r0) == Round2(sum/2, r0-1).
func hBlockU8(d []int32, dStride int, s []uint8, sStride, w, h int, f *[8]int16, r0, r2 int) bool {
	if (w != 4 && w < 8) || r0 < 1 {
		return false
	}
	var k [8]archsimd.Int16x8
	for i := range k {
		k[i] = archsimd.BroadcastInt16x8(f[i] / 2)
	}
	b0 := archsimd.BroadcastInt16x8(int16(1) << (r0 - 1) >> 1)
	n0 := archsimd.BroadcastInt16x8(int16(1 - r0))
	b2 := archsimd.BroadcastInt16x8(int16(1) << r2 >> 1)
	n2 := archsimd.BroadcastInt16x8(int16(-r2))
	if w == 4 {
		hBlockU8w4(d, dStride, s, sStride, h, &k, b0, n0, b2, n2, r2)
		return true
	}
	for r := range h {
		sr := s[r*sStride : r*sStride+w+7]
		out := d[r*dStride : r*dStride+w]
		for c := 0; c < w; c += 8 {
			t := sr[c : c+15]
			acc := ld8u8(t[0:]).Mul(k[0])
			acc = acc.Add(ld8u8(t[1:]).Mul(k[1]))
			acc = acc.Add(ld8u8(t[2:]).Mul(k[2]))
			acc = acc.Add(ld8u8(t[3:]).Mul(k[3]))
			acc = acc.Add(ld8u8(t[4:]).Mul(k[4]))
			acc = acc.Add(ld8u8(t[5:]).Mul(k[5]))
			acc = acc.Add(ld8u8(t[6:]).Mul(k[6]))
			acc = acc.Add(ld8u8(t[7:]).Mul(k[7]))
			v := acc.Add(b0).Shift(n0)
			if r2 > 0 {
				v = v.Add(b2).Shift(n2)
			}
			o := out[c : c+8]
			v.ExtendLo4ToInt32().Store(o[:4])
			v.HiToLo().ExtendLo4ToInt32().Store(o[4:])
		}
	}
	return true
}

// shiftArg is a right shift count; NEON shifts right by a negated vector.
type shiftArg = archsimd.Int32x4

func mkShift(n uint64) shiftArg                           { return archsimd.BroadcastInt32x4(-int32(n)) }
func sra(v archsimd.Int32x4, s shiftArg) archsimd.Int32x4 { return v.Shift(s) }

func ld4x2u8(a, b []uint8) archsimd.Int16x8 {
	x0 := *(*uint32)(unsafe.Pointer(&a[:4][0]))
	x1 := *(*uint32)(unsafe.Pointer(&b[:4][0]))
	return archsimd.BroadcastUint64x2(uint64(x0) | uint64(x1)<<32).ReshapeToUint8s().ExtendLo8ToUint16().BitsToInt16()
}

// hBlockU8w4 filters two 4-wide rows per vector (lanes 0-3 and 4-7).
func hBlockU8w4(d []int32, dStride int, s []uint8, sStride, h int, k *[8]archsimd.Int16x8, b0, n0, b2, n2 archsimd.Int16x8, r2 int) {
	for r := 0; r < h; r += 2 {
		r1 := min(r+1, h-1)
		a := s[r*sStride : r*sStride+11]
		b := s[r1*sStride : r1*sStride+11]
		acc := ld4x2u8(a[0:], b[0:]).Mul(k[0])
		acc = acc.Add(ld4x2u8(a[1:], b[1:]).Mul(k[1]))
		acc = acc.Add(ld4x2u8(a[2:], b[2:]).Mul(k[2]))
		acc = acc.Add(ld4x2u8(a[3:], b[3:]).Mul(k[3]))
		acc = acc.Add(ld4x2u8(a[4:], b[4:]).Mul(k[4]))
		acc = acc.Add(ld4x2u8(a[5:], b[5:]).Mul(k[5]))
		acc = acc.Add(ld4x2u8(a[6:], b[6:]).Mul(k[6]))
		acc = acc.Add(ld4x2u8(a[7:], b[7:]).Mul(k[7]))
		v := acc.Add(b0).Shift(n0)
		if r2 > 0 {
			v = v.Add(b2).Shift(n2)
		}
		v.ExtendLo4ToInt32().Store(d[r*dStride : r*dStride+4])
		if r+1 < h {
			v.HiToLo().ExtendLo4ToInt32().Store(d[(r+1)*dStride : (r+1)*dStride+4])
		}
	}
}

// avgPutSIMD is Avg fused: Clip1(Round2(p0+p1, sh)) narrowed and stored
// without the int32 row round trip.
func avgPutSIMD[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride, w, h, sh, bitDepth int) bool {
	if w < 8 || w&7 != 0 {
		return false
	}
	zero := archsimd.BroadcastInt32x4(0)
	mx := archsimd.BroadcastInt32x4(int32(1)<<bitDepth - 1)
	bias := archsimd.BroadcastInt32x4(int32(1) << (sh - 1))
	s := uint64(sh)
	for i := range h {
		a := p0[i*predStride : i*predStride+w]
		b := p1[i*predStride : i*predStride+w]
		d := dst[i*dstStride : i*dstStride+w]
		for j := 0; j < w; j += 8 {
			lo := archsimd.LoadInt32x4(a[j : j+4]).Add(archsimd.LoadInt32x4(b[j : j+4])).Add(bias).ShiftAllRight(s).Max(zero).Min(mx).SaturateToUint16()
			hi := archsimd.LoadInt32x4(a[j+4 : j+8]).Add(archsimd.LoadInt32x4(b[j+4 : j+8])).Add(bias).ShiftAllRight(s).Max(zero).Min(mx).SaturateToUint16()
			v := lo.ReshapeToUint64s().InterleaveLo(hi.ReshapeToUint64s())
			p := unsafe.Pointer(&d[j : j+8][0])
			if unsafe.Sizeof(P(0)) == 1 {
				*(*uint64)(p) = v.ReshapeToUint16s().TruncToUint8().ReshapeToUint64s().GetElem(0)
			} else {
				v.ReshapeToUint16s().StoreArray((*[8]uint16)(p))
			}
		}
	}
	return true
}
