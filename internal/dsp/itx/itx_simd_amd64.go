//go:build goexperiment.simd

package itx

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
)

type vec = archsimd.Int32x8

const lanes = 8

var vkernels = &kernelsV8

func useSIMD() bool { return archsimd.X86.AVX2() }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x8(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x8Array(p) }
func loadSlice(s []int32) vec       { return archsimd.LoadInt32x8(s) }
func loadPart(s []int32) (vec, int) { return archsimd.LoadInt32x8Part(s) }

func runVKernel(kind, log2 int, t *[64]vec, lo, hi vec) {
	switch kind {
	case 0:
		switch log2 {
		case 2:
			dct4V8(t, lo, hi)
		case 3:
			dct8V8(t, lo, hi)
		case 4:
			dct16V8(t, lo, hi)
		case 5:
			dct32V8(t, lo, hi)
		default:
			dct64V8(t, lo, hi)
		}
	case 1:
		switch log2 {
		case 2:
			adst4V8(t, lo, hi)
		case 3:
			adst8V8(t, lo, hi)
		default:
			adst16V8(t, lo, hi)
		}
	default:
		switch log2 {
		case 2:
			identity4V8(t, lo, hi)
		case 3:
			identity8V8(t, lo, hi)
		case 4:
			identity16V8(t, lo, hi)
		default:
			identity32V8(t, lo, hi)
		}
	}
}

func inverse2D4([]int32, []int32, int, int, int, int) { panic("itx: inverse2D4 needs 4 lanes") }

func addResidualSIMD[P pixel.Pixel](dst []P, stride int, res []int32, w, h int, flipUD bool, bitDepth int) bool {
	return false
}

func dcAddSIMD[P pixel.Pixel](dst []P, stride, w, h, dc, bitDepth int) bool { return false }
