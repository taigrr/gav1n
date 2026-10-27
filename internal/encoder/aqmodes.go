package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// var16 returns the mean 8x8 per-pixel variance of each 16x16 luma block
// (4x4 mi units), with cols x rows blocks.
func (fe *frameEnc[P]) var16() ([]float64, int, int) {
	cols, rows := (fe.miCols+3)>>2, (fe.miRows+3)>>2
	out := make([]float64, cols*rows)
	src := &fe.src[0]
	shift := 2 * (fe.bitDepth - 8)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			s, n := 0.0, 0.0
			for y := r * 4; y < min(fe.miRows, r*4+4); y += 2 {
				for x := c * 4; x < min(fe.miCols, c*4+4); x += 2 {
					s += float64(perPixelVar8x8(src.pix[y*4*src.stride+x*4:], src.stride, shift))
					n++
				}
			}
			out[r*cols+c] = s / max(n, 1)
		}
	}
	return out, cols, rows
}

func (a *aqFrame) setAltQ(seg, delta, base int) {
	delta = max(delta, 1-base)
	delta = min(delta, 255-base)
	if delta != 0 {
		a.segEnabled = true
		a.feat[seg][spec.SEG_LVL_ALT_Q] = true
		a.data[seg][spec.SEG_LVL_ALT_Q] = delta
	}
}

// aqVariance mirrors libaom's variance AQ: energy relative to the frame
// mean selects one of the rate ratios {2.5, 2, 1.5, 1, 0.75}.
func (fe *frameEnc[P]) aqVariance(a *aqFrame) {
	v, cols, _ := fe.var16()
	mean := 0.0
	for i := range v {
		v[i] = math.Log(1 + v[i])
		mean += v[i]
	}
	mean /= float64(len(v))
	ratios := [8]float64{0, 2.5, 2.0, 1.5, 1.25, 0.75}
	base := fe.fp.baseQIdx
	for s := 1; s <= 5; s++ {
		a.setAltQ(s, qDeltaForRatio(base, math.Pow(ratios[s], 0.25), fe.bitDepth), base)
	}
	a.want = make([]uint8, fe.miRows*fe.miCols)
	for r := 0; r < fe.miRows; r++ {
		for c := 0; c < fe.miCols; c++ {
			e := int(math.Round(v[(r>>2)*cols+(c>>2)] - mean))
			seg := 0
			switch {
			case e <= -4:
				seg = 1
			case e == -3:
				seg = 2
			case e == -2:
				seg = 3
			case e == -1:
				seg = 4
			case e == 1:
				seg = 5
			}
			a.want[r*fe.miCols+c] = uint8(seg)
		}
	}
}

// sbVar returns the mean variance of each superblock.
func (fe *frameEnc[P]) sbVar(a *aqFrame) []float64 {
	v, cols, _ := fe.var16()
	out := make([]float64, a.sbCols*a.sbRows)
	k := fe.sbSize4 >> 2
	for i := range out {
		sr, sc := i/a.sbCols, i%a.sbCols
		s, n := 0.0, 0.0
		for r := sr * k; r < min(sr*k+k, (fe.miRows+3)>>2); r++ {
			for c := sc * k; c < min(sc*k+k, cols); c++ {
				s += v[r*cols+c]
				n++
			}
		}
		out[i] = s / max(n, 1)
	}
	return out
}

func (fe *frameEnc[P]) fillSBMap(a *aqFrame, seg func(i int) int) {
	a.want = make([]uint8, fe.miRows*fe.miCols)
	for r := 0; r < fe.miRows; r++ {
		for c := 0; c < fe.miCols; c++ {
			a.want[r*fe.miCols+c] = uint8(seg(a.sbIdx(r, c)))
		}
	}
}

