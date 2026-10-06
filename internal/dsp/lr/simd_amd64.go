//go:build goexperiment.simd

package lr

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()
