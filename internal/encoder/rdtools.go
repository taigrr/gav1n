package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"math"

	"github.com/taigrr/gav1n/internal/dsp/ipred"
	"github.com/taigrr/gav1n/internal/spec"
)

// satd returns the sum of absolute 4x4 Hadamard transformed differences of
// src and pred over a w x h block (w, h multiples of 4).
func satd4(diff *[16]int32) int64 {
	var t [16]int32
	for i := 0; i < 4; i++ {
		a0 := diff[i*4] + diff[i*4+1]
		a1 := diff[i*4] - diff[i*4+1]
		a2 := diff[i*4+2] + diff[i*4+3]
		a3 := diff[i*4+2] - diff[i*4+3]
		t[i*4] = a0 + a2
		t[i*4+1] = a1 + a3
		t[i*4+2] = a0 - a2
		t[i*4+3] = a1 - a3
	}
	var s int64
	for j := 0; j < 4; j++ {
		a0 := t[j] + t[4+j]
		a1 := t[j] - t[4+j]
		a2 := t[8+j] + t[12+j]
		a3 := t[8+j] - t[12+j]
		s += int64(iabs32(a0+a2)) + int64(iabs32(a1+a3)) + int64(iabs32(a0-a2)) + int64(iabs32(a1-a3))
	}
	return s
}

func iabs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (fe *frameEnc[P]) satd(plane, x, y, w, h int, pred []P, predStride int) int64 {
	s := &fe.src[plane]
	return encdsp.SATD(s.pix[y*s.stride+x:], s.stride, pred, predStride, w, h)
}

// pruneLuma ranks candidates with a block-level prediction SATD and keeps
// the best few.
func (fe *frameEnc[P]) pruneLuma(g *blockGeom, bsize int, cands []lumaCand, depth int) []lumaCand {
	bw, bh := blockWidth(bsize), blockHeight(bsize)
	x, y := g.miCol*4, g.miRow*4
	sbr := g.miRow & fe.sbMask
	sbc := g.miCol & fe.sbMask
	haveAR := *fe.bd(0, sbr-1, sbc+g.bw4)
	haveBL := *fe.bd(0, sbr+g.bh4, sbc-1)
	pred := fe.predBuf[:bw*bh]
	yCdf := fe.cdf.YMode[spec.Size_Group[bsize]][:]
	if fe.fp.frameIsIntra {
		actx, lctx := fe.grid.yModeCtx(g.miRow, g.miCol)
		yCdf = fe.cdf.IntraFrameYMode[actx][lctx][:]
	}
	sl := math.Sqrt(float64(fe.lambda) / 16)
	cw := min(bw, fe.visW[0]-x)
	chh := min(bh, fe.visH[0]-y)
	for i := range cands {
		m := &cands[i].m
		if m.useFilterIntra && max(bw, bh) > 32 {
			cands[i].score = math.MaxInt64
			continue
		}
		fe.predictIntra(g, 0, x, y, g.availL, g.availU, haveAR, haveBL, m,
			int(spec.Mi_Width_Log2[bsize])+2, int(spec.Mi_Height_Log2[bsize])+2, pred, bw)
		var sd int64
		if cw > 0 && chh > 0 {
			sd = fe.satd(0, x, y, (cw+3)&^3, (chh+3)&^3, pred, bw)
		}
		rate := symCost(yCdf, m.mode, len(yCdf)-1)
		if isDirectional(m.mode) && bsize >= spec.BLOCK_8X8 {
			rate += symCost(fe.cdf.AngleDelta[m.mode-spec.V_PRED][:], m.angleDelta+3, 7)
		}
		cands[i].score = sd + int64(sl*float64(rate)/costOne)
	}
	for i := 1; i < len(cands); i++ {
		for j := i; j > 0 && cands[j].score < cands[j-1].score; j-- {
			cands[j], cands[j-1] = cands[j-1], cands[j]
		}
	}
	n := fe.sp.modePrune
	if r := fe.sp.lumaPruneRatio; r > 0 {
		lim := cands[0].score * int64(r) / 100
		for k := 1; k < n; k++ {
			if cands[k].score > lim {
				n = k
				break
			}
		}
	}
	return cands[:n]
}

// searchCflAlphas picks CfL alphas for U and V minimising prediction SSE.
func (fe *frameEnc[P]) searchCflAlphas(g *blockGeom) (int, int) {
	txSz := fe.getTxSizeUV(g.miSize)
	if fe.lossless {
		txSz = spec.TX_4X4
	}
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	startX := (g.miCol >> uint(fe.subX)) * 4
	startY := (g.miRow >> uint(fe.subY)) * 4
	var alphas [3]int
	for plane := 1; plane < 3; plane++ {
		dc := intraMode{mode: spec.DC_PRED}
		pred := fe.predBuf[:w*h]
		fe.predictTx(g, plane, startX, startY, txSz, 0, 0, &dc, pred, w)
		ac := fe.cflACFor(g, startX, startY, w, h)
		best := int64(math.MaxInt64)
		bestA := 0
		tmp := fe.tmpBuf[:w*h]
		for a := -16; a <= 16; a++ {
			copy(tmp, pred)
			if a != 0 {
				ipred.CflPredict(tmp, w, w, h, ac, a, fe.bitDepth)
			}
			d := fe.sseClip(plane, startX, startY, w, h, tmp, w)
			if d < best {
				best, bestA = d, a
			}
		}
		alphas[plane] = bestA
	}
	return alphas[1], alphas[2]
}
