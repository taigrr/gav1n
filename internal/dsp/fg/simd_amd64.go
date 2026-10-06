//go:build goexperiment.simd

package fg

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()
