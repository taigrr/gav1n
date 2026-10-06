//go:build goexperiment.simd

package itx

import "simd/archsimd"

type vec = archsimd.Int32x4

const lanes = 4

var vkernels = &kernelsV4

func useSIMD() bool { return true }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x4(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x4Array(p) }
func loadSlice(s []int32) vec       { return archsimd.LoadInt32x4(s) }
func loadPart(s []int32) (vec, int) { return archsimd.LoadInt32x4Part(s) }