// aqComplexity mirrors libaom's complexity AQ: low-complexity superblocks
// of anchor frames get finer quantizers (ratios 1.75, 1.25, 1.05).
func (fe *frameEnc[P]) aqComplexity(a *aqFrame) {
	v := fe.sbVar(a)
	mean := 0.0
	for _, x := range v {
		mean += x
	}
	mean /= float64(len(v))
	base := fe.fp.baseQIdx
	for s, r := range []float64{1.75, 1.25, 1.05} {
		a.setAltQ(s+1, qDeltaForRatio(base, r, fe.bitDepth), base)
	}
	fe.fillSBMap(a, func(i int) int {
		rc := v[i] / max(mean, 1e-9)
		switch {
		case rc < 0.15:
			return 1
		case rc < 0.30:
			return 2
		case rc < 0.55:
			return 3
		}
		return 0
	})
}

// aqCyclic refreshes a rolling set of superblocks with a boosted quantizer.
func (fe *frameEnc[P]) aqCyclic(a *aqFrame) {
	p := &fe.fp.aqp
	if p.cyclicCount == 0 {
		return
	}
	base := fe.fp.baseQIdx
	d := qDeltaForRatio(base, 2.0, fe.bitDepth)
	a.setAltQ(1, max(d, -base*60/100), base)
	n := a.sbCols * a.sbRows
	fe.fillSBMap(a, func(i int) int {
		if (i-p.cyclicStart+n)%n < p.cyclicCount {
			return 1
		}
		return 0
	})
}

// aqTPL derives per-superblock qindex from the TPL model like libaom's
// objective delta q mode: beta = r0 / r_sb, step scaled by 1/sqrt(beta).
func (fe *frameEnc[P]) aqTPL(a *aqFrame) {
	t := fe.fp.aqp.tpl
	if t == nil {
		return
	}
	base := fe.fp.baseQIdx
	bd := (fe.bitDepth - 8) >> 1
	a.dqPresent, a.dqRes = true, 2
	a.sbQ = make([]int, a.sbCols*a.sbRows)
	sbPix := fe.sbSize4 * 4
	lrk := make([]float64, len(a.sbQ))
	ok := make([]bool, len(a.sbQ))
	var lsum, lw float64
	for i := range a.sbQ {
		y0, x0 := (i/a.sbCols)*sbPix, (i%a.sbCols)*sbPix
		var li, lm, wsum float64
		for r := y0 / t.bs; r < min((y0+sbPix+t.bs-1)/t.bs, t.rows); r++ {
			for c := x0 / t.bs; c < min((x0+sbPix+t.bs-1)/t.bs, t.cols); c++ {
				k := r*t.cols + c
				ic := max(t.intra[k], 1)
				w := max(t.inter[k], 1)
				li += math.Log(ic) * w
				lm += math.Log(ic+t.dep[k]) * w
				wsum += w
			}
		}
		if wsum > 0 {
			lrk[i], ok[i] = (li-lm)/wsum, true
			lsum += lrk[i] * wsum
			lw += wsum
		}
	}
	lr0 := 0.0
	if lw > 0 {
		lr0 = lsum / lw
	}
	for i := range a.sbQ {
		q := base
		if ok[i] {
			beta := math.Exp(lr0 - lrk[i])
			cur := float64(spec.Dc_Qlookup[bd][base])
			newq := math.Round(cur / math.Sqrt(beta))
			if newq < cur {
				for q > 0 && float64(spec.Dc_Qlookup[bd][q]) > newq {
					q--
				}
			} else if newq > cur {
				for q < 255 && float64(spec.Dc_Qlookup[bd][q]) < newq {
					q++
				}
			}
		}
		off := min(max((q-base)/2, -35), 35)
		off = int(math.Round(float64(off)/4)) * 4
		q = base + off
		for q < 1 {
			q += 4
		}
		for q > 255 {
			q -= 4
		}
		a.sbQ[i] = q
	}
}

