//go:build goexperiment.simd

package itx

import "simd/archsimd"

type vec = archsimd.Int32x8

const lanes = 8

var vkernels = &kernelsV8

func useSIMD() bool { return archsimd.X86.AVX2() }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x8(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x8Array(p) }
func loadSlice(s []int32) vec       { return archsimd.LoadInt32x8(s) }
func loadPart(s []int32) (vec, int) { return archsimd.LoadInt32x8Part(s) }
