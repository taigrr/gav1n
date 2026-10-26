package lr

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// SelfGuidedFilters computes the unprojected self-guided filter outputs
// (flt0 for radius r0, flt1 for radius r1; spec 7.17.3) of a w x h block for
// parameter set set. Outputs are w*h row-major in the
// SGRPROJ_RST_BITS-scaled domain. A pass whose radius is zero leaves its
// output untouched and reports false. This is the encoder-side split of
// SelfGuided used to fit projection weights.
func SelfGuidedFilters[P pixel.Pixel](f0, f1 []int32, src []P, srcStride int, w, h int,
	set, bitDepth int, s *Scratch) (has0, has1 bool) {
	prm := &spec.Sgr_Params[set]
	r0, r1 := int(prm[0]), int(prm[2])
	bw := w + 2
	rs := w + 2*Pad
	s.rows = grow(s.rows, rs*(h+2*Pad))
	rows := s.rows
	for y := 0; y < h+2*Pad; y++ {
		loadU(rows[y*rs:(y+1)*rs], src[y*srcStride:])
	}
	s.a = grow(s.a, bw*(h+2))
	s.b = grow(s.b, bw*(h+2))
	if r0 != 0 {
		boxAB(s.a, s.b, rows, w, h, r0, int(prm[1]), bitDepth, 2, s)
		for i := 0; i < h; i++ {
			u := rows[(i+Pad)*rs+Pad : (i+Pad)*rs+Pad+w]
			f := f0[i*w : (i+1)*w]
			if i&1 != 0 {
				sgrOdd(f, s.a[(i+1)*bw:], s.b[(i+1)*bw:], u)
			} else {
				sgrEven(f, s.a[i*bw:], s.b[i*bw:], s.a[(i+2)*bw:], s.b[(i+2)*bw:], u)
			}
		}
	}
	if r1 != 0 {
		boxAB(s.a, s.b, rows, w, h, r1, int(prm[3]), bitDepth, 1, s)
		for i := 0; i < h; i++ {
			u := rows[(i+Pad)*rs+Pad : (i+Pad)*rs+Pad+w]
			sgr3x3(f1[i*w:(i+1)*w], s.a[i*bw:], s.b[i*bw:], bw, u)
		}
	}
	return r0 != 0, r1 != 0
}
