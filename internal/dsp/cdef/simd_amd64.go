//go:build goexperiment.simd

package cdef

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()
