//go:build goexperiment.simd

package ipred

import (
	"simd/archsimd"
	"unsafe"
)

const useSIMD = true

func storeU8x8(p *[8]uint8, v archsimd.Uint16x8) {
	*(*uint64)(unsafe.Pointer(p)) = v.TruncToUint8().ReshapeToUint64s().GetElem(0)
}

func storeU8x4(p *[4]uint8, v archsimd.Uint16x8) {
	*(*uint32)(unsafe.Pointer(p)) = v.TruncToUint8().ReshapeToUint32s().GetElem(0)
}

func storeU16x4(p *[4]uint16, v archsimd.Uint16x8) {
	*(*uint64)(unsafe.Pointer(p)) = v.ReshapeToUint64s().GetElem(0)
}

func loadU8x8(p *[8]uint8) archsimd.Uint16x8 {
	return archsimd.BroadcastUint64x2(*(*uint64)(unsafe.Pointer(p))).ReshapeToUint8s().ExtendLo8ToUint16()
}

func loadU8x4(p *[4]uint8) archsimd.Uint16x8 {
	return archsimd.BroadcastUint64x2(uint64(*(*uint32)(unsafe.Pointer(p)))).ReshapeToUint8s().ExtendLo8ToUint16()
}

// pack32 narrows two vectors of values in [0, 65535] into one.
func pack32(lo, hi archsimd.Int32x4) archsimd.Uint16x8 {
	return lo.SaturateToUint16().ReshapeToUint64s().InterleaveLo(hi.SaturateToUint16().ReshapeToUint64s()).ReshapeToUint16s()
}

func extHi16(x archsimd.Int16x8) archsimd.Int32x4 { return x.HiToLo().ExtendLo4ToInt32() }
