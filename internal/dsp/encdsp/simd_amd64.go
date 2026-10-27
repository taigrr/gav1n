//go:build goexperiment.simd

package encdsp

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()

func widenU8(v archsimd.Uint8x16) (lo, hi archsimd.Uint16x8) {
	w := v.ExtendToUint16()
	return w.GetLo(), w.GetHi()
}

func widenU16(v archsimd.Uint16x8) (lo, hi archsimd.Uint32x4) {
	w := v.ExtendToUint32()
	return w.GetLo(), w.GetHi()
}

func widenS16(v archsimd.Int16x8) (lo, hi archsimd.Int32x4) {
	w := v.ExtendToInt32()
	return w.GetLo(), w.GetHi()
}

// sqPairs returns 4 lanes whose total is the sum of squares of d's lanes.
// Requires |d| <= 2^14 per lane so pair sums fit in int32.
func sqPairs(d archsimd.Int16x8) archsimd.Int32x4 {
	return d.DotProductPairs(d)
}

// sq64 returns 2 lanes whose total is the sum of squares of v's lanes.
func sq64(v archsimd.Int32x4) archsimd.Int64x2 {
	lo := v.InterleaveLo(v)
	hi := v.InterleaveHi(v)
	return lo.MulWidenEven(lo).Add(hi.MulWidenEven(hi))
}

func sum4(v archsimd.Int32x4) int32 {
	var a [4]int32
	v.StoreArray(&a)
	return a[0] + a[1] + a[2] + a[3]
}

// ld8 loads at least 8 bytes starting at s[o]; only the low 8 lanes are
// meaningful.
func ld8(s []uint8, o int) u8x16 {
	if o+16 <= len(s) {
		return archsimd.LoadUint8x16(s[o : o+16])
	}
	var t [16]uint8
	copy(t[:8], s[o:o+8])
	return archsimd.LoadUint8x16Array(&t)
}

// ld4x2 loads 4 bytes at s[o0] into lanes 0-3 and 4 bytes at s[o1] into
// lanes 4-7.
func ld4x2(s []uint8, o0, o1 int) u8x16 {
	var t [16]uint8
	copy(t[:4], s[o0:o0+4])
	copy(t[4:8], s[o1:o1+4])
	return archsimd.LoadUint8x16Array(&t)
}

func aboveMask16(c []int32, thr int32, mask []uint64) int { return 0 }
