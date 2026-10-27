package encoder

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

// Fast rate estimation for coefficient coding (counting mode).
//
// coeffCost mirrors the coefficient part of writeCoeffs exactly but is
// specialised for rate counting:
//   - levels are kept in a zero-padded grid of bytes packing
//     min(level,3)<<6 | min(level,15), so a single neighbour sum yields both
//     the coeff_base and the coeff_br magnitudes without bounds checks;
//   - per-position context offsets come from precomputed tables;
//   - the last coefficient and DC are peeled out of the main loop;
//   - signs/Golomb are costed from the nonzero list gathered on the way.

type coefCtxTab struct {
	base []uint8 // coeff_base context offset per pos; 0xff = DC of a 2D class
	br   []uint8 // coeff_br context offset (0, 7 or 14) per pos
}

var coefCtxTabs [spec.TX_SIZES_ALL][3]coefCtxTab

func init() {
	for txSz := 0; txSz < spec.TX_SIZES_ALL; txSz++ {
		adj := int(spec.Adjusted_Tx_Size[txSz])
		bwl := int(spec.Tx_Width_Log2[adj])
		w := 1 << uint(bwl)
		h := int(spec.Tx_Height[adj])
		for class := 0; class < 3; class++ {
			base := make([]uint8, w*h)
			br := make([]uint8, w*h)
			for pos := range base {
				row, col := pos>>uint(bwl), pos&(w-1)
				if class == spec.TX_CLASS_2D {
					if pos == 0 {
						base[pos] = 0xff
					} else {
						base[pos] = spec.Coeff_Base_Ctx_Offset[txSz][min(row, 4)][min(col, 4)]
					}
				} else {
					idx := col
					if class == spec.TX_CLASS_VERT {
						idx = row
					}
					base[pos] = spec.Coeff_Base_Pos_Ctx_Offset[min(idx, 2)]
				}
				switch {
				case pos == 0:
				case class == spec.TX_CLASS_2D:
					if row < 2 && col < 2 {
						br[pos] = 7
					} else {
						br[pos] = 14
					}
				case class == spec.TX_CLASS_HORIZ:
					if col == 0 {
						br[pos] = 7
					} else {
						br[pos] = 14
					}
				default:
					if row == 0 {
						br[pos] = 7
					} else {
						br[pos] = 14
					}
				}
			}
			coefCtxTabs[txSz][class] = coefCtxTab{base, br}
		}
	}
}

// sym4Cost is symCost for 4-symbol cdfs (coeff_base / coeff_br rows).
func sym4Cost(cdf *[5]uint16, v int) int {
	hi := 32768
	if v > 0 {
		hi = int(cdf[v-1])
	}
	lo := 0
	if v < 3 {
		lo = int(cdf[v])
	}
	return costProb(hi - lo)
}

// brCost is the cost of coding remainder rem (level - 3) with coeff_br
// symbols from cdf.
func brCost(cdf *[5]uint16, rem int) int {
	c := 0
	for idx := 0; idx < spec.COEFF_BASE_RANGE/(spec.BR_CDF_SIZE-1); idx++ {
		br := min(rem, spec.BR_CDF_SIZE-1)
		c += sym4Cost(cdf, br)
		rem -= br
		if br < spec.BR_CDF_SIZE-1 {
			break
		}
	}
	return c
}

