package decoder

import "github.com/taigrr/gav1n/internal/spec"

// reconstructor performs prediction and reconstruction into the current
// frame; it is implemented generically over the pixel type.
type reconstructor interface {
	clearBlockDecoded(t *tileState, r, c, sbSize4 int)
	computePrediction(t *tileState)
	// predictTx performs intra / palette / CfL prediction for an intra
	// transform block (first part of transform_block).
	predictTx(t *tileState, plane, startX, startY, txSz, x, y int)
	// reconstruct adds the inverse transform of t.dequant to the frame.
	reconstruct(t *tileState, plane, startX, startY, txSz, txType, eob int)
	// markDecoded updates BlockDecoded after a transform block.
	markDecoded(t *tileState, plane, sbRow4, sbCol4, stepX, stepY int)
}

func (t *tileState) getTxSize(plane, txSz int) int {
	if plane == 0 {
		return txSz
	}
	uvTx := int(spec.Max_Tx_Size_Rect[t.planeResidualSize(t.b.miSize, plane)])
	if spec.Tx_Width[uvTx] == 64 || spec.Tx_Height[uvTx] == 64 {
		if spec.Tx_Width[uvTx] == 16 {
			return spec.TX_16X32
		}
		if spec.Tx_Height[uvTx] == 16 {
			return spec.TX_32X16
		}
		return spec.TX_32X32
	}
	return uvTx
}

func (t *tileState) residual() {
	b := &t.b
	seq := t.seq
	sbMask := 15
	if seq.Use128x128 {
		sbMask = 31
	}
	widthChunks := max(1, blockWidth(b.miSize)>>6)
	heightChunks := max(1, blockHeight(b.miSize)>>6)
	miSizeChunk := b.miSize
	if widthChunks > 1 || heightChunks > 1 {
		miSizeChunk = spec.BLOCK_64X64
	}
	planes := 1
	if b.hasChroma {
		planes = 3
	}
	for chunkY := 0; chunkY < heightChunks; chunkY++ {
		for chunkX := 0; chunkX < widthChunks; chunkX++ {
			miRowChunk := b.miRow + (chunkY << 4)
			miColChunk := b.miCol + (chunkX << 4)
			_ = sbMask
			for plane := 0; plane < planes; plane++ {
				txSz := spec.TX_4X4
				if !b.lossless {
					txSz = t.getTxSize(plane, b.txSize)
				}
				stepX := int(spec.Tx_Width[txSz]) >> 2
				stepY := int(spec.Tx_Height[txSz]) >> 2
				planeSz := t.planeResidualSize(miSizeChunk, plane)
				num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
				num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
				subX, subY := 0, 0
				if plane > 0 {
					subX, subY = seq.SubsamplingX, seq.SubsamplingY
				}
				baseX := (miColChunk >> uint(subX)) * spec.MI_SIZE
				baseY := (miRowChunk >> uint(subY)) * spec.MI_SIZE
				if b.isInter && !b.lossless && plane == 0 {
					t.transformTree(baseX, baseY, num4x4W*4, num4x4H*4)
				} else {
					baseXBlock := (b.miCol >> uint(subX)) * spec.MI_SIZE
					baseYBlock := (b.miRow >> uint(subY)) * spec.MI_SIZE
					for y := 0; y < num4x4H; y += stepY {
						for x := 0; x < num4x4W; x += stepX {
							t.transformBlock(plane, baseXBlock, baseYBlock, txSz,
								x+((chunkX<<4)>>uint(subX)), y+((chunkY<<4)>>uint(subY)))
						}
					}
				}
			}
		}
	}
}

func (t *tileState) transformTree(startX, startY, w, h int) {
	fh := t.fh
	maxX := fh.MiCols * spec.MI_SIZE
	maxY := fh.MiRows * spec.MI_SIZE
	if startX >= maxX || startY >= maxY {
		return
	}
	row := startY >> spec.MI_SIZE_LOG2
	col := startX >> spec.MI_SIZE_LOG2
	lumaTxSz := int(t.fmi.InterTxSize[row*t.fmi.Stride+col])
	lumaW := int(spec.Tx_Width[lumaTxSz])
	lumaH := int(spec.Tx_Height[lumaTxSz])
	switch {
	case w <= lumaW && h <= lumaH:
		t.transformBlock(0, startX, startY, findTxSize(w, h), 0, 0)
	case w > h:
		t.transformTree(startX, startY, w/2, h)
		t.transformTree(startX+w/2, startY, w/2, h)
	case w < h:
		t.transformTree(startX, startY, w, h/2)
		t.transformTree(startX, startY+h/2, w, h/2)
	default:
		t.transformTree(startX, startY, w/2, h/2)
		t.transformTree(startX+w/2, startY, w/2, h/2)
		t.transformTree(startX, startY+h/2, w/2, h/2)
		t.transformTree(startX+w/2, startY+h/2, w/2, h/2)
	}
}

