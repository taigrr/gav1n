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
