package decoder

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/spec"
)

func (t *tileState) getDcQuant(plane int) int {
	b := &t.b
	fh := t.fh
	q := getQIndex(fh, false, b.segmentID, t.currentQIndex)
	switch plane {
	case 0:
		q += fh.DeltaQYDc
	case 1:
		q += fh.DeltaQUDc
	default:
		q += fh.DeltaQVDc
	}
	return int(spec.Dc_Qlookup[(t.seq.BitDepth-8)>>1][clip3(0, 255, q)])
}

func (t *tileState) getAcQuant(plane int) int {
	b := &t.b
	fh := t.fh
	q := getQIndex(fh, false, b.segmentID, t.currentQIndex)
	switch plane {
	case 1:
		q += fh.DeltaQUAc
	case 2:
		q += fh.DeltaQVAc
	}
	return int(spec.Ac_Qlookup[(t.seq.BitDepth-8)>>1][clip3(0, 255, q)])
}

// coeffs reads the coefficients of one transform block, writes the
// dequantized coefficients into t.dequant (row-major, stride min(32,w)) and
// returns eob and the plane transform type.
func (t *tileState) coeffs(plane, startX, startY, txSz int) (int, int) {
	b := &t.b
	fh := t.fh
	seq := t.seq
	c := t.cdf
	x4 := startX >> 2
	y4 := startY >> 2
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	txSzCtx := (int(spec.Tx_Size_Sqr[txSz]) + int(spec.Tx_Size_Sqr_Up[txSz]) + 1) >> 1
	ptype := b2i(plane > 0)

	maxX4, maxY4 := fh.MiCols, fh.MiRows
	if plane > 0 {
		maxX4 >>= uint(seq.SubsamplingX)
		maxY4 >>= uint(seq.SubsamplingY)
	}
	aLev := t.aboveLevelCtx[plane]
	aDc := t.aboveDcCtx[plane]
	lLev := t.leftLevelCtx[plane]
	lDc := t.leftDcCtx[plane]

	// all_zero context
	var ctx int
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	bsize := t.planeResidualSize(b.miSize, plane)
	bw := blockWidth(bsize)
	bh := blockHeight(bsize)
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
			ctx = 0
		case top == 0 && left == 0:
			ctx = 1
		case top == 0 || left == 0:
			ctx = 2 + b2i(max(top, left) > 3)
		case max(top, left) <= 3:
			ctx = 4
		case min(top, left) <= 3:
			ctx = 5
		default:
			ctx = 6
		}
	} else {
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
		ctx = b2i(above != 0) + b2i(left != 0) + 7
		if bw*bh > w*h {
			ctx += 3
		}
	}
	allZero := t.sym(c.TxbSkip[txSzCtx][ctx][:]) != 0

	eob := 0
	culLevel := 0
	dcCategory := 0
	planeTxType := spec.DCT_DCT
	if allZero {
		if plane == 0 {
			t.setTxTypes(x4, y4, txSz, spec.DCT_DCT)
		}
	} else {
		if plane == 0 {
			t.transformType(x4, y4, txSz)
		}
		planeTxType = t.computeTxType(plane, txSz, x4, y4)
		scan := scanFor(txSz, planeTxType)
		txClass := getTxClass(planeTxType)
		eobMultisize := min(int(spec.Tx_Width_Log2[txSz]), 5) + min(int(spec.Tx_Height_Log2[txSz]), 5) - 4
		ectx := b2i(txClass != spec.TX_CLASS_2D)
		var eobPt int
		switch eobMultisize {
		case 0:
			eobPt = t.sym(c.EobPt16[ptype][ectx][:]) + 1
		case 1:
			eobPt = t.sym(c.EobPt32[ptype][ectx][:]) + 1
		case 2:
			eobPt = t.sym(c.EobPt64[ptype][ectx][:]) + 1
		case 3:
			eobPt = t.sym(c.EobPt128[ptype][ectx][:]) + 1
		case 4:
			eobPt = t.sym(c.EobPt256[ptype][ectx][:]) + 1
		case 5:
			eobPt = t.sym(c.EobPt512[ptype][:]) + 1
		default:
			eobPt = t.sym(c.EobPt1024[ptype][:]) + 1
		}
		eob = eobPt
		if eobPt >= 2 {
			eob = (1 << uint(eobPt-2)) + 1
		}
		eobShift := max(-1, eobPt-3)
		if eobShift >= 0 {
			if t.sym(c.EobExtra[txSzCtx][ptype][eobPt-3][:]) != 0 {
				eob += 1 << uint(eobShift)
			}
			for i := 1; i < max(0, eobPt-2); i++ {
				eobShift = max(0, eobPt-2) - 1 - i
				if t.lit(1) != 0 {
					eob += 1 << uint(eobShift)
				}
			}
		}

		adjTxSz := int(spec.Adjusted_Tx_Size[txSz])
		bwl := int(spec.Tx_Width_Log2[adjTxSz])
		width := 1 << uint(bwl)
		height := int(spec.Tx_Height[adjTxSz])
		// Levels live in a zero-padded grid (stride width+levPad) so neighbour
		// lookups need no bounds checks. Each byte packs min(level,3)<<6 |
		// min(level,15): one sum over the neighbours then yields both the
		// coeff_base magnitude (high bits) and the coeff_br magnitude (low bits).
		const levPad = 4
		lst := width + levPad
		levels := t.levels[:(height+levPad)*lst]
		clear(levels)
		nz := &t.nzList
		nzLv := &t.nzLevel
		nnz := 0
		brCtxSz := min(txSzCtx, spec.TX_32X32)
		baseCdf := &c.CoeffBase[txSzCtx][ptype]
		brCdf := &c.CoeffBr[brCtxSz][ptype]
		tab := &coefCtxTabs[txSz][txClass]
		baseOff, brOff := tab.base, tab.br
		var o0, o1, o2, o3, o4 int
		switch txClass {
		case spec.TX_CLASS_2D:
			o0, o1, o2, o3, o4 = 1, lst, lst+1, 2, 2*lst
		case spec.TX_CLASS_HORIZ:
			o0, o1, o2, o3, o4 = 1, lst, 2, 3, 4
		default:
			o0, o1, o2, o3, o4 = 1, lst, 2*lst, 3*lst, 4*lst
		}
		// readBr adds coeff_br increments to level (> NUM_BASE_LEVELS).
		readBr := func(level, hiMag, brO int) int {
			cdf := &brCdf[min((hiMag+1)>>1, 6)+brO]
			for idx := 0; idx < spec.COEFF_BASE_RANGE/(spec.BR_CDF_SIZE-1); idx++ {
				br := t.sd.Symbol4(cdf)
				level += br
				if br < spec.BR_CDF_SIZE-1 {
					break
				}
			}
			return level
		}
		store := func(lp []uint8, level, ci int) {
			lp[0] = uint8(min(level, 3)<<6 | min(level, 15))
			nz[nnz] = uint16(ci)
			nzLv[nnz] = uint8(level)
			nnz++
		}
		levelAt := func(pos int) []uint8 {
			row := pos >> uint(bwl)
			col := pos & (width - 1)
			o := row*lst + col
			return levels[o : o+4*lst+5]
		}

		// Last coefficient (coeff_base_eob), peeled out of the loop.
		{
			ci := eob - 1
			area := height << uint(bwl)
			cctx := 3
			switch {
			case ci == 0:
				cctx = 0
			case ci <= area/8:
				cctx = 1
			case ci <= area/4:
				cctx = 2
			}
			level := t.sd.Symbol(c.CoeffBaseEob[txSzCtx][ptype][cctx][:], 3) + 1
			pos := int(scan[ci])
			lp := levelAt(pos)
			if level > spec.NUM_BASE_LEVELS {
				level = readBr(level, int(lp[o0]+lp[o1]+lp[o2])&63, int(brOff[pos]))
			}
			store(lp, level, ci)
		}
		// AC coefficients: no eob/DC special cases inside the loop.
		// The arithmetic decoder window is kept in locals across the loop
		// (coeff_base decoding hand-inlined); it is written back before any
		// call that decodes through t.sd.
		dif, rng, cnt := t.sd.State()
		adapt := t.sd.AllowCDFUpdate
		sctx := scanCtx[txSz][txClass][:eob]
		gridSpan := 4*lst + 5
		for ci := eob - 2; ci > 0; ci-- {
			e := sctx[ci]
			go0 := int(e & 0xffff)
			lp := levels[go0 : go0+gridSpan]
			hi := int(lp[o0]) + int(lp[o1]) + int(lp[o2])
			mag := hi + int(lp[o3]) + int(lp[o4])
			lo := 4
			if mag <= 512 {
				lo = (mag + 64) >> 7
			}
			cdf := &baseCdf[lo+int((e>>16)&0xff)]
			// --- 4-symbol decode (see entropy.Decoder.Symbol4) ---
			c := uint32(dif >> 48)
			r := rng >> 8
			u := rng
			var v uint32
			level := 3
			v0 := (r*uint32(cdf[0]>>6))>>1 + 12
			if c >= v0 {
				level, v = 0, v0
			} else {
				v1 := (r*uint32(cdf[1]>>6))>>1 + 8
				if c >= v1 {
					level, u, v = 1, v0, v1
				} else {
					v2 := (r*uint32(cdf[2]>>6))>>1 + 4
					if c >= v2 {
						level, u, v = 2, v1, v2
					} else {
						u, v = v2, 0
					}
				}
			}
			rn := u - v
			sh := uint(bits.LeadingZeros32(rn)-16) & 15
			dif = (dif - uint64(v)<<48) << sh
			rng = rn << sh
			old := cnt
			cnt -= int(sh)
			if uint(old) < sh {
				dif, cnt = t.sd.Refill(dif, cnt)
			}
			if adapt {
				count := uint32(cdf[4])
				rate := (5 + (count >> 4)) & 15
				a0, a1, a2 := cdf[0], cdf[1], cdf[2]
				n0, n1, n2 := a0-(a0>>rate), a1-(a1>>rate), a2-(a2>>rate)
				if level > 0 {
					n0 = a0 + ((32768 - a0) >> rate)
				}
				if level > 1 {
					n1 = a1 + ((32768 - a1) >> rate)
				}
				if level > 2 {
					n2 = a2 + ((32768 - a2) >> rate)
				}
				cdf[0], cdf[1], cdf[2] = n0, n1, n2
				if count < 32 {
					cdf[4] = uint16(count + 1)
				}
			}
			// --- end decode ---
			if level == 0 {
				continue
			}
			if level > spec.NUM_BASE_LEVELS {
				t.sd.SetState(dif, rng, cnt)
				level = readBr(level, hi&63, int(e>>24))
				dif, rng, cnt = t.sd.State()
			}
			store(lp, level, ci)
		}
		t.sd.SetState(dif, rng, cnt)
		// DC (scan position 0 is always pos 0).
		if eob > 1 {
			lp := levels[:4*lst+5]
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
			level := t.sd.Symbol4(&baseCdf[cctx])
			if level > spec.NUM_BASE_LEVELS {
				level = readBr(level, hi&63, int(brOff[0]))
			}
			if level != 0 {
				store(lp, level, 0)
			}
		}

		// signs, golomb, dequant
		// dqShift: the spec's division by dqDenom (1, 2 or 4) of a
		// non-negative value.
		dqShift := uint(0)
		switch txSz {
		case spec.TX_32X32, spec.TX_16X32, spec.TX_32X16, spec.TX_16X64, spec.TX_64X16:
			dqShift = 1
		case spec.TX_64X64, spec.TX_32X64, spec.TX_64X32:
			dqShift = 2
		}

		dcQ := t.getDcQuant(plane)
		acQ := t.getAcQuant(plane)
		useQm := false
		var qm []uint8
		if fh.UsingQmatrix && planeTxType < spec.IDTX {
			lvl := fh.SegQMLevel[plane][b.segmentID]
			if lvl < 15 {
				useQm = true
				qm = spec.Quantizer_Matrix[lvl][b2i(plane > 0)][spec.Qm_Offset[txSz]:]
			}
		}
		maxV := (1 << uint(7+seq.BitDepth)) - 1
		minV := -(1 << uint(7+seq.BitDepth))
		for k := nnz - 1; k >= 0; k-- {
			ci := int(nz[k])
			pos := int(scan[ci])
			lv := int(nzLv[k])
			var sign int
			if ci == 0 {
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
				sctx := 0
				if dcSign < 0 {
					sctx = 1
				} else if dcSign > 0 {
					sctx = 2
				}
				sign = t.sym(c.DcSign[ptype][sctx][:])
			} else {
				// BoolEqui inlined on a local copy of the decoder window.
				dif, rng, cnt := t.sd.State()
				v := ((rng >> 8) << 7) + 4
				vw := uint64(v) << 48
				sign = 1
				if dif >= vw {
					sign = 0
					dif -= vw
					v = rng - v
				}
				sh := uint(bits.LeadingZeros32(v)-16) & 15
				old := cnt
				cnt -= int(sh)
				dif <<= sh
				if uint(old) < sh {
					dif, cnt = t.sd.Refill(dif, cnt)
				}
				t.sd.SetState(dif, v<<sh, cnt)
			}
			if lv > spec.NUM_BASE_LEVELS+spec.COEFF_BASE_RANGE {
				length := 0
				for {
					length++
					if t.sd.BoolEqui() != 0 {
						break
					}
					if length > 32 {
						break
					}
				}
				x := 1
				for i := length - 2; i >= 0; i-- {
					x = (x << 1) | t.sd.BoolEqui()
				}
				lv = x + spec.COEFF_BASE_RANGE + spec.NUM_BASE_LEVELS
			}
			if pos == 0 {
				if sign != 0 {
					dcCategory = 1
				} else {
					dcCategory = 2
				}
			}
			lv &= 0xFFFFF
			culLevel += lv
			// dequantize (spec 7.12.3 step 1); pos == i*tw + j
			q := acQ
			if pos == 0 {
				q = dcQ
			}
			if useQm {
				q = round2(q*int(qm[pos]), 5)
			}
			dq := (int64(lv) * int64(q) & 0xFFFFFF) >> dqShift
			if sign != 0 {
				dq = -dq
			}
			if rec := t.rec; rec != nil {
				rec.coefs = append(rec.coefs, coefEntry{pos: uint16(pos), v: int32(clip3(minV, maxV, int(dq)))})
			} else {
				t.dequant[pos] = int32(clip3(minV, maxV, int(dq)))
			}
		}
		culLevel = min(63, culLevel)
		// clear quant scratch for the positions used

	}
	for i := 0; i < w4; i++ {
		aLev[x4+i] = uint8(culLevel)
		aDc[x4+i] = uint8(dcCategory)
	}
	for i := 0; i < h4; i++ {
		lLev[y4+i] = uint8(culLevel)
		lDc[y4+i] = uint8(dcCategory)
	}
	return eob, planeTxType
}

type coefCtxTab struct {
	base []uint8 // Coeff_Base_Ctx_Offset / Coeff_Base_Pos_Ctx_Offset per pos; 0xff = DC of 2D class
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
			for pos := 0; pos < w*h; pos++ {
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
				var o uint8
				switch {
				case pos == 0:
					o = 0
				case class == 0:
					if row < 2 && col < 2 {
						o = 7
					} else {
						o = 14
					}
				case class == 1:
					if col == 0 {
						o = 7
					} else {
						o = 14
					}
				default:
					if row == 0 {
						o = 7
					} else {
						o = 14
					}
				}
				br[pos] = o
			}
			coefCtxTabs[txSz][class] = coefCtxTab{base, br}
		}
	}
}
