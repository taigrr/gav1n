//go:build goexperiment.simd

package fdct

import "simd/archsimd"

type vec = archsimd.Int32x4

const lanes = 4

func useSIMD() bool { return true }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x4(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x4Array(p) }
