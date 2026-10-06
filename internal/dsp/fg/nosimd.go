//go:build !goexperiment.simd || !(amd64 || arm64)

package fg

func blendRow(dst, prev, cur []int32, a, c, lo, hi int32) {
	blendRowScalar(dst, prev, cur, a, c, lo, hi)
}

func addNoise(out, orig, scale, noise []int32, sh uint, lo, hi int32) {
	addNoiseScalar(out, orig, scale, noise, sh, lo, hi)
}

func chromaMerge(merged, avg, orig []int32, m0, m1, m2, pmax int32) {
	chromaMergeScalar(merged, avg, orig, m0, m1, m2, pmax)
}
