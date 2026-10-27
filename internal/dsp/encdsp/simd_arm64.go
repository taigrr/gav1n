//go:build goexperiment.simd

package encdsp

import (
	"simd/archsimd"
	"unsafe"
)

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

// ld8 loads 8 bytes starting at s[o] into the low lanes.
func ld8(s []uint8, o int) u8x16 {
	x := *(*uint64)(unsafe.Pointer(&s[o : o+8][0]))
	return archsimd.BroadcastUint64x2(x).ReshapeToUint8s()
}

// ld4x2 loads 4 bytes at s[o0] into lanes 0-3 and 4 bytes at s[o1] into
// lanes 4-7.
func ld4x2(s []uint8, o0, o1 int) u8x16 {
	x0 := *(*uint32)(unsafe.Pointer(&s[o0 : o0+4][0]))
	x1 := *(*uint32)(unsafe.Pointer(&s[o1 : o1+4][0]))
	return archsimd.BroadcastUint64x2(uint64(x0) | uint64(x1)<<32).ReshapeToUint8s()
}