func (t *tileState) transformBlock(plane, baseX, baseY, txSz, x, y int) {
	b := &t.b
	fh := t.fh
	startX := baseX + 4*x
	startY := baseY + 4*y
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	sbMask := 15
	if t.seq.Use128x128 {
		sbMask = 31
	}
	subBlockMiRow := row & sbMask
	subBlockMiCol := col & sbMask
	stepX := int(spec.Tx_Width[txSz]) >> spec.MI_SIZE_LOG2
	stepY := int(spec.Tx_Height[txSz]) >> spec.MI_SIZE_LOG2
	maxX := (fh.MiCols * spec.MI_SIZE) >> uint(subX)
	maxY := (fh.MiRows * spec.MI_SIZE) >> uint(subY)
	if startX >= maxX || startY >= maxY {
		return
	}
	if t.rec != nil {
		eob, txType := 0, 0
		c0 := int32(len(t.rec.coefs))
		if !b.skip {
			eob, txType = t.coeffs(plane, startX, startY, txSz)
		}
		t.recordTx(plane, startX, startY, txSz, x, y, eob, txType, c0)
	} else {
		if !b.isInter {
			t.recon.predictTx(t, plane, startX, startY, txSz, x, y)
			if plane == 0 {
				b.maxLumaW = startX + stepX*4
				b.maxLumaH = startY + stepY*4
			}
		}
		if !b.skip {
			eob, txType := t.coeffs(plane, startX, startY, txSz)
			if eob > 0 {
				t.recon.reconstruct(t, plane, startX, startY, txSz, txType, eob)
			}
		}
	}
	lf := t.d.fs.lfTxSize[plane]
	lst := t.d.fs.lfStride[plane]
	r0 := row >> uint(subY)
	c0 := col >> uint(subX)
	for i := 0; i < stepY; i++ {
		if r0+i >= fh.MiRows {
			break
		}
		s := lf[(r0+i)*lst:]
		for j := 0; j < stepX && c0+j < lst; j++ {
			s[c0+j] = uint8(txSz)
		}
	}
	if t.rec == nil {
		t.recon.markDecoded(t, plane, subBlockMiRow>>uint(subY), subBlockMiCol>>uint(subX), stepX, stepY)
	}
}

func (t *tileState) getTxSet(txSz int) int {
	b := &t.b
	sqr := int(spec.Tx_Size_Sqr[txSz])
	sqrUp := int(spec.Tx_Size_Sqr_Up[txSz])
	if sqrUp > spec.TX_32X32 {
		return spec.TX_SET_DCTONLY
	}
	if b.isInter {
		if t.fh.ReducedTxSet || sqrUp == spec.TX_32X32 {
			return spec.TX_SET_INTER_3
		} else if sqr == spec.TX_16X16 {
			return spec.TX_SET_INTER_2
		}
		return spec.TX_SET_INTER_1
	}
	if sqrUp == spec.TX_32X32 {
		return spec.TX_SET_DCTONLY
	} else if t.fh.ReducedTxSet || sqr == spec.TX_16X16 {
		return spec.TX_SET_INTRA_2
	}
	return spec.TX_SET_INTRA_1
}

func (t *tileState) isTxTypeInSet(txSet, txType int) bool {
	if t.b.isInter {
		return spec.Tx_Type_In_Set_Inter[txSet][txType] != 0
	}
	return spec.Tx_Type_In_Set_Intra[txSet][txType] != 0
}

