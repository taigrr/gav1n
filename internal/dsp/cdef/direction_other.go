//go:build !goexperiment.simd || !arm64

package cdef

import "github.com/taigrr/gav1n/internal/pixel"

func directionSIMD[P pixel.Pixel](px []P, off, stride, bitDepth int) (dir, variance int, ok bool) {
	return 0, 0, false
}
