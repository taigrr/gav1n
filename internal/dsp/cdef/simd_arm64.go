//go:build goexperiment.simd

package cdef

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

var useSIMD = true

// shiftArg is a right shift count; NEON shifts right by a negated vector.
type shiftArg = archsimd.Int16x8

func mkShift(n uint64) shiftArg                             { return archsimd.BroadcastInt16x8(-int16(n)) }
func sra16(v archsimd.Int16x8, s shiftArg) archsimd.Int16x8 { return v.Shift(s) }

// ld4x2 loads 4 pixels at o0 (lanes 0-3) and 4 at o1 (lanes 4-7).
func ld4x2(src []uint16, o0, o1 int) archsimd.Int16x8 {
	x0 := *(*uint64)(unsafe.Pointer(&src[o0 : o0+4][0]))
	x1 := *(*uint64)(unsafe.Pointer(&src[o1 : o1+4][0]))
	return archsimd.BroadcastUint64x2(x0).SetElem(1, x1).ReshapeToUint16s().BitsToInt16()
}

// storeOut writes y (one row of 8 or two rows of 4, values in pixel range).
func storeOut[P pixel.Pixel](dst []P, o, stride, w int, y archsimd.Int16x8) bool {
	u := y.ToBits()
	if unsafe.Sizeof(P(0)) == 1 {
		b := u.TruncToUint8().ReshapeToUint64s().GetElem(0)
		if w == 8 {
			*(*uint64)(unsafe.Pointer(&dst[o : o+8][0])) = b
		} else {
			*(*uint32)(unsafe.Pointer(&dst[o : o+4][0])) = uint32(b)
			*(*uint32)(unsafe.Pointer(&dst[o+stride : o+stride+4][0])) = uint32(b >> 32)
		}
		return true
	}
	if w == 8 {
		u.StoreArray((*[8]uint16)(unsafe.Pointer(&dst[o : o+8][0])))
	} else {
		q := u.ReshapeToUint64s()
		*(*uint64)(unsafe.Pointer(&dst[o : o+4][0])) = q.GetElem(0)
		*(*uint64)(unsafe.Pointer(&dst[o+stride : o+stride+4][0])) = q.GetElem(1)
	}
	return true
}