func (t *tileState) computeTxType(plane, txSz, blockX, blockY int) int {
	b := &t.b
	sqrUp := int(spec.Tx_Size_Sqr_Up[txSz])
	if b.lossless || sqrUp > spec.TX_32X32 {
		return spec.DCT_DCT
	}
	txSet := t.getTxSet(txSz)
	if plane == 0 {
		return int(t.d.fs.txTypes[blockY*t.fh.MiCols+blockX])
	}
	if b.isInter {
		x4 := max(b.miCol, blockX<<uint(t.seq.SubsamplingX))
		y4 := max(b.miRow, blockY<<uint(t.seq.SubsamplingY))
		txType := int(t.d.fs.txTypes[y4*t.fh.MiCols+x4])
		if !t.isTxTypeInSet(txSet, txType) {
			return spec.DCT_DCT
		}
		return txType
	}
	txType := int(spec.Mode_To_Txfm[b.uvMode])
	if !t.isTxTypeInSet(txSet, txType) {
		return spec.DCT_DCT
	}
	return txType
}

func (t *tileState) setTxTypes(x4, y4, txSz, txType int) {
	fh := t.fh
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	for j := 0; j < h4 && y4+j < fh.MiRows; j++ {
		s := t.d.fs.txTypes[(y4+j)*fh.MiCols:]
		for i := 0; i < w4 && x4+i < fh.MiCols; i++ {
			s[x4+i] = uint8(txType)
		}
	}
}

