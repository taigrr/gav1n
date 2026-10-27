package encoder

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

// optimizeTxbRate is optimizeTxb fused with coefficient rate counting: it
// returns the optimised eob together with the rate coeffCost would report
// for the result (eob onwards, excluding txb_skip and the tx type) and the
// culLevel / dcCategory contexts. RDOQ only ever lowers a magnitude by one
// and never zeroes the last coefficient, so the eob is unchanged and every
// context seen while deciding (later scan positions) is final.
func (fe *frameEnc[P]) optimizeTxbRate(levels, coeffs []int32, scan []uint16, eob, txSz, txType, plane, dcQ, acQ int,
	dcSignCdf []uint16) (outEob, rate, culLevel, dcCategory int) {
	sh := dqShift(txSz)
	distShift := uint(costShift + 4 + 2*sh)
	tc := newTxbCoder(&fe.cdf, txSz, txType, plane, &fe.rdoqGrid)
	baseCdfs := &fe.cdf.CoeffBase[tc.txSzCtx][tc.ptype]
	brCdfs := &fe.cdf.CoeffBr[min(tc.txSzCtx, spec.TX_32X32)][tc.ptype]
	// lvRate is levelRate with the base row and br row resolved once.
	lvRate := func(baseRow, brRow *[5]uint16, level int) int {
		r := sym4Cost(baseRow, min(level, 3))
		if level > spec.NUM_BASE_LEVELS {
			r += brCost(brRow, level-spec.NUM_BASE_LEVELS-1)
			if level > spec.NUM_BASE_LEVELS+spec.COEFF_BASE_RANGE {
				r += (2*bits.Len(uint(level-spec.NUM_BASE_LEVELS-spec.COEFF_BASE_RANGE)) - 1) * costOne
			}
		}
		return r
	}
	lambda := fe.lambda
	distOf := func(a, lv, q int64) int64 {
		e := a - ((lv * q) >> sh)
		return (e * e) << distShift >> 6
	}
	nnz := 0
	for ci := eob - 1; ci >= 0; ci-- {
		pos := int(scan[ci])
		lv := int(levels[pos])
		if lv == 0 {
			rate += sym4Cost(&baseCdfs[tc.baseCtx(pos)], 0)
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
		if qm := fe.curQM; qm != nil {
			q = int64(qmStep(int(q), qm[pos]))
		}
		a := int64(coeffs[pos])
		if a < 0 {
			a = -a
		}
		best := lv
		signRate := costOne
		var chosen int
		if ci == eob-1 {
			r0 := tc.lastRate(ci, lv) + tc.brRate(pos, lv)
			bestJ := distOf(a, int64(lv), q) + lambda*int64(r0+signRate)
			chosen = r0
			if lv > 1 {
				r1 := tc.lastRate(ci, lv-1) + tc.brRate(pos, lv-1)
				if j := distOf(a, int64(lv-1), q) + lambda*int64(r1+signRate); j < bestJ {
					best, chosen = lv-1, r1
				}
			}
		} else {
			baseRow := &baseCdfs[tc.baseCtx(pos)]
			var brRow *[5]uint16
			if lv > spec.NUM_BASE_LEVELS {
				brRow = &brCdfs[tc.brCtx(pos)]
			}
			r0 := lvRate(baseRow, brRow, lv)
			r1 := lvRate(baseRow, brRow, lv-1)
			bestJ := distOf(a, int64(lv), q) + lambda*int64(r0+signRate)
			j := distOf(a, int64(lv-1), q) + lambda*int64(r1)
			if lv-1 > 0 {
				j += lambda * int64(signRate)
			}
			chosen = r0
			if j < bestJ {
				best, chosen = lv-1, r1
			}
		}
		rate += chosen
		if best > 0 {
			nnz++
			culLevel += best
		}
		if neg {
			levels[pos] = int32(-best)
		} else {
			levels[pos] = int32(best)
		}
		tc.set(pos, best)
	}
	if dc := levels[0]; dc != 0 {
		sign := b2i(dc < 0)
		rate += symCost(dcSignCdf, sign, 2) + (nnz-1)*costOne
		dcCategory = 2 - sign
	} else {
		rate += nnz * costOne
	}
	rate += eobRate(&fe.cdf, tc.ptype, tc.txSzCtx, txSz, tc.txClass, eob)
	return eob, rate, min(63, culLevel), dcCategory
}

// coeffRateHead returns the txb_skip (and, for luma, tx type) rate of a
// coded block plus the dc_sign cdf row for its context.
func coeffRateHead(cdf *CDFContext, cc *coefCtx, b *blockCtx, maxX4, maxY4, plane, x4, y4, txSz, txType int) (int, []uint16) {
	txSzCtx := (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1
	ctx := txbSkipCtx(cc, b, plane, x4, y4, txSz, maxX4, maxY4)
	skipCdf := cdf.TxbSkip[txSzCtx][ctx][:]
	cost := symCost(skipCdf, 0, len(skipCdf)-1)
	if plane == 0 {
		s := sink{counting: true}
		writeTxType(&s, cdf, b, txSz, txType)
		cost += s.cost
	}
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	ptype := b2i(plane > 0)
	return cost, cdf.DcSign[ptype][dcSignCtx(cc.aboveDc[plane], cc.leftDc[plane], x4, y4, w4, h4, maxX4, maxY4)][:]
}
