package encoder

import (
	"github.com/taigrr/gav1n/internal/spec"
)

// txbCoder bundles what the coefficient rate functions need.
type txbCoder struct {
	cdf     *CDFContext
	txSz    int
	txSzCtx int
	ptype   int
	txClass int
	bwl     int
	width   int
	height  int
	quant   []uint8
}

func newTxbCoder(cdf *CDFContext, txSz, txType, plane int, scratch *[1024]uint8) txbCoder {
	adj := int(spec.Adjusted_Tx_Size[txSz])
	bwl := int(spec.Tx_Width_Log2[adj])
	tc := txbCoder{
		cdf:     cdf,
		txSz:    txSz,
		txSzCtx: (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1,
		ptype:   b2i(plane > 0),
		txClass: getTxClass(txType),
		bwl:     bwl,
		width:   1 << uint(bwl),
		height:  int(spec.Tx_Height[adj]),
	}
	tc.quant = scratch[:tc.width*tc.height]
	clear(tc.quant)
	return tc
}

func (tc *txbCoder) baseCtx(pos int) int {
	row := pos >> uint(tc.bwl)
	col := pos - (row << uint(tc.bwl))
	mag := 0
	for idx := 0; idx < spec.SIG_REF_DIFF_OFFSET_NUM; idx++ {
		rr := row + int(spec.Sig_Ref_Diff_Offset[tc.txClass][idx][0])
		cc := col + int(spec.Sig_Ref_Diff_Offset[tc.txClass][idx][1])
		if rr < tc.height && cc < tc.width {
			mag += min(int(tc.quant[(rr<<uint(tc.bwl))+cc]), 3)
		}
	}
	cctx := min((mag+1)>>1, 4)
	if tc.txClass == spec.TX_CLASS_2D {
		if row == 0 && col == 0 {
			return 0
		}
		return cctx + int(spec.Coeff_Base_Ctx_Offset[tc.txSz][min(row, 4)][min(col, 4)])
	}
	idx := col
	if tc.txClass == spec.TX_CLASS_VERT {
		idx = row
	}
	return cctx + int(spec.Coeff_Base_Pos_Ctx_Offset[min(idx, 2)])
}

func (tc *txbCoder) brCtx(pos int) int {
	row := pos >> uint(tc.bwl)
	col := pos - (row << uint(tc.bwl))
	mag := 0
	for idx := 0; idx < 3; idx++ {
		rr := row + int(spec.Mag_Ref_Offset_With_Tx_Class[tc.txClass][idx][0])
		cc := col + int(spec.Mag_Ref_Offset_With_Tx_Class[tc.txClass][idx][1])
		if rr < tc.height && cc < tc.width {
			mag += min(int(tc.quant[rr*tc.width+cc]), spec.COEFF_BASE_RANGE+spec.NUM_BASE_LEVELS+1)
		}
	}
	mag = min((mag+1)>>1, 6)
	switch {
	case pos == 0:
		return mag
	case tc.txClass == 0:
		if row < 2 && col < 2 {
			return mag + 7
		}
	case tc.txClass == 1:
		if col == 0 {
			return mag + 7
		}
	default:
		if row == 0 {
			return mag + 7
		}
	}
	return mag + 14
}

// levelRate returns the rate of coding magnitude level at pos (not the
// last coefficient), excluding the sign.
func (tc *txbCoder) levelRate(pos, level, baseCtx int) int {
	c := tc.cdf
	r := symCost(c.CoeffBase[tc.txSzCtx][tc.ptype][baseCtx][:], min(level, 3), 4)
	return r + tc.brRate(pos, level)
}

func (tc *txbCoder) lastRate(ci, level int) int {
	var cctx int
	area := tc.height << uint(tc.bwl)
	switch {
	case ci == 0:
		cctx = 0
	case ci <= area/8:
		cctx = 1
	case ci <= area/4:
		cctx = 2
	default:
		cctx = 3
	}
	return symCost(tc.cdf.CoeffBaseEob[tc.txSzCtx][tc.ptype][cctx][:], min(level, 3)-1, 3)
}

func (tc *txbCoder) brRate(pos, level int) int {
	if level <= spec.NUM_BASE_LEVELS {
		return 0
	}
	cdf := tc.cdf.CoeffBr[min(tc.txSzCtx, spec.TX_32X32)][tc.ptype][tc.brCtx(pos)][:]
	rem := level - spec.NUM_BASE_LEVELS - 1
	r := 0
	for idx := 0; idx < spec.COEFF_BASE_RANGE/(spec.BR_CDF_SIZE-1); idx++ {
		br := min(rem, spec.BR_CDF_SIZE-1)
		r += symCost(cdf, br, spec.BR_CDF_SIZE)
		rem -= br
		if br < spec.BR_CDF_SIZE-1 {
			break
		}
	}
	if level > spec.NUM_BASE_LEVELS+spec.COEFF_BASE_RANGE {
		x := level - spec.NUM_BASE_LEVELS - spec.COEFF_BASE_RANGE
		n := 0
		for t := x; t > 0; t >>= 1 {
			n++
		}
		r += (2*n - 1) * costOne
	}
	return r
}

// optimizeTxb is a greedy trellis-like level optimisation in reverse scan
// order using exact symbol rates for the already decided neighbourhood.
func (fe *frameEnc[P]) optimizeTxb(levels, coeffs []int32, scan []uint16, eob, txSz, txType, plane, dcQ, acQ int) int {
	sh := dqShift(txSz)
	distShift := uint(costShift + 4 + 2*sh)
	tc := newTxbCoder(&fe.cdf, txSz, txType, plane, &fe.quantScr)
	lambda := fe.lambda
	distOf := func(a, lv, q int64) int64 {
		e := a - ((lv * q) >> sh)
		return (e * e) << distShift >> 6
	}
	for ci := eob - 1; ci >= 0; ci-- {
		pos := int(scan[ci])
		lv := int(levels[pos])
		if lv == 0 {
			continue
		}
		neg := lv < 0
		if neg {
			lv = -lv
		}
		q := int64(acQ)
		if pos == 0 {
			q = int64(dcQ)
		}
		a := int64(coeffs[pos])
		if a < 0 {
			a = -a
		}
		best := lv
		var bestJ int64
		signRate := costOne
		if ci == eob-1 {
			bestJ = distOf(a, int64(lv), q) + lambda*int64(tc.lastRate(ci, lv)+tc.brRate(pos, lv)+signRate)
			if lv > 1 {
				j := distOf(a, int64(lv-1), q) + lambda*int64(tc.lastRate(ci, lv-1)+tc.brRate(pos, lv-1)+signRate)
				if j < bestJ {
					best, bestJ = lv-1, j
				}
			}
		} else {
			bc := tc.baseCtx(pos)
			bestJ = distOf(a, int64(lv), q) + lambda*int64(tc.levelRate(pos, lv, bc)+signRate)
			j := distOf(a, int64(lv-1), q) + lambda*int64(tc.levelRate(pos, lv-1, bc))
			if lv-1 > 0 {
				j += lambda * int64(signRate)
			}
			if j < bestJ {
				best, bestJ = lv-1, j
			}
		}
		if neg {
			levels[pos] = int32(-best)
		} else {
			levels[pos] = int32(best)
		}
		tc.quant[pos] = uint8(min(best, 15))
	}
	for eob > 0 && levels[scan[eob-1]] == 0 {
		eob--
	}
	return eob
}
