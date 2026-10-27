package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// intraTxSz is the luma transform size of an intra block at tx depth d.
func intraTxSz(maxRect, d int, lossless bool) int {
	if lossless {
		return spec.TX_4X4
	}
	t := maxRect
	for range d {
		t = int(spec.Split_Tx_Size[t])
	}
	return t
}

// fastIntraTxType returns the transform type used for luma while evaluating intra
// modes in the fast pass: the mode-implied type when it is codable, else
// DCT_DCT.
func fastIntraTxType[P interface{ ~uint8 | ~uint16 }](fe *frameEnc[P], b *blockCtx, txSz int, m *intraMode) int {
	if !txTypeCoded(b, txSz) || fe.dctOnly || fe.sp.txTypes == 0 {
		return spec.DCT_DCT
	}
	return fe.chromaTxType(b, txSz, m.mode)
}

// applyIntraSpeed sets the intra search speed features for speed.
func applyIntraSpeed(s *speedCfg, speed int) {
	if speed >= 3 {
		s.uvPrune = 3
	}
	if speed >= 5 {
		s.uvPrune = 2
		s.lumaPruneRatio = 130
	}
	if speed >= 6 {
		s.intraDepthBest = 2
	}
	if speed >= 8 {
		s.intraFastTx = true
		s.intraFastKeep = 1
		s.intraDepthBest = 1
	}
}

// uvCandidates returns the uv modes to evaluate with full RD. With
// uvPrune > 0 the non-CfL modes are ranked by the SATD of their first
// chroma transform block prediction (both planes) plus the mode rate and
// the best uvPrune are kept; CfL is always kept when allowed.
func (fe *frameEnc[P]) uvCandidates(g *blockGeom, uvCdf []uint16, cflOK bool) []int {
	modes := fe.sp.uvModes
	k := fe.sp.uvPrune
	if k <= 0 || len(modes) <= k+1 {
		return modes
	}
	txSz := fe.getTxSizeUV(g.miSize)
	if fe.lossless {
		txSz = spec.TX_4X4
	}
	w, h := int(spec.Tx_Width[txSz]), int(spec.Tx_Height[txSz])
	x0 := (g.miCol >> uint(fe.subX)) * 4
	y0 := (g.miRow >> uint(fe.subY)) * 4
	cw := (min(w, fe.visW[1]-x0) + 3) &^ 3
	ch := (min(h, fe.visH[1]-y0) + 3) &^ 3
	type sc struct {
		mode  int
		score int64
	}
	var buf [16]sc
	ranked := buf[:0]
	sl := math.Sqrt(float64(fe.lambda) / 16)
	pred := fe.predBuf[:w*h]
	out := fe.uvCandBuf[:0]
	for _, uv := range modes {
		if uv == spec.UV_CFL_PRED {
			if cflOK && fe.sp.cfl {
				out = append(out, uv)
			}
			continue
		}
		var sd int64
		if cw > 0 && ch > 0 {
			m := intraMode{mode: uv}
			for plane := 1; plane < 3; plane++ {
				fe.predictTx(g, plane, x0, y0, txSz, 0, 0, &m, pred, w)
				sd += fe.satd(plane, x0, y0, cw, ch, pred, w)
			}
		}
		rate := symCost(uvCdf, uv, len(uvCdf)-1)
		ranked = append(ranked, sc{uv, sd + int64(sl*float64(rate)/costOne)})
	}
	for i := 1; i < len(ranked); i++ {
		for j := i; j > 0 && ranked[j].score < ranked[j-1].score; j-- {
			ranked[j], ranked[j-1] = ranked[j-1], ranked[j]
		}
	}
	for _, r := range ranked[:min(k, len(ranked))] {
		out = append(out, r.mode)
	}
	fe.uvCandBuf = out
	return out
}

// modeTxTypes keeps the mode-implied transform type and DCT_DCT (or
// ADST_ADST when the implied type is DCT_DCT) of the candidate list, in that
// order (libaom-style mode-based tx type pruning for intra).
func modeTxTypes(types []int, def int) int {
	alt := spec.DCT_DCT
	if def == spec.DCT_DCT {
		alt = spec.ADST_ADST
	}
	n := 0
	for _, want := range [2]int{def, alt} {
		for i, t := range types {
			if t == want {
				types[i], types[n] = types[n], types[i]
				n++
				break
			}
		}
	}
	return max(n, 1)
}
