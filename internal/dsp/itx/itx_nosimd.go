//go:build !goexperiment.simd || !(amd64 || arm64)

package itx

import "github.com/taigrr/gav1n/internal/pixel"

func inverse2DSIMD(res, coeffs []int32, txSz, rk, ck, bitDepth int) bool { return false }

func addResidualSIMD[P pixel.Pixel](dst []P, stride int, res []int32, w, h int, flipUD bool, bitDepth int) bool {
	return false
}

func dcAddSIMD[P pixel.Pixel](dst []P, stride, w, h, dc, bitDepth int) bool { return false }
