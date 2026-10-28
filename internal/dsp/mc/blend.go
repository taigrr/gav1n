package mc

import "github.com/taigrr/gav1n/internal/pixel"

func storeRow[P pixel.Pixel](dst []P, src []int32) {
	// src is already clipped to the pixel range, so Put is a plain store.
	if putSIMD(dst, 0, src, 0, len(src), 1, 16) {
		return
	}
	for i, v := range src {
		dst[i] = P(v)
	}
}

// Put writes Clip1(pred) for a single (non-compound, non-interintra)
// prediction. It is also used to clip obmcPred before OverlapBlend.
func Put[P pixel.Pixel](dst []P, dstStride int, pred []int32, predStride, w, h, bitDepth int) {
	if putSIMD(dst, dstStride, pred, predStride, w, h, bitDepth) {
		return
	}
	maxv := int32(1)<<bitDepth - 1
	for i := range h {
		s := pred[i*predStride : i*predStride+w]
		d := dst[i*dstStride : i*dstStride+w]
		for j, v := range s {
			d[j] = P(clip1(v, maxv))
		}
	}
}

// Avg is the COMPOUND_AVERAGE output:
// Clip1(Round2(p0 + p1, 1 + InterPostRound)).
func Avg[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride, w, h, bitDepth int, rnd Rounding) {
	var tmp [MaxBlock]int32
	maxv := int32(1)<<bitDepth - 1
	for i := range h {
		out := tmp[:w]
		avgRow(out, p0[i*predStride:i*predStride+w], p1[i*predStride:i*predStride+w], 1+rnd.PostRound, maxv)
		storeRow(dst[i*dstStride:i*dstStride+w], out)
	}
}

// DistAvg is the COMPOUND_DISTANCE output:
// Clip1(Round2(fwd*p0 + bck*p1, 4 + InterPostRound)).
func DistAvg[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride, w, h, fwd, bck, bitDepth int, rnd Rounding) {
	var tmp [MaxBlock]int32
	maxv := int32(1)<<bitDepth - 1
	for i := range h {
		out := tmp[:w]
		distRow(out, p0[i*predStride:i*predStride+w], p1[i*predStride:i*predStride+w], int32(fwd), int32(bck), 4+rnd.PostRound, maxv)
		storeRow(dst[i*dstStride:i*dstStride+w], out)
	}
}

func avgRowScalar(out, a, b []int32, sh int, maxv int32) {
	a = a[:len(out)]
	b = b[:len(out)]
	for j := range out {
		out[j] = clip1(round2(a[j]+b[j], sh), maxv)
	}
}

func distRowScalar(out, a, b []int32, fwd, bck int32, sh int, maxv int32) {
	a = a[:len(out)]
	b = b[:len(out)]
	for j := range out {
		out[j] = clip1(round2(fwd*a[j]+bck*b[j], sh), maxv)
	}
}

func maskAt(mask []uint8, maskStride, x, y, subX, subY int) int32 {
	switch {
	case subX == 0 && subY == 0:
		return int32(mask[y*maskStride+x])
	case subX != 0 && subY == 0:
		r := mask[y*maskStride+2*x:]
		return (int32(r[0]) + int32(r[1]) + 1) >> 1
	default:
		r0 := mask[2*y*maskStride+2*x:]
		r1 := mask[(2*y+1)*maskStride+2*x:]
		return (int32(r0[0]) + int32(r0[1]) + int32(r1[0]) + int32(r1[1]) + 2) >> 2
	}
}

// MaskBlend is the compound branch of the mask blend process (7.11.3.14)
// for COMPOUND_WEDGE and COMPOUND_DIFFWTD. mask is the luma-resolution Mask
// (stride maskStride); subX/subY are the current plane subsampling.
func MaskBlend[P pixel.Pixel](dst []P, dstStride int, p0, p1 []int32, predStride int, mask []uint8, maskStride, w, h, subX, subY, bitDepth int, rnd Rounding) {
	maxv := int32(1)<<bitDepth - 1
	sh := 6 + rnd.PostRound
	for y := range h {
		a := p0[y*predStride : y*predStride+w]
		b := p1[y*predStride : y*predStride+w]
		d := dst[y*dstStride : y*dstStride+w]
		if subX == 0 && subY == 0 {
			m := mask[y*maskStride : y*maskStride+w]
			for x := range d {
				mv := int32(m[x])
				d[x] = P(clip1(round2(mv*a[x]+(64-mv)*b[x], sh), maxv))
			}
			continue
		}
		for x := range d {
			mv := maskAt(mask, maskStride, x, y, subX, subY)
			d[x] = P(clip1(round2(mv*a[x]+(64-mv)*b[x], sh), maxv))
		}
	}
}

// InterIntraBlend is the interintra branch of the mask blend process
// (7.11.3.14). dst must already contain the intra prediction (pred1); p0 is
// the inter prediction. Pass subX = subY = 0 unless wedge_interintra is set.
func InterIntraBlend[P pixel.Pixel](dst []P, dstStride int, p0 []int32, predStride int, mask []uint8, maskStride, w, h, subX, subY, bitDepth int, rnd Rounding) {
	maxv := int32(1)<<bitDepth - 1
	for y := range h {
		a := p0[y*predStride : y*predStride+w]
		d := dst[y*dstStride : y*dstStride+w]
		for x := range d {
			mv := maskAt(mask, maskStride, x, y, subX, subY)
			pred0 := clip1(round2(a[x], rnd.PostRound), maxv)
			pred1 := int32(d[x])
			d[x] = P((mv*pred1 + (64-mv)*pred0 + 32) >> 6)
		}
	}
}

// OverlapBlend is the overlap blending process (7.11.3.10). dst is
// CurrFrame at (predX, predY); obmc holds the clipped obmcPred. pass 0
// blends from above (mask indexed by row), pass 1 from the left (by column).
func OverlapBlend[P pixel.Pixel](dst []P, dstStride int, obmc []P, obmcStride, w, h int, mask []uint8, pass int) {
	for i := range h {
		d := dst[i*dstStride : i*dstStride+w]
		o := obmc[i*obmcStride : i*obmcStride+w]
		if pass == 0 {
			m := uint32(mask[i])
			for j := range d {
				d[j] = P((m*uint32(d[j]) + (64-m)*uint32(o[j]) + 32) >> 6)
			}
			continue
		}
		mk := mask[:w]
		for j := range d {
			m := uint32(mk[j])
			d[j] = P((m*uint32(d[j]) + (64-m)*uint32(o[j]) + 32) >> 6)
		}
	}
}
