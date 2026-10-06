//go:build goexperiment.simd

package ipred

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()
