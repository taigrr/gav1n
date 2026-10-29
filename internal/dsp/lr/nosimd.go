//go:build !goexperiment.simd || !(amd64 || arm64)

package lr

func wienerH(dst, src []int32, f *[7]int32, sh uint, lo, hi int32) {
	wienerHScalar(dst, src, f, sh, lo, hi)
}

func wienerV(dst, inter []int32, w int, f *[7]int32, sh uint, pmax int32) {
	wienerVScalar(dst, inter, w, f, sh, pmax)
}

func sgrOdd(f, a, b, u []int32) { sgrOddScalar(f, a, b, u) }

func sgrEven(f, a0, b0, a2, b2, u []int32) { sgrEvenScalar(f, a0, b0, a2, b2, u) }

func sgr3x3(f, a, b []int32, bw int, u []int32) { sgr3x3Scalar(f, a, b, bw, u) }

func sgrProject(out, u, f0, f1 []int32, w0, w1, w2, pmax int32) {
	sgrProjectScalar(out, u, f0, f1, w0, w1, w2, pmax)
}

func addRow(vs, vq, row []int32) { addRowScalar(vs, vq, row) }

func subRow(vs, vq, row []int32) { subRowScalar(vs, vq, row) }

func hBox(hs, hq, vs, vq []int32, r int) { hBoxScalar(hs, hq, vs, vq, r) }

func boxZ(z, hs, hq []int32, n, sc int32, sha, shb uint) { boxZScalar(z, hs, hq, n, sc, sha, shb) }

func boxB(br, ar, hs []int32, oneOverN int32) { boxBScalar(br, ar, hs, oneOverN) }

func upscaleInterior(out, row []int32, pos, stepX int, pmax int32) {
	upscaleInteriorScalar(out, row, pos, stepX, pmax)
}

const useSIMD = false

func boxRow(ar, br, vs, vq []int32, r int, n, sc int32, sha, shb uint, oneOverN int32, s *Scratch) bool {
	return false
}

func slideRow(vs, vq, out, in []int32) {
	subRowScalar(vs, vq, out)
	addRowScalar(vs, vq, in)
}
