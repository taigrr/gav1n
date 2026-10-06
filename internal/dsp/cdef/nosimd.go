//go:build !goexperiment.simd || !(amd64 || arm64)

package cdef

import "github.com/taigrr/gav1n/internal/pixel"

const useSIMD = false

func filterSIMD[P pixel.Pixel](dst []P, dstOff, dstStride int, src []uint16, srcOff, srcStride, w, h int, pr *params, offs *[6]int) {
}
