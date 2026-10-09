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

func runVKernel(kind, log2 int, t *[64]vec, lo, hi vec) {
	switch kind {
	case 0:
		switch log2 {
		case 2:
			dct4V4(t, lo, hi)
		case 3:
			dct8V4(t, lo, hi)
		case 4:
			dct16V4(t, lo, hi)
		case 5:
			dct32V4(t, lo, hi)
		default:
			dct64V4(t, lo, hi)
		}
	case 1:
		switch log2 {
		case 2:
			adst4V4(t, lo, hi)
		case 3:
			adst8V4(t, lo, hi)
		default:
			adst16V4(t, lo, hi)
		}
	default:
		switch log2 {
		case 2:
			identity4V4(t, lo, hi)
		case 3:
			identity8V4(t, lo, hi)
		case 4:
			identity16V4(t, lo, hi)
		default:
			identity32V4(t, lo, hi)
		}
	}
}
