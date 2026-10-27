//go:build !goexperiment.simd || !(amd64 || arm64)

package ipred

import "github.com/taigrr/gav1n/internal/pixel"

func smooth[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P) {
	var c smoothCoeffs
	smoothPrep(&c, mode, w, h, above, left)
	smoothScalar(dst, stride, w, h, &c)
}

func paeth[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, topLeft P) {
	paethScalar(dst, stride, w, h, above, left, topLeft)
}

func cflPredict[P pixel.Pixel](dst []P, stride, w, h int, ac []int16, alpha, bitDepth int) {
	cflScalar(dst, stride, w, h, ac, alpha, bitDepth)
}

func directional[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P, topLeft P, p *Params, bitDepth int) {
	directionalScalar(dst, stride, mode, w, h, above, left, topLeft, p, bitDepth)
}
