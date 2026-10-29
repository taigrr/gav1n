//go:build goexperiment.simd

package mc

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
)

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

func putSIMD[P pixel.Pixel](dst []P, dstStride int, pred []int32, predStride, w, h, bitDepth int) bool {
	return false
}

func hBlockU8(d []int32, dStride int, s []uint8, sStride, w, h int, f *[8]int16, r0, r2 int) bool {
	return false
}

type shiftArg = uint64

func mkShift(n uint64) shiftArg                           { return n }
func sra(v archsimd.Int32x4, s shiftArg) archsimd.Int32x4 { return v.ShiftAllRight(s) }

func avgPutSIMD[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride, w, h, sh, bitDepth int) bool {
	return false
}
