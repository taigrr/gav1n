//go:build !goexperiment.simd || !(amd64 || arm64)

package fdct

func forward2DSIMD(buf, coeffs []int32, residual []int16, stride, txSz, txType, bitDepth int) bool {
	return false
}
