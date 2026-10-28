package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// Global motion parameter coding (5.9.24, 5.9.25) and quantization.

const (
	gmOne           = 1 << spec.WARPEDMODEL_PREC_BITS
	gmAlphaPrecDiff = spec.WARPEDMODEL_PREC_BITS - spec.GM_ALPHA_PREC_BITS
	gmTransPrecDiff = spec.WARPEDMODEL_PREC_BITS - spec.GM_TRANS_PREC_BITS
	gmAlphaMax      = 1 << spec.GM_ABS_ALPHA_BITS
	gmTransMax      = 1 << spec.GM_ABS_TRANS_BITS
)

var gmDefault = [6]int{0, 0, gmOne, 0, 0, gmOne}

func gmParamBits(typ, idx int, hp bool) (absBits, precBits int) {
	absBits, precBits = spec.GM_ABS_ALPHA_BITS, spec.GM_ALPHA_PREC_BITS
	if idx < 2 {
		if typ == spec.TRANSLATION {
			h := b2i(!hp)
			return spec.GM_ABS_TRANS_ONLY_BITS - h, spec.GM_TRANS_ONLY_PREC_BITS - h
		}
		return spec.GM_ABS_TRANS_BITS, spec.GM_TRANS_PREC_BITS
	}
	return
}

func writeGmParam(w *bitio.Writer, typ, idx int, hp bool, prev, val int) {
	absBits, precBits := gmParamBits(typ, idx, hp)
	precDiff := spec.WARPEDMODEL_PREC_BITS - precBits
	round, sub := 0, 0
	if idx%3 == 2 {
		round, sub = gmOne, 1<<uint(precBits)
	}
	mx := 1 << uint(absBits)
	ref := (prev >> uint(precDiff)) - sub
	v := (val - round) >> uint(precDiff)
	writeSubexpRefSigned(w, -mx, mx+1, ref, v)
}

func writeSubexpRefSigned(w *bitio.Writer, low, high, ref, v int) {
	mx, r, x := high-low, ref-low, v-low
	if r<<1 <= mx {
		writeSubexpGm(w, gmRecenter(r, x), mx)
	} else {
		writeSubexpGm(w, gmRecenter(mx-1-r, mx-1-x), mx)
	}
}

func writeSubexpGm(w *bitio.Writer, v, numSyms int) {
	i, mk, k := 0, 0, 3
	for {
		b2 := k
		if i != 0 {
			b2 = k + i - 1
		}
		a := 1 << uint(b2)
		if numSyms <= mk+3*a {
			w.NS(v-mk, numSyms-mk)
			return
		}
		if v >= mk+a {
			w.Bit(1)
			i++
			mk += a
		} else {
			w.Bit(0)
			w.F(v-mk, b2)
			return
		}
	}
}

func gmRecenter(r, v int) int {
	switch {
	case v > 2*r:
		return v
	case v >= r:
		return (v - r) << 1
	}
	return ((r - v) << 1) - 1
}

func writeGmRef(w *bitio.Writer, typ int, p, prev *[6]int, hp bool) {
	w.Bool(typ != spec.IDENTITY)
	if typ != spec.IDENTITY {
		w.Bool(typ == spec.ROTZOOM)
		if typ != spec.ROTZOOM {
			w.Bool(typ == spec.TRANSLATION)
		}
	}
	if typ >= spec.ROTZOOM {
		writeGmParam(w, typ, 2, hp, prev[2], p[2])
		writeGmParam(w, typ, 3, hp, prev[3], p[3])
		if typ == spec.AFFINE {
			writeGmParam(w, typ, 4, hp, prev[4], p[4])
			writeGmParam(w, typ, 5, hp, prev[5], p[5])
		}
	}
	if typ >= spec.TRANSLATION {
		writeGmParam(w, typ, 0, hp, prev[0], p[0])
		writeGmParam(w, typ, 1, hp, prev[1], p[1])
	}
}

// writeGlobalMotion writes global_motion_params() for an inter frame.
func (f *frameParams) writeGlobalMotion(w *bitio.Writer) {
	for ref := spec.LAST_FRAME; ref <= spec.ALTREF_FRAME; ref++ {
		writeGmRef(w, f.gm.typ[ref], &f.gm.params[ref], &f.gmPrev[ref], f.highPrecMv)
	}
}

func gmCostBits(typ int, p, prev *[6]int, hp bool) int {
	w := bitio.NewWriter()
	writeGmRef(w, typ, p, prev, hp)
	return w.Pos()
}

func clampI(v, lo, hi int) int { return min(max(v, lo), hi) }

// gmQuantize converts a float model (m[0], m[1] translation in pixels,
// m[2..5] matrix) to coded-precision params (libaom convert_to_params).
func gmQuantize(m [6]float64, typ int) [6]int {
	var p [6]int
	for i := range 2 {
		v := int(math.Floor(m[i]*(1<<spec.GM_TRANS_PREC_BITS) + 0.5))
		p[i] = clampI(v, -gmTransMax, gmTransMax) << gmTransPrecDiff
	}
	for i := 2; i < 6; i++ {
		diag := 0
		if i == 2 || i == 5 {
			diag = 1 << spec.GM_ALPHA_PREC_BITS
		}
		v := int(math.Floor(m[i]*(1<<spec.GM_ALPHA_PREC_BITS)+0.5)) - diag
		p[i] = (clampI(v, -gmAlphaMax, gmAlphaMax) + diag) << gmAlphaPrecDiff
	}
	gmForceType(&p, typ)
	return p
}

// gmQuantizeTrans quantizes a translation to the TRANSLATION-only
// precision of global_motion_params (1/8 pel, 1/4 without high precision
// mv).
func gmQuantizeTrans(m [6]float64, hp bool) [6]int {
	p := gmDefault
	absBits, precBits := gmParamBits(spec.TRANSLATION, 0, hp)
	for i := range 2 {
		v := int(math.Floor(m[i]*float64(int(1)<<uint(precBits)) + 0.5))
		p[i] = clampI(v, -(1<<uint(absBits)), 1<<uint(absBits)) << uint(spec.WARPEDMODEL_PREC_BITS-precBits)
	}
	return p
}

func gmForceType(p *[6]int, typ int) {
	switch typ {
	case spec.IDENTITY:
		p[0], p[1] = 0, 0
		fallthrough
	case spec.TRANSLATION:
		p[2], p[3] = gmOne, 0
		fallthrough
	case spec.ROTZOOM:
		p[4], p[5] = -p[3], p[2]
	}
}

func gmTypeOf(p *[6]int) int {
	switch {
	case p[2] == gmOne && p[3] == 0 && p[4] == 0 && p[5] == gmOne:
		if p[0] == 0 && p[1] == 0 {
			return spec.IDENTITY
		}
		return spec.TRANSLATION
	case p[2] == p[5] && p[3] == -p[4]:
		return spec.ROTZOOM
	}
	return spec.AFFINE
}

// gmAddOffset adds off coded units to param idx (libaom add_param_offset).
func gmAddOffset(idx, val, off int) int {
	scale, lim := gmAlphaPrecDiff, gmAlphaMax
	if idx < 2 {
		scale, lim = gmTransPrecDiff, gmTransMax
	}
	one := 0
	if idx == 2 || idx == 5 {
		one = gmOne
	}
	v := (val - one) >> uint(scale)
	v = clampI(v+off, -lim, lim)
	return v<<uint(scale) + one
}
