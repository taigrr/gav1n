//go:build goexperiment.simd

package cdef

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
)

var useSIMD = archsimd.X86.AVX2()

type shiftArg = uint64

func mkShift(n uint64) shiftArg                             { return n }
func sra16(v archsimd.Int16x8, s shiftArg) archsimd.Int16x8 { return v.ShiftAllRight(s) }

func ld4x2(src []uint16, o0, o1 int) archsimd.Int16x8 {
	var t [8]uint16
	copy(t[:4], src[o0:o0+4])
	copy(t[4:], src[o1:o1+4])
	return archsimd.LoadUint16x8Array(&t).ConvertToInt16()
}

func storeOut[P pixel.Pixel](dst []P, o, stride, w int, y archsimd.Int16x8) bool { return false }
