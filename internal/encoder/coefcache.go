package encoder

import "github.com/taigrr/gav1n/internal/spec"

// coefCostTab caches the coefficient level rates of one (txSzCtx, ptype)
// pair for the current search CDFs: base[ctx][v] = sym4Cost(CoeffBase row,
// v) and br[ctx][rem] = brCost(CoeffBr row, rem) for rem <= COEFF_BASE_RANGE.
type coefCostTab struct {
	base [spec.SIG_COEF_CONTEXTS][4]int32
	br   [spec.LEVEL_CONTEXTS][spec.COEFF_BASE_RANGE + 1]int32
}

// coefCostCache holds lazily built coefCostTabs. fe.cdf only changes between
// superblocks (searchTile/searchRow reloads, writeSB adaptation); every such
// change must call invalidate.
type coefCostCache struct {
	valid uint16
	tab   [5][2]coefCostTab
}

func (c *coefCostCache) invalidate() { c.valid = 0 }

func (c *coefCostCache) get(cdf *CDFContext, txSzCtx, ptype int) *coefCostTab {
	t := &c.tab[txSzCtx][ptype]
	bit := uint16(1) << (txSzCtx*2 + ptype)
	if c.valid&bit != 0 {
		return t
	}
	c.valid |= bit
	base := &cdf.CoeffBase[txSzCtx][ptype]
	for i := range t.base {
		for v := range 4 {
			t.base[i][v] = int32(sym4Cost(&base[i], v))
		}
	}
	br := &cdf.CoeffBr[min(txSzCtx, spec.TX_32X32)][ptype]
	for i := range t.br {
		for rem := range t.br[i] {
			t.br[i][rem] = int32(brCost(&br[i], rem))
		}
	}
	return t
}