// coeffCost returns the rate of the levels (eob onwards, excluding the
// txb_skip and tx type symbols) plus the resulting culLevel and dcCategory.
// dcSignCdf is the dc_sign cdf row selected by the caller's context.
func coeffCost(cdf *CDFContext, ptype, txSzCtx, txSz, txType, eob int, levels []int32, dcSignCdf []uint16) (cost, culLevel, dcCategory int) {
	scan := scanFor(txSz, txType)
	txClass := getTxClass(txType)

	cost = eobRate(cdf, ptype, txSzCtx, txSz, txClass, eob)

	adjTxSz := int(spec.Adjusted_Tx_Size[txSz])
	bwl := uint(spec.Tx_Width_Log2[adjTxSz])
	width := 1 << bwl
	height := int(spec.Tx_Height[adjTxSz])
	const levPad = 4
	lst := width + levPad
	var grid [(32 + levPad) * (32 + levPad)]uint8
	g := grid[:(height+levPad)*lst]
	var o0, o1, o2, o3, o4 int
	switch txClass {
	case spec.TX_CLASS_2D:
		o0, o1, o2, o3, o4 = 1, lst, lst+1, 2, 2*lst
	case spec.TX_CLASS_HORIZ:
		o0, o1, o2, o3, o4 = 1, lst, 2, 3, 4
	default:
		o0, o1, o2, o3, o4 = 1, lst, 2*lst, 3*lst, 4*lst
	}
	tab := &coefCtxTabs[txSz][txClass]
	baseOff, brOff := tab.base, tab.br
	brCtxSz := min(txSzCtx, spec.TX_32X32)
	baseCdf := &cdf.CoeffBase[txSzCtx][ptype]
	brCdfs := &cdf.CoeffBr[brCtxSz][ptype]
	at := func(pos int) []uint8 {
		o := (pos>>bwl)*lst + pos&(width-1)
		return g[o : o+4*lst+5]
	}
	// Signs and Golomb remainders are accounted as nonzero levels are seen,
	// so no second pass over the scan is needed.
	maxBr := spec.NUM_BASE_LEVELS + spec.COEFF_BASE_RANGE
	nnz := 0
	put := func(lp []uint8, level int) {
		lp[0] = uint8(min(level, 3)<<6 | min(level, 15))
		nnz++
		culLevel += level
		if level > maxBr {
			cost += (2*bits.Len(uint(level-maxBr)) - 1) * costOne
		}
	}
	absLevel := func(pos int) int {
		v := int(levels[pos])
		if v < 0 {
			return -v
		}
		return v
	}

	// last coefficient
	{
		ci := eob - 1
		area := height << bwl
		cctx := 3
		switch {
		case ci == 0:
			cctx = 0
		case ci <= area/8:
			cctx = 1
		case ci <= area/4:
			cctx = 2
		}
		pos := int(scan[ci])
		level := absLevel(pos)
		cost += symCost(cdf.CoeffBaseEob[txSzCtx][ptype][cctx][:], min(level, 3)-1, 3)
		lp := at(pos)
		if level > spec.NUM_BASE_LEVELS {
			hi := int(lp[o0]+lp[o1]+lp[o2]) & 63
			cost += brCost(&brCdfs[min((hi+1)>>1, 6)+int(brOff[pos])], level-spec.NUM_BASE_LEVELS-1)
		}
		put(lp, level)
	}
	// AC coefficients
	for ci := eob - 2; ci > 0; ci-- {
		pos := int(scan[ci])
		level := absLevel(pos)
		lp := at(pos)
		hi := int(lp[o0]) + int(lp[o1]) + int(lp[o2])
		mag := hi + int(lp[o3]) + int(lp[o4])
		lo := 4
		if mag <= 512 {
			lo = (mag + 64) >> 7
		}
		cost += sym4Cost(&baseCdf[lo+int(baseOff[pos])], min(level, 3))
		if level == 0 {
			continue
		}
		if level > spec.NUM_BASE_LEVELS {
			cost += brCost(&brCdfs[min(((hi&63)+1)>>1, 6)+int(brOff[pos])], level-spec.NUM_BASE_LEVELS-1)
		}
		put(lp, level)
	}
	// DC
	if eob > 1 {
		level := absLevel(0)
		lp := g[:4*lst+5]
		hi := int(lp[o0]) + int(lp[o1]) + int(lp[o2])
		cctx := 0
		if baseOff[0] != 0xff {
			mag := hi + int(lp[o3]) + int(lp[o4])
			lo := 4
			if mag <= 512 {
				lo = (mag + 64) >> 7
			}
			cctx = lo + int(baseOff[0])
		}
		cost += sym4Cost(&baseCdf[cctx], min(level, 3))
		if level > spec.NUM_BASE_LEVELS {
			cost += brCost(&brCdfs[min(((hi&63)+1)>>1, 6)], level-spec.NUM_BASE_LEVELS-1)
		}
		if level != 0 {
			put(lp, level)
		}
	}

	// AC signs are equiprobable bits; DC uses dc_sign.
	if dc := levels[0]; dc != 0 {
		sign := b2i(dc < 0)
		cost += symCost(dcSignCdf, sign, 2) + (nnz-1)*costOne
		dcCategory = 2 - sign
	} else {
		cost += nnz * costOne
	}
	return cost, min(63, culLevel), dcCategory
}

// eobRate is the rate of the end-of-block position symbols.
func eobRate(cdf *CDFContext, ptype, txSzCtx, txSz, txClass, eob int) (cost int) {
	eobMultisize := min(int(spec.Tx_Width_Log2[txSz]), 5) + min(int(spec.Tx_Height_Log2[txSz]), 5) - 4
	ectx := b2i(txClass != spec.TX_CLASS_2D)
	eobPt := 1
	if eob >= 2 {
		eobPt = bits.Len(uint(eob-1)) + 1
	}
	sym := eobPt - 1
	switch eobMultisize {
	case 0:
		cost += symCost(cdf.EobPt16[ptype][ectx][:], sym, 5)
	case 1:
		cost += symCost(cdf.EobPt32[ptype][ectx][:], sym, 6)
	case 2:
		cost += symCost(cdf.EobPt64[ptype][ectx][:], sym, 7)
	case 3:
		cost += symCost(cdf.EobPt128[ptype][ectx][:], sym, 8)
	case 4:
		cost += symCost(cdf.EobPt256[ptype][ectx][:], sym, 9)
	case 5:
		cost += symCost(cdf.EobPt512[ptype][:], sym, 10)
	default:
		cost += symCost(cdf.EobPt1024[ptype][:], sym, 11)
	}
	if eobPt >= 3 {
		rem := eob - ((1 << uint(eobPt-2)) + 1)
		shift := eobPt - 3
		cost += symCost(cdf.EobExtra[txSzCtx][ptype][eobPt-3][:], (rem>>uint(shift))&1, 2)
		cost += shift * costOne
	}

	return cost
}