// aqTest builds deterministic syntax-exercising configurations.
func (fe *frameEnc[P]) aqTest(a *aqFrame) {
	fp := fe.fp
	base := fp.baseQIdx
	f := fp.aqp.frame
	mode := fp.aqp.mode
	switch mode {
	case aqTestSeg, aqTestDelta:
		a.setAltQ(1, -12, base)
		a.setAltQ(2, 16, base)
		a.feat[2][spec.SEG_LVL_ALT_LF_Y_V+1], a.data[2][spec.SEG_LVL_ALT_LF_Y_V+1] = true, -5
		a.feat[3][spec.SEG_LVL_ALT_LF_Y_V], a.data[3][spec.SEG_LVL_ALT_LF_Y_V] = true, 7
		a.feat[3][spec.SEG_LVL_ALT_LF_Y_V+3], a.data[3][spec.SEG_LVL_ALT_LF_Y_V+3] = true, -3
		a.segEnabled = true
		ph := f / 2
		a.want = make([]uint8, fe.miRows*fe.miCols)
		for r := 0; r < fe.miRows; r++ {
			for c := 0; c < fe.miCols; c++ {
				a.want[r*fe.miCols+c] = uint8(((r >> 2) + (c >> 3) + ph) % 4)
			}
		}
		if mode == aqTestDelta {
			a.dqPresent, a.dqRes = true, 1
			a.dlfPresent, a.dlfRes, a.dlfMulti = true, 0, f%2 == 0
			a.sbQ = make([]int, a.sbCols*a.sbRows)
			a.sbLF = make([][4]int, len(a.sbQ))
			for i := range a.sbQ {
				k := (i*7 + f) % 5
				a.sbQ[i] = min(max(base+(k-2)*6, 2), 254)
				a.sbQ[i] -= (a.sbQ[i] - base) & 1
				a.sbLF[i] = [4]int{k - 2, 2 - k, k, -k}
			}
		}
	case aqTestLossless:
		a.segEnabled = true
		a.feat[1][spec.SEG_LVL_ALT_Q], a.data[1][spec.SEG_LVL_ALT_Q] = true, -base
		for i := 0; i < 4; i++ {
			a.feat[1][spec.SEG_LVL_ALT_LF_Y_V+i], a.data[1][spec.SEG_LVL_ALT_LF_Y_V+i] = true, -63
		}
		a.setAltQ(2, 10, base)
		a.want = make([]uint8, fe.miRows*fe.miCols)
		for r := 0; r < fe.miRows; r++ {
			for c := 0; c < fe.miCols; c++ {
				a.want[r*fe.miCols+c] = uint8(((r >> 3) + (c >> 3) + f) % 3)
			}
		}
	case aqTestFeatures:
		a.segEnabled = true
		a.setAltQ(1, 20, base)
		if fp.frameIsIntra {
			a.feat[2][spec.SEG_LVL_SKIP] = true
			a.feat[3][spec.SEG_LVL_REF_FRAME] = true
		} else {
			a.feat[2][spec.SEG_LVL_REF_FRAME], a.data[2][spec.SEG_LVL_REF_FRAME] = true, spec.LAST_FRAME
			a.feat[3][spec.SEG_LVL_GLOBALMV] = true
			a.feat[4][spec.SEG_LVL_SKIP] = true
			a.feat[5][spec.SEG_LVL_REF_FRAME] = true // intra only
			a.setAltQ(5, -10, base)
		}
		n := 4
		if !fp.frameIsIntra {
			n = 6
		}
		a.want = make([]uint8, fe.miRows*fe.miCols)
		for r := 0; r < fe.miRows; r++ {
			for c := 0; c < fe.miCols; c++ {
				a.want[r*fe.miCols+c] = uint8(((r>>2)*3 + (c >> 2) + f) % n)
			}
		}
	}
}

// Quantizer matrix levels: qindex 0 maps to qmFirst, 255 to qmLast (15 is
// flat).
const qmFirst, qmLast = 8, 15
