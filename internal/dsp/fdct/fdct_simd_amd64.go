//go:build goexperiment.simd

package fdct

import "simd/archsimd"

type vec = archsimd.Int32x8

const lanes = 8

func useSIMD() bool { return archsimd.X86.AVX2() }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x8(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x8Array(p) }
