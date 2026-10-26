package encoder

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

// lrRefs holds the per-tile reference values of loop restoration
// coefficients (RefLrWiener / RefSgrXqd).
type lrRefs struct {
	init   bool
	wiener [3][2][3]int
	xqd    [3][2]int
}

func (r *lrRefs) reset() {
	r.init = true
	for p := range 3 {
		for pass := range 2 {
			r.xqd[p][pass] = int(spec.Sgrproj_Xqd_Mid[pass])
			for i := range 3 {
				r.wiener[p][pass][i] = int(spec.Wiener_Taps_Mid[i])
			}
		}
	}
}

// writeLR codes the restoration units whose top-left lies in the superblock
// at (r, c) (spec 5.11.57 read_lr).
func (w *sbWriter[P]) writeLR(r, c int) {
	fe := w.fe
	st := fe.lr
	if st == nil || !st.active || w.s.enc == nil {
		return
	}
	if !w.lrRef.init {
		w.lrRef.reset()
	}
	n4 := int(spec.Num_4x4_Blocks_Wide[fe.sbSize])
	for plane := 0; plane < fe.numPlanes; plane++ {
		lp := &st.planes[plane]
		if lp.frameType == spec.RESTORE_NONE {
			continue
		}
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = fe.subX, fe.subY
		}
		us := lp.unitSize
		rowStart := (r*(spec.MI_SIZE>>uint(subY)) + us - 1) / us
		rowEnd := min(lp.rows, ((r+n4)*(spec.MI_SIZE>>uint(subY))+us-1)/us)
		num, den := spec.MI_SIZE>>uint(subX), us
		if d := fe.fp.superresDenom; d != 0 {
			num *= d
			den *= spec.SUPERRES_NUM
		}
		colStart := (c*num + den - 1) / den
		colEnd := min(lp.cols, ((c+n4)*num+den-1)/den)
		for ur := rowStart; ur < rowEnd; ur++ {
			for uc := colStart; uc < colEnd; uc++ {
				writeLRUnit(&w.s, w.cdf, &w.lrRef, plane, lp.frameType, &lp.units[ur*lp.cols+uc])
			}
		}
	}
}

func writeLRUnit(s *sink, cdf *CDFContext, ref *lrRefs, plane, frameType int, u *lrUnit) {
	rt := int(u.typ)
	switch frameType {
	case spec.RESTORE_WIENER:
		s.symbol(b2i(rt == spec.RESTORE_WIENER), cdf.UseWiener[:])
	case spec.RESTORE_SGRPROJ:
		s.symbol(b2i(rt == spec.RESTORE_SGRPROJ), cdf.UseSgrproj[:])
	default:
		s.symbol(rt, cdf.RestorationType[:])
	}
	switch rt {
	case spec.RESTORE_WIENER:
		first := 0
		if plane > 0 {
			first = 1
		}
		for pass := range 2 {
			for j := first; j < 3; j++ {
				mn, mx := int(spec.Wiener_Taps_Min[j]), int(spec.Wiener_Taps_Max[j])
				v := int(u.wiener[pass][j])
				writeSignedSubexpWithRef(s, mn, mx+1, int(spec.Wiener_Taps_K[j]), ref.wiener[plane][pass][j], v)
				ref.wiener[plane][pass][j] = v
			}
		}
	case spec.RESTORE_SGRPROJ:
		set := int(u.sgrSet)
		s.literal(set, spec.SGRPROJ_PARAMS_BITS)
		for i := range 2 {
			radius := spec.Sgr_Params[set][i*2]
			mn, mx := int(spec.Sgrproj_Xqd_Min[i]), int(spec.Sgrproj_Xqd_Max[i])
			v := int(u.xqd[i])
			if radius != 0 {
				writeSignedSubexpWithRef(s, mn, mx+1, spec.SGRPROJ_PRJ_SUBEXP_K, ref.xqd[plane][i], v)
			}
			ref.xqd[plane][i] = v
		}
	}
}

func recenterNonneg(r, v int) int {
	switch {
	case v > r<<1:
		return v
	case v >= r:
		return (v - r) << 1
	default:
		return ((r - v) << 1) - 1
	}
}

// subexpValue maps x in [low, high) with reference r to the subexp-coded
// value (inverse of decode_signed_subexp_with_ref_bool).
func subexpValue(low, high, r, x int) (v, numSyms int) {
	mx := high - low
	rr := r - low
	xx := x - low
	if rr<<1 <= mx {
		return recenterNonneg(rr, xx), mx
	}
	return recenterNonneg(mx-1-rr, mx-1-xx), mx
}

func writeSignedSubexpWithRef(s *sink, low, high, k, r, x int) {
	v, n := subexpValue(low, high, r, x)
	i, mk := 0, 0
	for {
		b2 := k
		if i != 0 {
			b2 = k + i - 1
		}
		a := 1 << uint(b2)
		if n <= mk+3*a {
			writeNS(s, v-mk, n-mk)
			return
		}
		if v >= mk+a {
			s.literal(1, 1)
			i++
			mk += a
		} else {
			s.literal(0, 1)
			s.literal(v-mk, b2)
			return
		}
	}
}

// subexpBits returns the number of bits writeSignedSubexpWithRef emits.
func subexpBits(low, high, k, r, x int) int {
	v, n := subexpValue(low, high, r, x)
	i, mk, nb := 0, 0, 0
	for {
		b2 := k
		if i != 0 {
			b2 = k + i - 1
		}
		a := 1 << uint(b2)
		if n <= mk+3*a {
			w := bits.Len(uint(n - mk))
			if v-mk < (1<<uint(w))-(n-mk) {
				return nb + w - 1
			}
			return nb + w
		}
		nb++
		if v >= mk+a {
			i++
			mk += a
		} else {
			return nb + b2
		}
	}
}

// wienerCoefBits / sgrCoefBits return the coefficient rate (costOne units)
// of a unit given the references.
func wienerCoefBits(ref *[2][3]int, c *[2][3]int8, chroma bool) int {
	first := 0
	if chroma {
		first = 1
	}
	n := 0
	for pass := range 2 {
		for j := first; j < 3; j++ {
			n += subexpBits(int(spec.Wiener_Taps_Min[j]), int(spec.Wiener_Taps_Max[j])+1,
				int(spec.Wiener_Taps_K[j]), ref[pass][j], int(c[pass][j]))
		}
	}
	return n * costOne
}

func sgrCoefBits(ref *[2]int, set int, xqd [2]int8) int {
	n := spec.SGRPROJ_PARAMS_BITS
	for i := range 2 {
		if spec.Sgr_Params[set][i*2] != 0 {
			n += subexpBits(int(spec.Sgrproj_Xqd_Min[i]), int(spec.Sgrproj_Xqd_Max[i])+1,
				spec.SGRPROJ_PRJ_SUBEXP_K, ref[i], int(xqd[i]))
		}
	}
	return n * costOne
}
