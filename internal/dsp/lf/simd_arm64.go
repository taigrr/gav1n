//go:build goexperiment.simd

package lf

import "simd/archsimd"

var useSIMD = true

func anyLane(m archsimd.Mask16x8) bool {
	return archsimd.BroadcastInt16x8(1).Masked(m).ReduceMax() != 0
}
