// Package encdsp implements encoder distortion kernels: SAD, SSE, SATD,
// multi-candidate SAD for motion search, residual computation and
// coefficient-domain error.
//
// All functions take a block of w x h samples addressed by (slice, stride)
// with the top-left sample at index 0. Sums are returned as int64 and never
// overflow for blocks up to 128x128 at 12-bit.
package encdsp

import "github.com/taigrr/gav1n/internal/pixel"

// SAD returns the sum of absolute differences of two w x h blocks.
func SAD[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	if useSIMD {
		switch av := any(a).(type) {
		case []uint8:
			return sadU8(av, aStride, any(b).([]uint8), bStride, w, h)
		case []uint16:
			return sadU16(av, aStride, any(b).([]uint16), bStride, w, h)
		}
	}
	return sadScalar(a, aStride, b, bStride, w, h)
}

// SSE returns the sum of squared differences of two w x h blocks.
func SSE[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	if useSIMD {
		switch av := any(a).(type) {
		case []uint8:
			return sseU8(av, aStride, any(b).([]uint8), bStride, w, h)
		case []uint16:
			return sseU16(av, aStride, any(b).([]uint16), bStride, w, h)
		}
	}
	return sseScalar(a, aStride, b, bStride, w, h)
}

// SATD returns the sum over all 4x4 sub-blocks of the sum of absolute values
// of the unnormalized 4x4 Hadamard transform of a-b. w and h must be
// multiples of 4.
func SATD[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	if useSIMD {
		switch av := any(a).(type) {
		case []uint8:
			return satdU8(av, aStride, any(b).([]uint8), bStride, w, h)
		case []uint16:
			return satdU16(av, aStride, any(b).([]uint16), bStride, w, h)
		}
	}
	return satdScalar(a, aStride, b, bStride, w, h)
}

// SATD8 returns the sum over all 8x8 sub-blocks of the sum of absolute
// values of the unnormalized 8x8 Hadamard transform (H8 * D * H8, entries of
// H8 are +-1) of a-b. No normalization is applied: a constant difference d
// over an 8x8 block yields 64*|d|. Divide by 2 to get magnitudes comparable
// to SATD (the 4x4 variant, whose DC term is 16*|d| per 4x4, i.e. 64*|d| per
// 8x8 area). w and h must be multiples of 8.
func SATD8[P pixel.Pixel](a []P, aStride int, b []P, bStride int, w, h int) int64 {
	if useSIMD {
		switch av := any(a).(type) {
		case []uint8:
			return satd8U8(av, aStride, any(b).([]uint8), bStride, w, h)
		case []uint16:
			return satd8U16(av, aStride, any(b).([]uint16), bStride, w, h)
		}
	}
	return satd8Scalar(a, aStride, b, bStride, w, h)
}

// SADx4 returns SAD(src, refs[i]) for four candidate reference blocks that
// share refStride.
func SADx4[P pixel.Pixel](src []P, srcStride int, refs [4][]P, refStride, w, h int) [4]int64 {
	if useSIMD {
		switch sv := any(src).(type) {
		case []uint8:
			r := any(refs).([4][]uint8)
			return sadx4U8(sv, srcStride, &r, refStride, w, h)
		case []uint16:
			r := any(refs).([4][]uint16)
			return sadx4U16(sv, srcStride, &r, refStride, w, h)
		}
	}
	var out [4]int64
	for i := range refs {
		out[i] = sadScalar(src, srcStride, refs[i], refStride, w, h)
	}
	return out
}

// Residual writes dst = src - pred for a w x h block.
func Residual[P pixel.Pixel](dst []int16, dstStride int, src []P, srcStride int, pred []P, predStride int, w, h int) {
	if useSIMD {
		switch sv := any(src).(type) {
		case []uint8:
			residualU8(dst, dstStride, sv, srcStride, any(pred).([]uint8), predStride, w, h)
			return
		case []uint16:
			residualU16(dst, dstStride, sv, srcStride, any(pred).([]uint16), predStride, w, h)
			return
		}
	}
	residualScalar(dst, dstStride, src, srcStride, pred, predStride, w, h)
}

// SSEInt16 returns the sum of a[i]^2 for i < n.
func SSEInt16(a []int16, n int) int64 {
	if useSIMD {
		return sseInt16SIMD(a, n)
	}
	return sseInt16Scalar(a, n)
}

// BlockErr returns the sum of (coeff[i]-dqcoeff[i])^2 for i < n. The SIMD
// path computes differences in 32 bits, which is exact for any valid AV1
// coefficients (|coeff| < 2^30).
func BlockErr(coeff, dqcoeff []int32, n int) int64 {
	if useSIMD {
		return blockErrSIMD(coeff, dqcoeff, n)
	}
	return blockErrScalar(coeff, dqcoeff, n)
}

// WedgeSSE returns, for i < n, the sums of v0^2 and v1^2 where
// v0 = 64*r1[i] + m[i]*d[i] and v1 = 64*r1[i] + (64-m[i])*d[i]: the scaled
// residual energies of a two-prediction mask blend with mask m and its
// complement (r1 = src - p1, d = (src - p0) - r1). The SIMD path is exact
// for |r1|, |d| < 2^17 and 0 <= m <= 64.
func WedgeSSE(r1, d, m []int32, n int) (e0, e1 int64) {
	if useSIMD {
		return wedgeSSESIMD(r1, d, m, n)
	}
	return wedgeSSEScalar(r1, d, m, n)
}

// Dequant sets dq[i] = clamp(sign(lv[i]) * ((|lv[i]| & 0xFFFFF) * q & 0xFFFFFF) >> shift)
// for every i, with q = dcQ for i == 0 and acQ otherwise (the AV1
// dequantization of a raster level block; zero levels give zero).
func Dequant(dq, lv []int32, dcQ, acQ int32, shift uint, minV, maxV int32) {
	dq = dq[:len(lv)]
	if useSIMD {
		dequantSIMD(dq, lv, acQ, shift, minV, maxV)
	} else {
		dequantScalar(dq, lv, acQ, shift, minV, maxV, 0)
	}
	if len(lv) > 0 {
		dequantScalar(dq[:1], lv[:1], dcQ, shift, minV, maxV, 0)
	}
}

// AboveMask sets bit i of mask (mask[i>>6] bit i&63) iff |c[i]| >= thr and
// clears the other bits; mask needs (len(c)+63)/64 words. |c[i]| < 2^31.
func AboveMask(c []int32, thr int32, mask []uint64) {
	mask = mask[:(len(c)+63)>>6]
	clear(mask)
	if useSIMD {
		aboveMaskSIMD(c, thr, mask)
		return
	}
	aboveMaskScalar(c, thr, mask, 0)
}
