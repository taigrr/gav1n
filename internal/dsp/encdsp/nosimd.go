//go:build !goexperiment.simd || !(amd64 || arm64)

package encdsp

const useSIMD = false

func sadU8(a []uint8, as int, b []uint8, bs, w, h int) int64    { return sadScalar(a, as, b, bs, w, h) }
func sadU16(a []uint16, as int, b []uint16, bs, w, h int) int64 { return sadScalar(a, as, b, bs, w, h) }
func sseU8(a []uint8, as int, b []uint8, bs, w, h int) int64    { return sseScalar(a, as, b, bs, w, h) }
func sseU16(a []uint16, as int, b []uint16, bs, w, h int) int64 { return sseScalar(a, as, b, bs, w, h) }
func satdU8(a []uint8, as int, b []uint8, bs, w, h int) int64   { return satdScalar(a, as, b, bs, w, h) }
func satdU16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	return satdScalar(a, as, b, bs, w, h)
}
func satd8U8(a []uint8, as int, b []uint8, bs, w, h int) int64 {
	return satd8Scalar(a, as, b, bs, w, h)
}
func satd8U16(a []uint16, as int, b []uint16, bs, w, h int) int64 {
	return satd8Scalar(a, as, b, bs, w, h)
}

func sadx4U8(s []uint8, ss int, r *[4][]uint8, rs, w, h int) (o [4]int64) {
	for i := range r {
		o[i] = sadScalar(s, ss, r[i], rs, w, h)
	}
	return
}

func sadx4U16(s []uint16, ss int, r *[4][]uint16, rs, w, h int) (o [4]int64) {
	for i := range r {
		o[i] = sadScalar(s, ss, r[i], rs, w, h)
	}
	return
}

func residualU8(d []int16, ds int, s []uint8, ss int, p []uint8, ps, w, h int) {
	residualScalar(d, ds, s, ss, p, ps, w, h)
}

func residualU16(d []int16, ds int, s []uint16, ss int, p []uint16, ps, w, h int) {
	residualScalar(d, ds, s, ss, p, ps, w, h)
}

func sseInt16SIMD(a []int16, n int) int64     { return sseInt16Scalar(a, n) }
func blockErrSIMD(c, dq []int32, n int) int64 { return blockErrScalar(c, dq, n) }

func wedgeSSESIMD(r1, d, m []int32, n int) (int64, int64) { return wedgeSSEScalar(r1, d, m, n) }

func aboveMaskSIMD(c []int32, thr int32, mask []uint64) { aboveMaskScalar(c, thr, mask, 0) }

func dequantSIMD(dq, lv []int32, q int32, shift uint, minV, maxV int32) {
	dequantScalar(dq, lv, q, shift, minV, maxV, 0)
}
