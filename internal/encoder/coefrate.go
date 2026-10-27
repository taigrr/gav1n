package encoder

import "github.com/taigrr/gav1n/internal/spec"

// coeffRate returns the rate writeCoeffs would count for one transform
// block, with the culLevel and dcCategory it would store in the contexts,
// without touching the contexts (so candidates need no save/restore).
func coeffRate(cdf *CDFContext, cc *coefCtx, b *blockCtx, maxX4, maxY4 int,
	plane, x4, y4, txSz, txType, eob int, levels []int32) (cost, culLevel, dcCategory int) {
	txSzCtx := (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1
	ctx := txbSkipCtx(cc, b, plane, x4, y4, txSz, maxX4, maxY4)
	skipCdf := cdf.TxbSkip[txSzCtx][ctx][:]
	cost = symCost(skipCdf, b2i(eob == 0), len(skipCdf)-1)
	if eob == 0 {
		return cost, 0, 0
	}
	if plane == 0 {
		s := sink{counting: true}
		writeTxType(&s, cdf, b, txSz, txType)
		cost += s.cost
	}
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	ptype := b2i(plane > 0)
	dcCdf := cdf.DcSign[ptype][dcSignCtx(cc.aboveDc[plane], cc.leftDc[plane], x4, y4, w4, h4, maxX4, maxY4)][:]
	c, culLevel, dcCategory := coeffCost(cdf, ptype, txSzCtx, txSz, txType, eob, levels, dcCdf)
	return cost + c, culLevel, dcCategory
}

// setCoefCtx stores the coefficient contexts of a coded transform block
// (the tail of writeCoeffs).
func setCoefCtx(cc *coefCtx, plane, x4, y4, txSz, culLevel, dcCategory int) {
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	a, ad := cc.aboveLevel[plane][x4:x4+w4], cc.aboveDc[plane][x4:x4+w4]
	for i := range a {
		a[i], ad[i] = uint8(culLevel), uint8(dcCategory)
	}
	l, ld := cc.leftLevel[plane][y4:y4+h4], cc.leftDc[plane][y4:y4+h4]
	for i := range l {
		l[i], ld[i] = uint8(culLevel), uint8(dcCategory)
	}
}
