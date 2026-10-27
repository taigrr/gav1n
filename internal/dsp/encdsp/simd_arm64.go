//go:build goexperiment.simd

package encdsp

import "simd/archsimd"

var useSIMD = true

func widenU8(v archsimd.Uint8x16) (lo, hi archsimd.Uint16x8) {
	return v.ExtendLo8ToUint16(), v.HiToLo().ExtendLo8ToUint16()
}

func widenU16(v archsimd.Uint16x8) (lo, hi archsimd.Uint32x4) {
	return v.ExtendLo4ToUint32(), v.HiToLo().ExtendLo4ToUint32()
}

func widenS16(v archsimd.Int16x8) (lo, hi archsimd.Int32x4) {
	return v.ExtendLo4ToInt32(), v.HiToLo().ExtendLo4ToInt32()
}

// sqPairs returns 4 lanes whose total is the sum of squares of d's lanes.
// Requires |d| <= 2^14 per lane so pair sums fit in int32.
func sqPairs(d archsimd.Int16x8) archsimd.Int32x4 {
	return d.MulWidenLo(d).Add(d.HiToLo().MulWidenLo(d.HiToLo()))
}

// sq64 returns 2 lanes whose total is the sum of squares of v's lanes.
func sq64(v archsimd.Int32x4) archsimd.Int64x2 {
	h := v.HiToLo()
	return v.MulWidenLo(v).Add(h.MulWidenLo(h))
}

func sum4(v archsimd.Int32x4) int32 { return v.ReduceSum() }