func (t *tileState) transformType(x4, y4, txSz int) {
	b := &t.b
	fh := t.fh
	set := t.getTxSet(txSz)
	txType := spec.DCT_DCT
	q := fh.BaseQIdx
	if fh.SegmentationEnabled {
		q = getQIndex(fh, true, b.segmentID, t.currentQIndex)
	}
	if set > 0 && q > 0 {
		sqr := spec.Tx_Size_Sqr[txSz]
		if b.isInter {
			switch set {
			case spec.TX_SET_INTER_1:
				txType = int(spec.Tx_Type_Inter_Inv_Set1[t.sym(t.cdf.InterTxTypeSet1[sqr][:])])
			case spec.TX_SET_INTER_2:
				txType = int(spec.Tx_Type_Inter_Inv_Set2[t.sym(t.cdf.InterTxTypeSet2[:])])
			default:
				txType = int(spec.Tx_Type_Inter_Inv_Set3[t.sym(t.cdf.InterTxTypeSet3[sqr][:])])
			}
		} else {
			intraDir := b.yMode
			if b.useFilterIntra {
				intraDir = int(spec.Filter_Intra_Mode_To_Intra_Dir[b.filterIntraMode])
			}
			if set == spec.TX_SET_INTRA_1 {
				txType = int(spec.Tx_Type_Intra_Inv_Set1[t.sym(t.cdf.IntraTxTypeSet1[sqr][intraDir][:])])
			} else {
				txType = int(spec.Tx_Type_Intra_Inv_Set2[t.sym(t.cdf.IntraTxTypeSet2[sqr][intraDir][:])])
			}
		}
	}
	t.setTxTypes(x4, y4, txSz, txType)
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

// scanFor returns the scan order for txSz/txType (get_scan).
func scanFor(txSz, txType int) []uint16 {
	switch {
	case txSz == spec.TX_16X64:
		return scanTables.def[spec.TX_16X32]
	case txSz == spec.TX_64X16:
		return scanTables.def[spec.TX_32X16]
	case spec.Tx_Size_Sqr_Up[txSz] == spec.TX_64X64:
		return scanTables.def[spec.TX_32X32]
	}
	if txType == spec.IDTX {
		return scanTables.def[txSz]
	}
	switch txType {
	case spec.V_DCT, spec.V_ADST, spec.V_FLIPADST:
		return scanTables.mrow[txSz]
	case spec.H_DCT, spec.H_ADST, spec.H_FLIPADST:
		return scanTables.mcol[txSz]
	}
	return scanTables.def[txSz]
}

var scanTables struct {
	def, mrow, mcol [spec.TX_SIZES_ALL][]uint16
}

func u8to16(s []uint8) []uint16 {
	o := make([]uint16, len(s))
	for i, v := range s {
		o[i] = uint16(v)
	}
	return o
}

func init() {
	d := &scanTables.def
	d[spec.TX_4X4] = u8to16(spec.Default_Scan_4x4[:])
	d[spec.TX_4X8] = u8to16(spec.Default_Scan_4x8[:])
	d[spec.TX_8X4] = u8to16(spec.Default_Scan_8x4[:])
	d[spec.TX_8X8] = u8to16(spec.Default_Scan_8x8[:])
	d[spec.TX_8X16] = u8to16(spec.Default_Scan_8x16[:])
	d[spec.TX_16X8] = u8to16(spec.Default_Scan_16x8[:])
	d[spec.TX_16X16] = u8to16(spec.Default_Scan_16x16[:])
	d[spec.TX_16X32] = spec.Default_Scan_16x32[:]
	d[spec.TX_32X16] = spec.Default_Scan_32x16[:]
	d[spec.TX_4X16] = u8to16(spec.Default_Scan_4x16[:])
	d[spec.TX_16X4] = u8to16(spec.Default_Scan_16x4[:])
	d[spec.TX_8X32] = u8to16(spec.Default_Scan_8x32[:])
	d[spec.TX_32X8] = u8to16(spec.Default_Scan_32x8[:])
	d[spec.TX_32X32] = spec.Default_Scan_32x32[:]
	m := &scanTables.mrow
	m[spec.TX_4X4] = u8to16(spec.Mrow_Scan_4x4[:])
	m[spec.TX_4X8] = u8to16(spec.Mrow_Scan_4x8[:])
	m[spec.TX_8X4] = u8to16(spec.Mrow_Scan_8x4[:])
	m[spec.TX_8X8] = u8to16(spec.Mrow_Scan_8x8[:])
	m[spec.TX_8X16] = u8to16(spec.Mrow_Scan_8x16[:])
	m[spec.TX_16X8] = u8to16(spec.Mrow_Scan_16x8[:])
	m[spec.TX_16X16] = u8to16(spec.Mrow_Scan_16x16[:])
	m[spec.TX_4X16] = u8to16(spec.Mrow_Scan_4x16[:])
	m[spec.TX_16X4] = u8to16(spec.Mrow_Scan_16x4[:])
	c := &scanTables.mcol
	c[spec.TX_4X4] = u8to16(spec.Mcol_Scan_4x4[:])
	c[spec.TX_4X8] = u8to16(spec.Mcol_Scan_4x8[:])
	c[spec.TX_8X4] = u8to16(spec.Mcol_Scan_8x4[:])
	c[spec.TX_8X8] = u8to16(spec.Mcol_Scan_8x8[:])
	c[spec.TX_8X16] = u8to16(spec.Mcol_Scan_8x16[:])
	c[spec.TX_16X8] = u8to16(spec.Mcol_Scan_16x8[:])
	c[spec.TX_16X16] = u8to16(spec.Mcol_Scan_16x16[:])
	c[spec.TX_4X16] = u8to16(spec.Mcol_Scan_4x16[:])
	c[spec.TX_16X4] = u8to16(spec.Mcol_Scan_16x4[:])
	buildScanCtx() // needs coefCtxTabs (coeffs.go init runs first)
}

// scanCtx[txSz][txClass][ci] packs, for scan position ci of the scan used
// with that class, the padded level-grid offset of the coefficient (low 16
// bits), its coeff_base context offset (bits 16-23) and its coeff_br
// context offset (bits 24-31).
var scanCtx [spec.TX_SIZES_ALL][3][]uint32

func buildScanCtx() {
	rep := [3]int{spec.DCT_DCT, spec.H_DCT, spec.V_DCT}
	for txSz := range spec.TX_SIZES_ALL {
		adj := int(spec.Adjusted_Tx_Size[txSz])
		bwl := uint(spec.Tx_Width_Log2[adj])
		w := 1 << bwl
		lst := w + 4
		for class := range 3 {
			if getTxClass(rep[class]) != class {
				panic("scanCtx: class mapping")
			}
			tab := &coefCtxTabs[txSz][class]
			if tab.base == nil {
				panic("scanCtx: coefCtxTabs not initialized")
			}
			scan := scanFor(txSz, rep[class])
			e := make([]uint32, len(scan))
			for ci, p := range scan {
				pos := int(p)
				off := (pos>>bwl)*lst + pos&(w-1)
				e[ci] = uint32(off) | uint32(tab.base[pos])<<16 | uint32(tab.br[pos])<<24
			}
			scanCtx[txSz][class] = e
		}
	}
}
