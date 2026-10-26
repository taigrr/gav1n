package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/spec"
)

func iiIntraMode(m uint8) int {
	switch m {
	case spec.II_DC_PRED:
		return spec.DC_PRED
	case spec.II_V_PRED:
		return spec.V_PRED
	case spec.II_H_PRED:
		return spec.H_PRED
	}
	return spec.SMOOTH_PRED
}

// iiIntra predicts the intra part of an inter-intra block for a plane
// (the whole plane block, as in the decoder's compute_prediction).
func (fe *frameEnc[P]) iiIntra(g *blockGeom, plane, x, y int, mode uint8, dst []P, stride int) {
	subX, subY := fe.planeSub(plane)
	planeSz := int(spec.Subsampled_Size[g.miSize][subX][subY])
	num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
	num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
	sbr := (g.miRow & fe.sbMask) >> uint(subY)
	sbc := (g.miCol & fe.sbMask) >> uint(subX)
	availL, availU := g.availL, g.availU
	if plane > 0 {
		availL, availU = g.availLChroma, g.availUChroma
	}
	haveAR := *fe.bd(plane, sbr-1, sbc+num4x4W)
	haveBL := *fe.bd(plane, sbr+num4x4H, sbc-1)
	m := intraMode{mode: iiIntraMode(mode)}
	fe.predictIntra(g, plane, x, y, availL, availU, haveAR, haveBL, &m,
		spec.MI_SIZE_LOG2+int(spec.Mi_Width_Log2[planeSz]), spec.MI_SIZE_LOG2+int(spec.Mi_Height_Log2[planeSz]), dst, stride)
}

// interIntraPredict writes the intra prediction of the current block into
// dst when it is an inter-intra block and reports whether it is.
func (fe *frameEnc[P]) interIntraPredict(plane, x, y int, dst []P, stride int) bool {
	cur := fe.cs.cur
	if cur == nil || !cur.cmp.ii || cur.refFrame[1] != spec.INTRA_FRAME {
		return false
	}
	fe.iiIntra(fe.cs.g, plane, x, y, cur.cmp.iiMode, dst, stride)
	return true
}

// interIntraBlend blends fe.interPreds[0] into the intra prediction in dst.
func (fe *frameEnc[P]) interIntraBlend(dst []P, stride, plane, w, h int, rnd mc.Rounding) {
	const ps = mc.MaxBlock
	cur := fe.cs.cur
	sx, sy := 0, 0
	if cur.cmp.iiWedge {
		if plane == 0 {
			copyWedge(fe.cs.mask[:], int(cur.miSize), 0, int(cur.cmp.wedgeIndex))
		}
		sx, sy = fe.planeSub(plane)
	} else {
		mc.InterIntraMask(fe.cs.mask[:], ps, w, h, int(cur.cmp.iiMode))
	}
	mc.InterIntraBlend(dst, stride, fe.interPreds[0][:], ps, fe.cs.mask[:], ps, w, h, sx, sy, fe.bitDepth, rnd)
}

// searchInterIntra chooses the inter-intra mode of a single reference
// candidate with a luma model RD.
func (fe *frameEnc[P]) searchInterIntra(g *blockGeom, cd *interCand, filter int) (compInfo, bool) {
	x, y, bw, bh, w, h := fe.visBlock(g)
	if w <= 0 || h <= 0 {
		return compInfo{}, false
	}
	blk := fe.candBlk(g, cd, filter)
	rnd := mc.RoundingVars(fe.bitDepth, false)
	_, ref, rs, lx, ly := fe.refPlane(cd.refs[0], 0)
	m := cd.m[0]
	sx, sy, stx, sty := mc.ScaleMV(x, y, int(m[0]), int(m[1]), 0, 0, fe.seq.width, fe.seq.height, fe.seq.width, fe.seq.height)
	inter := fe.cs.inter[:bw*bh]
	intra := fe.cs.intra[:bw*bh]
	buf := fe.cs.blend[:bw*bh]
	mask := fe.cs.mask[:]
	mc.PredictSingle(inter, bw, ref, rs, lx, ly, sx, sy, stx, sty, bw, bh, blk.interp[1], blk.interp[0], fe.bitDepth, rnd)
	npix := w * h
	eval := func(pred []P, ci compInfo) int64 {
		blk.cmp = ci
		s := fe.countSink()
		fe.writeInterIntra(&s, &fe.cdf, &blk)
		sse := fe.sseClip(0, x, y, w, h, pred, bw)
		return fe.modelRD(sse, npix, fe.acQ[0]) + fe.lambda*int64(s.cost)
	}
	blendWith := func(mk []uint8, stride int) {
		for i := 0; i < bh; i++ {
			for j := 0; j < bw; j++ {
				mv := int32(mk[i*stride+j])
				buf[i*bw+j] = P((mv*int32(intra[i*bw+j]) + (64-mv)*int32(inter[i*bw+j]) + 32) >> 6)
			}
		}
	}
	bestJ := eval(inter, compInfo{})
	best := compInfo{}
	bestMode := -1
	var modeJ int64 = 1<<63 - 1
	for mode := 0; mode < spec.INTERINTRA_MODES; mode++ {
		fe.iiIntra(g, 0, x, y, uint8(mode), intra, bw)
		mc.InterIntraMask(mask, bw, bw, bh, mode)
		blendWith(mask, bw)
		ci := compInfo{ii: true, iiMode: uint8(mode)}
		j := eval(buf, ci)
		if j < modeJ {
			modeJ, bestMode = j, mode
		}
		if j < bestJ {
			bestJ, best = j, ci
		}
	}
	fe.iiIntra(g, 0, x, y, uint8(bestMode), intra, bw)
	src := &fe.src[0]
	ra, rdf := fe.cs.ra[:], fe.cs.rd[:]
	for i := 0; i < h; i++ {
		srow := src.pix[(y+i)*src.stride+x:]
		for j := 0; j < w; j++ {
			sv := int32(srow[j])
			rn := sv - int32(inter[i*bw+j])
			ra[i*bw+j] = rn
			rdf[i*bw+j] = sv - int32(intra[i*bw+j]) - rn
		}
	}
	bestE := int64(1<<63 - 1)
	bestIdx := 0
	for idx := 0; idx < 16; idx++ {
		mk := mc.WedgeMask(g.miSize, 0, idx)
		var e int64
		for i := 0; i < h; i++ {
			for j := 0; j < w; j++ {
				k := i*bw + j
				v := 64*int64(ra[k]) + int64(mk[k])*int64(rdf[k])
				e += v * v
			}
		}
		if e < bestE {
			bestE, bestIdx = e, idx
		}
	}
	blendWith(mc.WedgeMask(g.miSize, 0, bestIdx), bw)
	ci := compInfo{ii: true, iiMode: uint8(bestMode), iiWedge: true, wedgeIndex: uint8(bestIdx)}
	if j := eval(buf, ci); j < bestJ {
		best = ci
	}
	return best, best.ii
}
