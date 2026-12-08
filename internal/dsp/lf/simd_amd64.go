//go:build goexperiment.simd

package lf

import "simd/archsimd"

// Mask16x8.ToBits and the byte-narrowing store lower to AVX-512
// instructions. AVX2 alone is insufficient; use the scalar filter there.
var useSIMD = archsimd.X86.AVX512()

func anyLane(m archsimd.Mask16x8) bool { return m.ToBits() != 0 }
