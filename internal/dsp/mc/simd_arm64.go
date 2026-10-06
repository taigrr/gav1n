//go:build goexperiment.simd

package mc

import "simd/archsimd"

const simdOK = true

// widenU8 widens 16 samples per step and returns the count processed.
func widenU8(d []int32, s []uint8, sh uint) int {
	n := len(d)
	s = s[:n]
	sh64 := uint64(sh)
	i := 0
	for ; i+16 <= n; i += 16 {
		v := archsimd.LoadUint8x16(s[i : i+16])
		lo := v.ExtendLo8ToUint16()
		hi := v.HiToLo().ExtendLo8ToUint16()
		lo.ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i : i+4])
		lo.HiToLo().ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i+4 : i+8])
		hi.ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i+8 : i+12])
		hi.HiToLo().ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i+12 : i+16])
	}
	return i
}

func widenU16(d []int32, s []uint16, sh uint) int {
	n := len(d)
	s = s[:n]
	sh64 := uint64(sh)
	i := 0
	for ; i+8 <= n; i += 8 {
		v := archsimd.LoadUint16x8(s[i : i+8])
		v.ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i : i+4])
		v.HiToLo().ExtendLo4ToUint32().ConvertToInt32().ShiftAllLeft(sh64).Store(d[i+4 : i+8])
	}
	return i
}
