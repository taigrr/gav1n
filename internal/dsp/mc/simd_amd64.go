//go:build goexperiment.simd

package mc

import "simd/archsimd"

var simdOK = archsimd.X86.AVX2()

// widenU8 widens 8 samples per step (reading 16) and returns the count processed.
func widenU8(d []int32, s []uint8, sh uint) int {
	n := len(d)
	s = s[:n]
	sh64 := uint64(sh)
	i := 0
	for ; i+16 <= n; i += 8 {
		archsimd.LoadUint8x16(s[i : i+16]).ExtendLo8ToUint32().AsInt32x8().ShiftAllLeft(sh64).Store(d[i : i+8])
	}
	return i
}

func widenU16(d []int32, s []uint16, sh uint) int {
	n := len(d)
	s = s[:n]
	sh64 := uint64(sh)
	i := 0
	for ; i+8 <= n; i += 8 {
		archsimd.LoadUint16x8(s[i : i+8]).ExtendToUint32().AsInt32x8().ShiftAllLeft(sh64).Store(d[i : i+8])
	}
	return i
}
