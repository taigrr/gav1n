package encoder

import (
	"github.com/taigrr/gav1n/internal/spec"
)

// txbCoder bundles what the coefficient rate functions need. Decided levels
// live in a zero-padded grid of bytes packing min(level,3)<<6 | min(level,15)
// (see coeffCost), so context derivation is a few loads and a table lookup.
type txbCoder struct {
	cdf     *CDFContext
	txSz    int
	txSzCtx int
	ptype   int
	txClass int
	bwl     uint
	width   int
	height  int
	lst     int
	grid    []uint8
	o       [5]int // neighbour offsets (base uses all 5, br the first 3)
	baseOff []uint8
	brOff   []uint8
}

const levGridPad = 4

func newTxbCoder(cdf *CDFContext, txSz, txType, plane int, scratch *[(32 + levGridPad) * (32 + levGridPad)]uint8, clearGrid bool) txbCoder {
	adj := int(spec.Adjusted_Tx_Size[txSz])
	bwl := uint(spec.Tx_Width_Log2[adj])
	tc := txbCoder{
		cdf:     cdf,
		txSz:    txSz,
		txSzCtx: (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1,
		ptype:   b2i(plane > 0),
		txClass: getTxClass(txType),
		bwl:     bwl,
		width:   1 << bwl,
		height:  int(spec.Tx_Height[adj]),
	}
	tc.lst = tc.width + levGridPad
	tc.grid = scratch[:(tc.height+levGridPad)*tc.lst]
	if clearGrid {
		clear(tc.grid)
	}
	l := tc.lst
	switch tc.txClass {
	case spec.TX_CLASS_2D:
		tc.o = [5]int{1, l, l + 1, 2, 2 * l}
	case spec.TX_CLASS_HORIZ:
		tc.o = [5]int{1, l, 2, 3, 4}
	default:
		tc.o = [5]int{1, l, 2 * l, 3 * l, 4 * l}
	}
	tab := &coefCtxTabs[txSz][tc.txClass]
	tc.baseOff, tc.brOff = tab.base, tab.br
	return tc
}

func (tc *txbCoder) at(pos int) []uint8 {
	o := (pos>>tc.bwl)*tc.lst + pos&(tc.width-1)
	return tc.grid[o : o+4*tc.lst+5]
}

// set records the decided magnitude at pos.
func (tc *txbCoder) set(pos, level int) {
	tc.grid[(pos>>tc.bwl)*tc.lst+pos&(tc.width-1)] = uint8(min(level, 3)<<6 | min(level, 15))
}

func (tc *txbCoder) baseCtx(pos int) int {
	off := tc.baseOff[pos]
	if off == 0xff {
		return 0
	}
	lp := tc.at(pos)
	mag := int(lp[tc.o[0]]) + int(lp[tc.o[1]]) + int(lp[tc.o[2]]) + int(lp[tc.o[3]]) + int(lp[tc.o[4]])
	lo := 4
	if mag <= 512 {
		lo = (mag + 64) >> 7
	}
	return lo + int(off)
}

func (tc *txbCoder) brCtx(pos int) int {
	lp := tc.at(pos)
	hi := (int(lp[tc.o[0]]) + int(lp[tc.o[1]]) + int(lp[tc.o[2]])) & 63
	return min((hi+1)>>1, 6) + int(tc.brOff[pos])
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
	var grid [(32 + levGridPad) * (32 + levGridPad)]uint8
	tc := newTxbCoder(&fe.cdf, txSz, txType, plane, &grid, true)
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
		if qm := fe.curQM; qm != nil {
			q = int64(qmStep(int(q), qm[pos]))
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
		tc.set(pos, best)
	}
	for eob > 0 && levels[scan[eob-1]] == 0 {
		eob--
	}
	return eob
}
