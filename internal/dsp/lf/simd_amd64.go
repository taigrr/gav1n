//go:build goexperiment.simd

package lf

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()

func anyLane(m archsimd.Mask16x8) bool { return m.ToBits() != 0 }
