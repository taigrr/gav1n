//go:build !goexperiment.simd || !(amd64 || arm64)

package mc

import "github.com/taigrr/gav1n/internal/pixel"

func hFilter2(out, row []int32, f *[8]int16, r0, r2 int) { hFilterScalar(out, row, f, r0, r2) }

func widenBlock[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, sh uint) {
	widenBlockScalar(d, dStride, s, sStride, w, h, sh)
}

func hBlock[P pixel.Pixel](d []int32, dStride int, s []P, sStride, w, h int, f *[8]int16, r0, r2 int) {
	hBlockScalar(d, dStride, s, sStride, w, h, f, r0, r2)
}

func vFilter(dst []int32, dstStride int, inter []int32, w, h int, f *[8]int16, r1 int) {
	vFilterScalar(dst, dstStride, inter, w, h, f, r1)
}

func avgRow(out, a, b []int32, sh int, maxv int32) { avgRowScalar(out, a, b, sh, maxv) }

func distRow(out, a, b []int32, fwd, bck int32, sh int, maxv int32) {
	distRowScalar(out, a, b, fwd, bck, sh, maxv)
}

func putSIMD[P pixel.Pixel](dst []P, dstStride int, pred []int32, predStride, w, h, bitDepth int) bool {
	return false
}

func warp8x8SIMD[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY int, wp *[6]int, sh Shear, bx, by, bw, bh, subX, subY int, rnd Rounding) bool {
	return false
}

func predScaledSIMD[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY, x, y, xStep, yStep, w, h, fx, fy int, rnd Rounding) bool {
	return false
}

func avgPutSIMD[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride, w, h, sh, bitDepth int) bool {
	return false
}

func avgPixelsSIMD[P pixel.Pixel](dst []P, dstStride int, a []P, aStride int, b []P, bStride, w, h int) bool {
	return false
}
