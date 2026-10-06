package ipred

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/pixel"
)

// CflAC computes the zero-mean subsampled luma ("AC") values of the
// predict chroma from luma process (7.11.5): ac[i*w+j] = L[i][j] - lumaAvg.
//
// luma points at CurrFrame[0] at luma position (startX<<subX, startY<<subY).
// lumaW = MaxLumaW - (startX<<subX) and lumaH = MaxLumaH - (startY<<subY)
// give the number of valid luma columns/rows from that origin; positions
// beyond are clamped exactly as in the spec. len(ac) >= w*h.
func CflAC[P pixel.Pixel](ac []int16, luma []P, lumaStride, w, h, subX, subY, lumaW, lumaH int) {
	ac = ac[:w*h]
	maxX := lumaW - (1 << uint(subX))
	maxY := lumaH - (1 << uint(subY))
	sh := uint(3 - subX - subY)
	sum := 0
	for i := 0; i < h; i++ {
		ly := min(i<<uint(subY), maxY)
		r0 := luma[ly*lumaStride:]
		r1 := r0
		if subY != 0 {
			r1 = luma[(ly+1)*lumaStride:]
		}
		out := ac[i*w : i*w+w]
		switch {
		case subX != 0 && subY != 0:
			for j := range out {
				lx := min(j<<1, maxX)
				t := int(r0[lx]) + int(r0[lx+1]) + int(r1[lx]) + int(r1[lx+1])
				out[j] = int16(t << sh)
				sum += t << sh
			}
		case subX != 0:
			for j := range out {
				lx := min(j<<1, maxX)
				t := int(r0[lx]) + int(r0[lx+1])
				out[j] = int16(t << sh)
				sum += t << sh
			}
		case subY != 0:
			for j := range out {
				lx := min(j, maxX)
				t := int(r0[lx]) + int(r1[lx])
				out[j] = int16(t << sh)
				sum += t << sh
			}
		default:
			for j := range out {
				lx := min(j, maxX)
				t := int(r0[lx]) << sh
				out[j] = int16(t)
				sum += t
			}
		}
	}
	lg := uint(bits.TrailingZeros(uint(w)) + bits.TrailingZeros(uint(h)))
	avg := int16((sum + (1 << (lg - 1))) >> lg)
	for k := range ac {
		ac[k] -= avg
	}
}

// CflPredict applies the chroma-from-luma alpha to the DC predicted block in
// dst (7.11.5): dst = Clip1(dst + Round2Signed(alpha*ac, 6)). alpha is
// CflAlphaU or CflAlphaV.
func CflPredict[P pixel.Pixel](dst []P, stride, w, h int, ac []int16, alpha, bitDepth int) {
	_ = ac[w*h-1]
	_ = dst[(h-1)*stride+w-1]
	cflPredict(dst, stride, w, h, ac, alpha, bitDepth)
}

func cflScalar[P pixel.Pixel](dst []P, stride, w, h int, ac []int16, alpha, bitDepth int) {
	maxV := 1<<uint(bitDepth) - 1
	for i := 0; i < h; i++ {
		row := dst[i*stride : i*stride+w]
		a := ac[i*w : i*w+w]
		for j := range row {
			s := alpha * int(a[j])
			if s >= 0 {
				s = (s + 32) >> 6
			} else {
				s = -((-s + 32) >> 6)
			}
			row[j] = P(min(max(int(row[j])+s, 0), maxV))
		}
	}
}
