//go:build !goexperiment.simd || !(amd64 || arm64)

package itx

func inverse2DSIMD(res, coeffs []int32, txSz, rk, ck, bitDepth int) bool { return false }
