package encoder

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

// coefCtx holds the above/left coefficient contexts (per plane, 4x4 units).
type coefCtx struct {
	aboveLevel, aboveDc [3][]uint8
	leftLevel, leftDc   [3][]uint8
}

func (c *coefCtx) alloc(cols, rows int) {
	for p := 0; p < 3; p++ {
		c.aboveLevel[p] = make([]uint8, cols+32)
		c.aboveDc[p] = make([]uint8, cols+32)
		c.leftLevel[p] = make([]uint8, rows+32)
		c.leftDc[p] = make([]uint8, rows+32)
	}
}

func (c *coefCtx) clearAbove() {
	for p := 0; p < 3; p++ {
		clear(c.aboveLevel[p])
		clear(c.aboveDc[p])
	}
}

func (c *coefCtx) clearLeft() {
	for p := 0; p < 3; p++ {
		clear(c.leftLevel[p])
		clear(c.leftDc[p])
	}
}

var (
	intraSet1Sym [16]int8
	intraSet2Sym [16]int8
	interSet1Sym [16]int8
	interSet2Sym [16]int8
	interSet3Sym [16]int8
)

func init() {
	fill := func(dst *[16]int8, inv []uint8) {
		for i := range dst {
			dst[i] = -1
		}
		for s, t := range inv {
			dst[t] = int8(s)
		}
	}
	fill(&intraSet1Sym, spec.Tx_Type_Intra_Inv_Set1[:])
	fill(&intraSet2Sym, spec.Tx_Type_Intra_Inv_Set2[:])
	fill(&interSet1Sym, spec.Tx_Type_Inter_Inv_Set1[:])
	fill(&interSet2Sym, spec.Tx_Type_Inter_Inv_Set2[:])
	fill(&interSet3Sym, spec.Tx_Type_Inter_Inv_Set3[:])
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// getTxSet mirrors the decoder's get_tx_set.
func getTxSet(txSz int, isInter, reduced bool) int {
	sqr := int(spec.Tx_Size_Sqr[txSz])
	sqrUp := int(spec.Tx_Size_Sqr_Up[txSz])
	if sqrUp > spec.TX_32X32 {
		return spec.TX_SET_DCTONLY
	}
	if isInter {
		if reduced || sqrUp == spec.TX_32X32 {
			return spec.TX_SET_INTER_3
		} else if sqr == spec.TX_16X16 {
			return spec.TX_SET_INTER_2
		}
		return spec.TX_SET_INTER_1
	}
	if sqrUp == spec.TX_32X32 {
		return spec.TX_SET_DCTONLY
	} else if reduced || sqr == spec.TX_16X16 {
		return spec.TX_SET_INTRA_2
	}
	return spec.TX_SET_INTRA_1
}

func txTypeInSet(txSet, txType int, isInter bool) bool {
	if isInter {
		return spec.Tx_Type_In_Set_Inter[txSet][txType] != 0
	}
	return spec.Tx_Type_In_Set_Intra[txSet][txType] != 0
}

func getTxClass(txType int) int {
	switch txType {
	case spec.V_DCT, spec.V_ADST, spec.V_FLIPADST:
		return spec.TX_CLASS_VERT
	case spec.H_DCT, spec.H_ADST, spec.H_FLIPADST:
		return spec.TX_CLASS_HORIZ
	}
	return spec.TX_CLASS_2D
}

// txbInfo describes one coded transform block.
type txbInfo struct {
	plane   int
	x4, y4  int // position in 4x4 units of the plane
	txSz    int
	txType  int
	eob     int
	coefOff int // offset of signed levels (pos layout) in the coefficient pool
	coefLen int
}

// blockCtx carries the block level variables the coefficient coder needs.
type blockCtx struct {
	miSize          int
	planeSize       int // residual size of plane 0 (== miSize)
	planeSizeUV     int // residual size of chroma planes
	isInter         bool
	yMode           int
	useFilterIntra  bool
	filterIntraMode int
	qIdx            int
	reducedTxSet    bool
}

// writeCoeffs codes one transform block (spec coeffs()) and updates the
// contexts. levels holds signed quantized values at pos = row*tw + col.
// slowCoeffCost forces the generic (writing) path in counting mode; tests
// use it to check coeffCost against it.
var slowCoeffCost bool

func writeCoeffs(s *sink, cdf *CDFContext, cc *coefCtx, b *blockCtx, maxX4, maxY4 int,
	plane, x4, y4, txSz, txType, eob int, levels []int32, scratch *[1024]uint8) {
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	txSzCtx := (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1
	ptype := b2i(plane > 0)
	aLev := cc.aboveLevel[plane]
	aDc := cc.aboveDc[plane]
	lLev := cc.leftLevel[plane]
	lDc := cc.leftDc[plane]
	ctx := txbSkipCtx(cc, b, plane, x4, y4, txSz, maxX4, maxY4)
	s.symbol(b2i(eob == 0), cdf.TxbSkip[txSzCtx][ctx][:])

	culLevel := 0
	dcCategory := 0
	if eob > 0 {
		if plane == 0 {
			writeTxType(s, cdf, b, txSz, txType)
		}
		if s.counting && !slowCoeffCost {
			dcCdf := cdf.DcSign[ptype][dcSignCtx(aDc, lDc, x4, y4, w4, h4, maxX4, maxY4)][:]
			var c int
			c, culLevel, dcCategory = coeffCost(cdf, ptype, txSzCtx, txSz, txType, eob, levels, dcCdf)
			s.cost += c
			goto contexts
		}
		{
			scan := scanFor(txSz, txType)
			txClass := getTxClass(txType)
			eobMultisize := min(int(spec.Tx_Width_Log2[txSz]), 5) + min(int(spec.Tx_Height_Log2[txSz]), 5) - 4
			ectx := b2i(txClass != spec.TX_CLASS_2D)
			eobPt := 1
			if eob >= 2 {
				eobPt = bits.Len(uint(eob-1)) + 1
			}
			sym := eobPt - 1
			switch eobMultisize {
			case 0:
				s.symbol(sym, cdf.EobPt16[ptype][ectx][:])
			case 1:
				s.symbol(sym, cdf.EobPt32[ptype][ectx][:])
			case 2:
				s.symbol(sym, cdf.EobPt64[ptype][ectx][:])
			case 3:
				s.symbol(sym, cdf.EobPt128[ptype][ectx][:])
			case 4:
				s.symbol(sym, cdf.EobPt256[ptype][ectx][:])
			case 5:
				s.symbol(sym, cdf.EobPt512[ptype][:])
			default:
				s.symbol(sym, cdf.EobPt1024[ptype][:])
			}
			if eobPt >= 3 {
				rem := eob - ((1 << uint(eobPt-2)) + 1)
				shift := eobPt - 3
				s.symbol((rem>>uint(shift))&1, cdf.EobExtra[txSzCtx][ptype][eobPt-3][:])
				for i := shift - 1; i >= 0; i-- {
					s.literal((rem>>uint(i))&1, 1)
				}
			}

			adjTxSz := int(spec.Adjusted_Tx_Size[txSz])
			bwl := int(spec.Tx_Width_Log2[adjTxSz])
			width := 1 << uint(bwl)
			height := int(spec.Tx_Height[adjTxSz])
			quant := scratch[:width*height]
			clear(quant)
			brCtxSz := min(txSzCtx, spec.TX_32X32)
			for ci := eob - 1; ci >= 0; ci-- {
				pos := int(scan[ci])
				row := pos >> uint(bwl)
				col := pos - (row << uint(bwl))
				level := int(levels[pos])
				if level < 0 {
					level = -level
				}
				if ci == eob-1 {
					var cctx int
					switch {
					case ci == 0:
						cctx = 0
					case ci <= (height<<uint(bwl))/8:
						cctx = 1
					case ci <= (height<<uint(bwl))/4:
						cctx = 2
					default:
						cctx = 3
					}
					s.symbol(min(level, 3)-1, cdf.CoeffBaseEob[txSzCtx][ptype][cctx][:])
				} else {
					mag := 0
					for idx := 0; idx < spec.SIG_REF_DIFF_OFFSET_NUM; idx++ {
						rr := row + int(spec.Sig_Ref_Diff_Offset[txClass][idx][0])
						cc := col + int(spec.Sig_Ref_Diff_Offset[txClass][idx][1])
						if rr < height && cc < width {
							mag += min(int(quant[(rr<<uint(bwl))+cc]), 3)
						}
					}
					cctx := min((mag+1)>>1, 4)
					if txClass == spec.TX_CLASS_2D {
						if row == 0 && col == 0 {
							cctx = 0
						} else {
							cctx += int(spec.Coeff_Base_Ctx_Offset[txSz][min(row, 4)][min(col, 4)])
						}
					} else {
						idx := col
						if txClass == spec.TX_CLASS_VERT {
							idx = row
						}
						cctx += int(spec.Coeff_Base_Pos_Ctx_Offset[min(idx, 2)])
					}
					s.symbol(min(level, 3), cdf.CoeffBase[txSzCtx][ptype][cctx][:])
				}
				if level > spec.NUM_BASE_LEVELS {
					mag := 0
					for idx := 0; idx < 3; idx++ {
						rr := row + int(spec.Mag_Ref_Offset_With_Tx_Class[txClass][idx][0])
						cc := col + int(spec.Mag_Ref_Offset_With_Tx_Class[txClass][idx][1])
						if rr < height && cc < width {
							mag += min(int(quant[rr*width+cc]), spec.COEFF_BASE_RANGE+spec.NUM_BASE_LEVELS+1)
						}
					}
					mag = min((mag+1)>>1, 6)
					var bctx int
					switch {
					case pos == 0:
						bctx = mag
					case txClass == 0:
						if row < 2 && col < 2 {
							bctx = mag + 7
						} else {
							bctx = mag + 14
						}
					case txClass == 1:
						if col == 0 {
							bctx = mag + 7
						} else {
							bctx = mag + 14
						}
					default:
						if row == 0 {
							bctx = mag + 7
						} else {
							bctx = mag + 14
						}
					}
					cdfBr := cdf.CoeffBr[brCtxSz][ptype][bctx][:]
					rem := level - spec.NUM_BASE_LEVELS - 1
					for idx := 0; idx < spec.COEFF_BASE_RANGE/(spec.BR_CDF_SIZE-1); idx++ {
						br := min(rem, spec.BR_CDF_SIZE-1)
						s.symbol(br, cdfBr)
						rem -= br
						if br < spec.BR_CDF_SIZE-1 {
							break
						}
					}
				}
				quant[pos] = uint8(min(level, 15))
			}

			maxBr := spec.NUM_BASE_LEVELS + spec.COEFF_BASE_RANGE
			for ci := 0; ci < eob; ci++ {
				pos := int(scan[ci])
				v := int(levels[pos])
				if v == 0 {
					continue
				}
				sign := 0
				if v < 0 {
					sign = 1
					v = -v
				}
				if ci == 0 {
					s.symbol(sign, cdf.DcSign[ptype][dcSignCtx(aDc, lDc, x4, y4, w4, h4, maxX4, maxY4)][:])
				} else {
					s.literal(sign, 1)
				}
				if v > maxBr {
					x := v - maxBr
					n := bits.Len(uint(x))
					if s.counting {
						s.cost += (2*n - 1) * costOne
					} else {
						for i := 0; i < n-1; i++ {
							s.literal(0, 1)
						}
						s.literal(1, 1)
						for i := n - 2; i >= 0; i-- {
							s.literal((x>>uint(i))&1, 1)
						}
					}
				}
				if pos == 0 {
					dcCategory = 2 - sign
				}
				culLevel += v
			}
			culLevel = min(63, culLevel)
		}
	}
contexts:
	for i := 0; i < w4; i++ {
		aLev[x4+i] = uint8(culLevel)
		aDc[x4+i] = uint8(dcCategory)
	}
	for i := 0; i < h4; i++ {
		lLev[y4+i] = uint8(culLevel)
		lDc[y4+i] = uint8(dcCategory)
	}
}

func dcSignCtx(aDc, lDc []uint8, x4, y4, w4, h4, maxX4, maxY4 int) int {
	dcSign := 0
	for k := 0; k < w4; k++ {
		if x4+k < maxX4 {
			switch aDc[x4+k] {
			case 1:
				dcSign--
			case 2:
				dcSign++
			}
		}
	}
	for k := 0; k < h4; k++ {
		if y4+k < maxY4 {
			switch lDc[y4+k] {
			case 1:
				dcSign--
			case 2:
				dcSign++
			}
		}
	}
	switch {
	case dcSign < 0:
		return 1
	case dcSign > 0:
		return 2
	}
	return 0
}

func txbSkipCtx(cc *coefCtx, b *blockCtx, plane, x4, y4, txSz, maxX4, maxY4 int) int {
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	aLev := cc.aboveLevel[plane]
	aDc := cc.aboveDc[plane]
	lLev := cc.leftLevel[plane]
	lDc := cc.leftDc[plane]
	bsize := b.planeSize
	if plane > 0 {
		bsize = b.planeSizeUV
	}
	bw := 4 * int(spec.Num_4x4_Blocks_Wide[bsize])
	bh := 4 * int(spec.Num_4x4_Blocks_High[bsize])
	if plane == 0 {
		top, left := 0, 0
		for k := 0; k < w4; k++ {
			if x4+k < maxX4 {
				top = max(top, int(aLev[x4+k]))
			}
		}
		for k := 0; k < h4; k++ {
			if y4+k < maxY4 {
				left = max(left, int(lLev[y4+k]))
			}
		}
		top = min(top, 255)
		left = min(left, 255)
		switch {
		case bw == w && bh == h:
			return 0
		case top == 0 && left == 0:
			return 1
		case top == 0 || left == 0:
			return 2 + b2i(max(top, left) > 3)
		case max(top, left) <= 3:
			return 4
		case min(top, left) <= 3:
			return 5
		}
		return 6
	}
	above, left := 0, 0
	for i := 0; i < w4; i++ {
		if x4+i < maxX4 {
			above |= int(aLev[x4+i]) | int(aDc[x4+i])
		}
	}
	for i := 0; i < h4; i++ {
		if y4+i < maxY4 {
			left |= int(lLev[y4+i]) | int(lDc[y4+i])
		}
	}
	ctx := b2i(above != 0) + b2i(left != 0) + 7
	if bw*bh > w*h {
		ctx += 3
	}
	return ctx
}

// txTypeCoded reports whether a tx type symbol is coded for luma.
func txTypeCoded(b *blockCtx, txSz int) bool {
	return getTxSet(txSz, b.isInter, b.reducedTxSet) > 0 && b.qIdx > 0
}

func writeTxType(s *sink, cdf *CDFContext, b *blockCtx, txSz, txType int) {
	set := getTxSet(txSz, b.isInter, b.reducedTxSet)
	if set <= 0 || b.qIdx <= 0 {
		return
	}
	sqr := spec.Tx_Size_Sqr[txSz]
	if b.isInter {
		switch set {
		case spec.TX_SET_INTER_1:
			s.symbol(int(interSet1Sym[txType]), cdf.InterTxTypeSet1[sqr][:])
		case spec.TX_SET_INTER_2:
			s.symbol(int(interSet2Sym[txType]), cdf.InterTxTypeSet2[:])
		default:
			s.symbol(int(interSet3Sym[txType]), cdf.InterTxTypeSet3[sqr][:])
		}
		return
	}
	intraDir := b.yMode
	if b.useFilterIntra {
		intraDir = int(spec.Filter_Intra_Mode_To_Intra_Dir[b.filterIntraMode])
	}
	if set == spec.TX_SET_INTRA_1 {
		s.symbol(int(intraSet1Sym[txType]), cdf.IntraTxTypeSet1[sqr][intraDir][:])
	} else {
		s.symbol(int(intraSet2Sym[txType]), cdf.IntraTxTypeSet2[sqr][intraDir][:])
	}
}
