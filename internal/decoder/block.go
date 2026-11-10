package decoder

import (
	"github.com/taigrr/gav1n/internal/spec"
)

func (t *tileState) partitionCdf(bsl, ctx int) []uint16 {
	switch bsl {
	case 1:
		return t.cdf.PartitionW8[ctx][:]
	case 2:
		return t.cdf.PartitionW16[ctx][:]
	case 3:
		return t.cdf.PartitionW32[ctx][:]
	case 4:
		return t.cdf.PartitionW64[ctx][:]
	}
	return t.cdf.PartitionW128[ctx][:]
}

// invProb returns spec-domain probability mass of symbol s from an
// inverted cdf row.
func invMass(cdf []uint16, s int) int {
	hi := 32768 - int(cdf[s])
	lo := 0
	if s > 0 {
		lo = 32768 - int(cdf[s-1])
	}
	return hi - lo
}

func (t *tileState) decodePartition(r, c, bSize int) error {
	fh := t.fh
	if r >= fh.MiRows || c >= fh.MiCols {
		return nil
	}
	availU := t.isInside(r-1, c)
	availL := t.isInside(r, c-1)
	num4x4 := int(spec.Num_4x4_Blocks_Wide[bSize])
	half := num4x4 >> 1
	quarter := half >> 1
	hasRows := (r + half) < fh.MiRows
	hasCols := (c + half) < fh.MiCols
	partition := spec.PARTITION_SPLIT
	if bSize < spec.BLOCK_8X8 {
		partition = spec.PARTITION_NONE
	} else {
		bsl := int(spec.Mi_Width_Log2[bSize])
		ctx := 0
		if availU && int(spec.Mi_Width_Log2[t.fmi.At(r-1, c).MiSize]) < bsl {
			ctx++
		}
		if availL && int(spec.Mi_Height_Log2[t.fmi.At(r, c-1).MiSize]) < bsl {
			ctx += 2
		}
		cdf := t.partitionCdf(bsl, ctx)
		switch {
		case hasRows && hasCols:
			partition = t.sym(cdf)
		case hasCols:
			psum := invMass(cdf, spec.PARTITION_VERT) + invMass(cdf, spec.PARTITION_SPLIT) +
				invMass(cdf, spec.PARTITION_HORZ_A) + invMass(cdf, spec.PARTITION_VERT_A) +
				invMass(cdf, spec.PARTITION_VERT_B)
			if bSize != spec.BLOCK_128X128 {
				psum += invMass(cdf, spec.PARTITION_VERT_4)
			}
			// spec cdf[0] = 32768 - psum; inverted: psum
			if t.sd.BoolInv(uint32(psum)) != 0 {
				partition = spec.PARTITION_SPLIT
			} else {
				partition = spec.PARTITION_HORZ
			}
		case hasRows:
			psum := invMass(cdf, spec.PARTITION_HORZ) + invMass(cdf, spec.PARTITION_SPLIT) +
				invMass(cdf, spec.PARTITION_HORZ_A) + invMass(cdf, spec.PARTITION_HORZ_B) +
				invMass(cdf, spec.PARTITION_VERT_A)
			if bSize != spec.BLOCK_128X128 {
				psum += invMass(cdf, spec.PARTITION_HORZ_4)
			}
			if t.sd.BoolInv(uint32(psum)) != 0 {
				partition = spec.PARTITION_SPLIT
			} else {
				partition = spec.PARTITION_VERT
			}
		}
	}
	subSize := int(spec.Partition_Subsize[partition][bSize])
	if subSize >= spec.BLOCK_INVALID ||
		int(spec.Subsampled_Size[subSize][t.seq.SubsamplingX][t.seq.SubsamplingY]) == spec.BLOCK_INVALID {
		return invalidf("partition %d of block size %d invalid with this subsampling", partition, bSize)
	}
	splitSize := int(spec.Partition_Subsize[spec.PARTITION_SPLIT][bSize])
	var err error
	db := func(rr, cc, bs int) {
		if err == nil {
			err = t.decodeBlock(rr, cc, bs)
		}
	}
	dp := func(rr, cc, bs int) {
		if err == nil {
			err = t.decodePartition(rr, cc, bs)
		}
	}
	switch partition {
	case spec.PARTITION_NONE:
		db(r, c, subSize)
	case spec.PARTITION_HORZ:
		db(r, c, subSize)
		if hasRows {
			db(r+half, c, subSize)
		}
	case spec.PARTITION_VERT:
		db(r, c, subSize)
		if hasCols {
			db(r, c+half, subSize)
		}
	case spec.PARTITION_SPLIT:
		dp(r, c, subSize)
		dp(r, c+half, subSize)
		dp(r+half, c, subSize)
		dp(r+half, c+half, subSize)
	case spec.PARTITION_HORZ_A:
		db(r, c, splitSize)
		db(r, c+half, splitSize)
		db(r+half, c, subSize)
	case spec.PARTITION_HORZ_B:
		db(r, c, subSize)
		db(r+half, c, splitSize)
		db(r+half, c+half, splitSize)
	case spec.PARTITION_VERT_A:
		db(r, c, splitSize)
		db(r+half, c, splitSize)
		db(r, c+half, subSize)
	case spec.PARTITION_VERT_B:
		db(r, c, subSize)
		db(r, c+half, splitSize)
		db(r+half, c+half, splitSize)
	case spec.PARTITION_HORZ_4:
		db(r, c, subSize)
		db(r+quarter, c, subSize)
		db(r+quarter*2, c, subSize)
		if r+quarter*3 < fh.MiRows {
			db(r+quarter*3, c, subSize)
		}
	default:
		db(r, c, subSize)
		db(r, c+quarter, subSize)
		db(r, c+quarter*2, subSize)
		if c+quarter*3 < fh.MiCols {
			db(r, c+quarter*3, subSize)
		}
	}
	return err
}

func (t *tileState) decodeBlock(r, c, subSize int) error {
	seq := t.seq
	b := &t.b
	*b = blockState{}
	b.miRow, b.miCol, b.miSize = r, c, subSize
	b.bw4 = int(spec.Num_4x4_Blocks_Wide[subSize])
	b.bh4 = int(spec.Num_4x4_Blocks_High[subSize])
	subX, subY := seq.SubsamplingX, seq.SubsamplingY
	switch {
	case b.bh4 == 1 && subY != 0 && (r&1) == 0:
		b.hasChroma = false
	case b.bw4 == 1 && subX != 0 && (c&1) == 0:
		b.hasChroma = false
	default:
		b.hasChroma = seq.NumPlanes > 1
	}
	b.availU = t.isInside(r-1, c)
	b.availL = t.isInside(r, c-1)
	b.availUChroma, b.availLChroma = b.availU, b.availL
	if b.hasChroma {
		if subY != 0 && b.bh4 == 1 {
			b.availUChroma = t.isInside(r-2, c)
		}
		if subX != 0 && b.bw4 == 1 {
			b.availLChroma = t.isInside(r, c-2)
		}
	} else {
		b.availUChroma, b.availLChroma = false, false
	}
	if t.fh.FrameIsIntra {
		t.intraFrameModeInfo()
		if b.useIntrabc && (!mvsValid(b) || !t.dvValid()) {
			return invalidf("intrabc dv %v invalid at mi (%d,%d)", b.mv[0], r, c)
		}
	} else {
		t.interFrameModeInfo()
		if b.isInter && !mvsValid(b) {
			return invalidf("motion vector %v out of range at mi (%d,%d)", b.mv, r, c)
		}
	}
	if t.badSegment {
		t.badSegment = false
		return invalidf("segment_id out of range at mi (%d,%d)", r, c)
	}
	t.paletteTokens()
	t.readBlockTxSize()
	if b.skip {
		t.resetBlockContext()
	}
	if traceBlock != nil {
		traceBlock(t)
	}
	t.storeModeInfo()
	if t.rec != nil {
		t.recordBlock()
	} else {
		t.recon.computePrediction(t)
	}
	t.residual()
	t.storeModeInfoPost()
	return nil
}

func (t *tileState) resetBlockContext() {
	b := &t.b
	planes := 1
	if b.hasChroma {
		planes = 3
	}
	for plane := 0; plane < planes; plane++ {
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
		}
		for i := b.miCol >> uint(subX); i < (b.miCol+b.bw4)>>uint(subX); i++ {
			t.aboveLevelCtx[plane][i] = 0
			t.aboveDcCtx[plane][i] = 0
		}
		for i := b.miRow >> uint(subY); i < (b.miRow+b.bh4)>>uint(subY); i++ {
			t.leftLevelCtx[plane][i] = 0
			t.leftDcCtx[plane][i] = 0
		}
	}
}

// storeModeInfo writes the mode info needed by prediction (first loop of
// decode_block).
func (t *tileState) storeModeInfo() {
	b := &t.b
	fh := t.fh
	f := t.fmi
	k := b.miRow*f.Stride + b.miCol
	rec := MIInfo{
		YMode:        uint8(b.yMode),
		RefFrame:     [2]int8{int8(b.refFrame[0]), int8(b.refFrame[1])},
		MiSize:       uint8(b.miSize),
		IsInter:      b.isInter,
		Skip:         b.skip,
		SkipMode:     b.skipMode,
		SegmentID:    uint8(b.segmentID),
		PaletteSize:  [2]uint8{uint8(b.paletteSizeY), uint8(b.paletteSizeUV)},
		MotionMode:   uint8(b.motionMode),
		IsInterIntra: b.isInter && b.refFrame[1] == spec.INTRA_FRAME,
		BlockRow:     int32(b.miRow),
		BlockCol:     int32(b.miCol),
		Gen:          f.Gen,
	}
	if b.refFrame[0] == spec.INTRA_FRAME && b.hasChroma {
		rec.UVMode = uint8(b.uvMode)
	}
	if b.isInter {
		if !b.useIntrabc {
			rec.CompGroupIdx = uint8(b.compGroupIdx)
			rec.CompoundIdx = uint8(b.compoundIdx)
		}
		rec.InterpFilter = [2]uint8{uint8(b.interpFilter[0]), uint8(b.interpFilter[1])}
		rec.Mv[0] = b.mv[0]
		if b.refFrame[1] > spec.INTRA_FRAME {
			rec.Mv[1] = b.mv[1]
		}
	}
	f.Blocks[k] = rec
	rows := min(b.bh4, fh.MiRows-b.miRow)
	cols := min(b.bw4, fh.MiCols-b.miCol)
	idx := int32(k)
	for y := 0; y < rows; y++ {
		row := f.Idx[k+y*f.Stride : k+y*f.Stride+cols]
		for x := range row {
			row[x] = idx
		}
	}
}

func (t *tileState) storeModeInfoPost() {
	b := &t.b
	fh := t.fh
	rows := min(b.bh4, fh.MiRows-b.miRow)
	cols := min(b.bw4, fh.MiCols-b.miCol)
	t.fmi.Blocks[b.miRow*t.fmi.Stride+b.miCol].TxSize = uint8(b.txSize)
	if fh.SegmentationEnabled || fh.DeltaLfPresent {
		var dlf [4]int8
		for i := 0; i < spec.FRAME_LF_COUNT; i++ {
			dlf[i] = int8(t.deltaLF[i])
		}
		for y := 0; y < rows; y++ {
			base := (b.miRow+y)*t.fmi.Stride + b.miCol
			if fh.SegmentationEnabled {
				seg := t.fmi.SegmentIDs[base : base+cols]
				for x := range seg {
					seg[x] = uint8(b.segmentID)
				}
			}
			if fh.DeltaLfPresent {
				dl := t.fmi.DeltaLF[base : base+cols]
				for x := range dl {
					dl[x] = dlf
				}
			}
		}
	}
	// palette colors for neighbour cache
	for x := 0; x < b.bw4 && b.miCol+x < len(t.abovePalette[0]); x++ {
		t.abovePalette[0][b.miCol+x] = b.paletteColorsY
		t.abovePalette[1][b.miCol+x] = b.paletteColorsU
	}
	for y := 0; y < b.bh4 && b.miRow+y < len(t.leftPalette[0]); y++ {
		t.leftPalette[0][b.miRow+y] = b.paletteColorsY
		t.leftPalette[1][b.miRow+y] = b.paletteColorsU
	}
}

func (t *tileState) segFeatureActive(feature int) bool {
	return t.fh.SegmentationEnabled && t.fh.FeatureEnabled[t.b.segmentID][feature]
}

func (t *tileState) intraFrameModeInfo() {
	b := &t.b
	fh := t.fh
	b.skip = false
	if fh.SegIDPreSkip {
		t.intraSegmentID()
	}
	b.skipMode = false
	t.readSkip()
	if !fh.SegIDPreSkip {
		t.intraSegmentID()
	}
	t.readCdef()
	t.readDeltaQIndex()
	t.readDeltaLF()
	t.readDeltas = false
	b.refFrame = [2]int{spec.INTRA_FRAME, spec.NONE}
	if fh.AllowIntrabc {
		b.useIntrabc = t.sym(t.cdf.Intrabc[:]) != 0
	}
	if b.useIntrabc {
		b.isInter = true
		b.yMode = spec.DC_PRED
		b.uvMode = spec.DC_PRED
		b.motionMode = spec.SIMPLE
		b.compoundType = spec.COMPOUND_AVERAGE
		b.interpFilter = [2]int{spec.BILINEAR, spec.BILINEAR}
		t.findMvStack(false)
		t.assignMv(false)
		return
	}
	b.isInter = false
	aboveMode, leftMode := spec.DC_PRED, spec.DC_PRED
	if b.availU {
		aboveMode = int(t.fmi.At(b.miRow-1, b.miCol).YMode)
	}
	if b.availL {
		leftMode = int(t.fmi.At(b.miRow, b.miCol-1).YMode)
	}
	actx := spec.Intra_Mode_Context[aboveMode]
	lctx := spec.Intra_Mode_Context[leftMode]
	b.yMode = t.sym(t.cdf.IntraFrameYMode[actx][lctx][:])
	t.intraAngleInfoY()
	if b.hasChroma {
		t.readUVMode()
	}
	b.paletteSizeY, b.paletteSizeUV = 0, 0
	if b.miSize >= spec.BLOCK_8X8 && blockWidth(b.miSize) <= 64 && blockHeight(b.miSize) <= 64 &&
		fh.AllowScreenContentTools != 0 {
		t.paletteModeInfo()
	}
	t.filterIntraModeInfo()
}

func (t *tileState) readUVMode() {
	b := &t.b
	cflAllowed := false
	if b.lossless && t.planeResidualSize(b.miSize, 1) == spec.BLOCK_4X4 {
		cflAllowed = true
	} else if !b.lossless && max(blockWidth(b.miSize), blockHeight(b.miSize)) <= 32 {
		cflAllowed = true
	}
	if cflAllowed {
		b.uvMode = t.sym(t.cdf.UVModeCflAllowed[b.yMode][:])
	} else {
		b.uvMode = t.sym(t.cdf.UVModeCflNotAllowed[b.yMode][:])
	}
	if b.uvMode == spec.UV_CFL_PRED {
		t.readCflAlphas()
	}
	t.intraAngleInfoUV()
}

func (t *tileState) planeResidualSize(subsize, plane int) int {
	subx, suby := 0, 0
	if plane > 0 {
		subx, suby = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	return int(spec.Subsampled_Size[subsize][subx][suby])
}

func isDirectionalMode(mode int) bool { return mode >= spec.V_PRED && mode <= spec.D67_PRED }

func (t *tileState) intraAngleInfoY() {
	b := &t.b
	b.angleDeltaY = 0
	if b.miSize >= spec.BLOCK_8X8 && isDirectionalMode(b.yMode) {
		b.angleDeltaY = t.sym(t.cdf.AngleDelta[b.yMode-spec.V_PRED][:]) - spec.MAX_ANGLE_DELTA
	}
}

func (t *tileState) intraAngleInfoUV() {
	b := &t.b
	b.angleDeltaUV = 0
	if b.miSize >= spec.BLOCK_8X8 && isDirectionalMode(b.uvMode) {
		b.angleDeltaUV = t.sym(t.cdf.AngleDelta[b.uvMode-spec.V_PRED][:]) - spec.MAX_ANGLE_DELTA
	}
}

func (t *tileState) readCflAlphas() {
	b := &t.b
	signs := t.sym(t.cdf.CflSign[:])
	signU := (signs + 1) / 3
	signV := (signs + 1) % 3
	b.cflAlphaU, b.cflAlphaV = 0, 0
	if signU != spec.CFL_SIGN_ZERO {
		ctx := (signU-1)*3 + signV
		b.cflAlphaU = 1 + t.sym(t.cdf.CflAlpha[ctx][:])
		if signU == spec.CFL_SIGN_NEG {
			b.cflAlphaU = -b.cflAlphaU
		}
	}
	if signV != spec.CFL_SIGN_ZERO {
		ctx := (signV-1)*3 + signU
		b.cflAlphaV = 1 + t.sym(t.cdf.CflAlpha[ctx][:])
		if signV == spec.CFL_SIGN_NEG {
			b.cflAlphaV = -b.cflAlphaV
		}
	}
}

func (t *tileState) intraSegmentID() {
	b := &t.b
	if t.fh.SegmentationEnabled {
		t.readSegmentID()
	} else {
		b.segmentID = 0
	}
	b.lossless = t.fh.LosslessArray[b.segmentID]
}

func (t *tileState) readSegmentID() {
	b := &t.b
	prevUL, prevU, prevL := -1, -1, -1
	segs := t.fmi.SegmentIDs
	st := t.fmi.Stride
	if b.availU && b.availL {
		prevUL = int(segs[(b.miRow-1)*st+b.miCol-1])
	}
	if b.availU {
		prevU = int(segs[(b.miRow-1)*st+b.miCol])
	}
	if b.availL {
		prevL = int(segs[b.miRow*st+b.miCol-1])
	}
	var pred int
	switch {
	case prevU == -1:
		if prevL != -1 {
			pred = prevL
		}
	case prevL == -1:
		pred = prevU
	default:
		if prevUL == prevU {
			pred = prevU
		} else {
			pred = prevL
		}
	}
	if b.skip {
		b.segmentID = pred
		return
	}
	ctx := 0
	switch {
	case prevUL < 0:
	case prevUL == prevU && prevUL == prevL:
		ctx = 2
	case prevUL == prevU || prevUL == prevL || prevU == prevL:
		ctx = 1
	}
	v := t.sym(t.cdf.SegmentID[ctx][:])
	b.segmentID = negDeinterleave(v, pred, t.fh.LastActiveSegID+1)
	if b.segmentID < 0 || b.segmentID > t.fh.LastActiveSegID {
		t.badSegment = true
	}
}

func negDeinterleave(diff, ref, mx int) int {
	if ref == 0 {
		return diff
	}
	if ref >= mx-1 {
		return mx - diff - 1
	}
	if 2*ref < mx {
		if diff <= 2*ref {
			if diff&1 != 0 {
				return ref + ((diff + 1) >> 1)
			}
			return ref - (diff >> 1)
		}
		return diff
	}
	if diff <= 2*(mx-ref-1) {
		if diff&1 != 0 {
			return ref + ((diff + 1) >> 1)
		}
		return ref - (diff >> 1)
	}
	return mx - (diff + 1)
}

func (t *tileState) readSkipMode() {
	b := &t.b
	if t.segFeatureActive(spec.SEG_LVL_SKIP) || t.segFeatureActive(spec.SEG_LVL_REF_FRAME) ||
		t.segFeatureActive(spec.SEG_LVL_GLOBALMV) || !t.fh.SkipModePresent ||
		blockWidth(b.miSize) < 8 || blockHeight(b.miSize) < 8 {
		b.skipMode = false
		return
	}
	ctx := 0
	if b.availU && t.fmi.At(b.miRow-1, b.miCol).SkipMode {
		ctx++
	}
	if b.availL && t.fmi.At(b.miRow, b.miCol-1).SkipMode {
		ctx++
	}
	b.skipMode = t.sym(t.cdf.SkipMode[ctx][:]) != 0
}

func (t *tileState) readSkip() {
	b := &t.b
	if t.fh.SegIDPreSkip && t.segFeatureActive(spec.SEG_LVL_SKIP) {
		b.skip = true
		return
	}
	ctx := 0
	if b.availU && t.fmi.At(b.miRow-1, b.miCol).Skip {
		ctx++
	}
	if b.availL && t.fmi.At(b.miRow, b.miCol-1).Skip {
		ctx++
	}
	b.skip = t.sym(t.cdf.Skip[ctx][:]) != 0
}

func (t *tileState) sbSize() int {
	if t.seq.Use128x128 {
		return spec.BLOCK_128X128
	}
	return spec.BLOCK_64X64
}

func (t *tileState) readDeltaQIndex() {
	b := &t.b
	if b.miSize == t.sbSize() && b.skip {
		return
	}
	if !t.readDeltas {
		return
	}
	abs := t.sym(t.cdf.DeltaQ[:])
	if abs == spec.DELTA_Q_SMALL {
		rem := t.lit(3) + 1
		abs = t.lit(rem) + (1 << uint(rem)) + 1
	}
	if abs != 0 {
		v := abs
		if t.lit(1) != 0 {
			v = -abs
		}
		t.currentQIndex = clip3(1, 255, t.currentQIndex+(v<<uint(t.fh.DeltaQRes)))
	}
}

func (t *tileState) readDeltaLF() {
	b := &t.b
	fh := t.fh
	if b.miSize == t.sbSize() && b.skip {
		return
	}
	if !t.readDeltas || !fh.DeltaLfPresent {
		return
	}
	count := 1
	if fh.DeltaLfMulti {
		if t.seq.NumPlanes > 1 {
			count = spec.FRAME_LF_COUNT
		} else {
			count = spec.FRAME_LF_COUNT - 2
		}
	}
	for i := 0; i < count; i++ {
		var cdf []uint16
		if fh.DeltaLfMulti {
			cdf = t.cdf.DeltaLFMulti[i][:]
		} else {
			cdf = t.cdf.DeltaLF[:]
		}
		abs := t.sym(cdf)
		if abs == spec.DELTA_LF_SMALL {
			n := t.lit(3) + 1
			abs = t.lit(n) + (1 << uint(n)) + 1
		}
		if abs != 0 {
			v := abs
			if t.lit(1) != 0 {
				v = -abs
			}
			t.deltaLF[i] = clip3(-spec.MAX_LOOP_FILTER, spec.MAX_LOOP_FILTER, t.deltaLF[i]+(v<<uint(fh.DeltaLfRes)))
		}
	}
}

func (t *tileState) filterIntraModeInfo() {
	b := &t.b
	b.useFilterIntra = false
	if t.seq.EnableFilterIntra && b.yMode == spec.DC_PRED && b.paletteSizeY == 0 &&
		max(blockWidth(b.miSize), blockHeight(b.miSize)) <= 32 {
		b.useFilterIntra = t.sym(t.cdf.FilterIntra[b.miSize][:]) != 0
		if b.useFilterIntra {
			b.filterIntraMode = t.sym(t.cdf.FilterIntraMode[:])
		}
	}
}

// --- TX size -----------------------------------------------------------

func (t *tileState) aboveTxWidth(row, col int) int {
	b := &t.b
	if row == b.miRow {
		if !b.availU {
			return 64
		}
		mi := t.fmi.At(row-1, col)
		if mi.Skip && mi.IsInter {
			return blockWidth(int(mi.MiSize))
		}
	}
	return int(spec.Tx_Width[t.fmi.InterTxSize[(row-1)*t.fmi.Stride+col]])
}

func (t *tileState) leftTxHeight(row, col int) int {
	b := &t.b
	if col == b.miCol {
		if !b.availL {
			return 64
		}
		mi := t.fmi.At(row, col-1)
		if mi.Skip && mi.IsInter {
			return blockHeight(int(mi.MiSize))
		}
	}
	return int(spec.Tx_Height[t.fmi.InterTxSize[row*t.fmi.Stride+col-1]])
}

func (t *tileState) readTxSize(allowSelect bool) {
	b := &t.b
	if b.lossless {
		b.txSize = spec.TX_4X4
		return
	}
	maxRect := int(spec.Max_Tx_Size_Rect[b.miSize])
	maxDepth := int(spec.Max_Tx_Depth[b.miSize])
	b.txSize = maxRect
	if b.miSize > spec.BLOCK_4X4 && allowSelect && t.fh.TxMode == spec.TX_MODE_SELECT {
		maxW := int(spec.Tx_Width[maxRect])
		maxH := int(spec.Tx_Height[maxRect])
		aboveW, leftH := 0, 0
		if b.availU {
			mi := t.fmi.At(b.miRow-1, b.miCol)
			if mi.IsInter {
				aboveW = blockWidth(int(mi.MiSize))
			} else {
				aboveW = t.aboveTxWidth(b.miRow, b.miCol)
			}
		}
		if b.availL {
			mi := t.fmi.At(b.miRow, b.miCol-1)
			if mi.IsInter {
				leftH = blockHeight(int(mi.MiSize))
			} else {
				leftH = t.leftTxHeight(b.miRow, b.miCol)
			}
		}
		ctx := 0
		if aboveW >= maxW {
			ctx++
		}
		if leftH >= maxH {
			ctx++
		}
		var depth int
		switch maxDepth {
		case 4:
			depth = t.sym(t.cdf.Tx64x64[ctx][:])
		case 3:
			depth = t.sym(t.cdf.Tx32x32[ctx][:])
		case 2:
			depth = t.sym(t.cdf.Tx16x16[ctx][:])
		default:
			depth = t.sym(t.cdf.Tx8x8[ctx][:])
		}
		for i := 0; i < depth; i++ {
			b.txSize = int(spec.Split_Tx_Size[b.txSize])
		}
	}
}

func (t *tileState) readBlockTxSize() {
	b := &t.b
	fh := t.fh
	st := t.fmi.Stride
	if fh.TxMode == spec.TX_MODE_SELECT && b.miSize > spec.BLOCK_4X4 && b.isInter && !b.skip && !b.lossless {
		maxTxSz := int(spec.Max_Tx_Size_Rect[b.miSize])
		txW4 := int(spec.Tx_Width[maxTxSz]) / spec.MI_SIZE
		txH4 := int(spec.Tx_Height[maxTxSz]) / spec.MI_SIZE
		for row := b.miRow; row < b.miRow+b.bh4; row += txH4 {
			for col := b.miCol; col < b.miCol+b.bw4; col += txW4 {
				t.readVarTxSize(row, col, maxTxSz, 0)
			}
		}
		return
	}
	t.readTxSize(!b.skip || !b.isInter)
	rows := min(b.bh4, fh.MiRows-b.miRow)
	cols := min(b.bw4, fh.MiCols-b.miCol)
	for y := 0; y < rows; y++ {
		s := t.fmi.InterTxSize[(b.miRow+y)*st+b.miCol:]
		for x := 0; x < cols; x++ {
			s[x] = uint8(b.txSize)
		}
	}
}

func (t *tileState) readVarTxSize(row, col, txSz, depth int) {
	b := &t.b
	fh := t.fh
	if row >= fh.MiRows || col >= fh.MiCols {
		return
	}
	split := false
	if txSz != spec.TX_4X4 && depth != spec.MAX_VARTX_DEPTH {
		above := 0
		if t.aboveTxWidth(row, col) < int(spec.Tx_Width[txSz]) {
			above = 1
		}
		left := 0
		if t.leftTxHeight(row, col) < int(spec.Tx_Height[txSz]) {
			left = 1
		}
		size := min(64, max(blockWidth(b.miSize), blockHeight(b.miSize)))
		maxTxSz := findTxSize(size, size)
		sqrUp := int(spec.Tx_Size_Sqr_Up[txSz])
		ctx := (spec.TX_SIZES-1-maxTxSz)*6 + above + left
		if sqrUp != maxTxSz {
			ctx += 3
		}
		split = t.sym(t.cdf.TxfmSplit[ctx][:]) != 0
	}
	w4 := int(spec.Tx_Width[txSz]) / spec.MI_SIZE
	h4 := int(spec.Tx_Height[txSz]) / spec.MI_SIZE
	if split {
		sub := int(spec.Split_Tx_Size[txSz])
		stepW := int(spec.Tx_Width[sub]) / spec.MI_SIZE
		stepH := int(spec.Tx_Height[sub]) / spec.MI_SIZE
		for i := 0; i < h4; i += stepH {
			for j := 0; j < w4; j += stepW {
				t.readVarTxSize(row+i, col+j, sub, depth+1)
			}
		}
		return
	}
	st := t.fmi.Stride
	for i := 0; i < h4 && row+i < fh.MiRows; i++ {
		s := t.fmi.InterTxSize[(row+i)*st:]
		for j := 0; j < w4 && col+j < fh.MiCols; j++ {
			s[col+j] = uint8(txSz)
		}
	}
	b.txSize = txSz
}

func findTxSize(w, h int) int {
	tx := 0
	for ; tx < spec.TX_SIZES_ALL; tx++ {
		if int(spec.Tx_Width[tx]) == w && int(spec.Tx_Height[tx]) == h {
			break
		}
	}
	return tx
}

var traceBlock func(t *tileState)

// dvValid checks the intra block copy displacement vector of the current
// block against the bitstream conformance requirements (libaom
// av1_is_dv_valid): whole pixels, inside the tile, and pointing into the
// already decoded area at least INTRABC_DELAY_SB64 superblocks back.
// Without it an invalid stream would read pixels that another tile worker
// is still writing.
func (t *tileState) dvValid() bool {
	b := &t.b
	dv := b.mv[0]
	if dv[0]&7 != 0 || dv[1]&7 != 0 {
		return false
	}
	const scale = 8 // SCALE_PX_TO_MV
	bw, bh := b.bw4*4, b.bh4*4
	srcTop := b.miRow*spec.MI_SIZE*scale + int(dv[0])
	srcLeft := b.miCol*spec.MI_SIZE*scale + int(dv[1])
	srcBottom := srcTop + bh*scale
	srcRight := srcLeft + bw*scale
	if srcTop < t.miRowStart*spec.MI_SIZE*scale || srcLeft < t.miColStart*spec.MI_SIZE*scale ||
		srcBottom > t.miRowEnd*spec.MI_SIZE*scale || srcRight > t.miColEnd*spec.MI_SIZE*scale {
		return false
	}
	if t.seq.NumPlanes > 1 && b.hasChroma {
		if bw < 8 && t.seq.SubsamplingX != 0 && srcLeft < (t.miColStart*spec.MI_SIZE+4)*scale {
			return false
		}
		if bh < 8 && t.seq.SubsamplingY != 0 && srcTop < (t.miRowStart*spec.MI_SIZE+4)*scale {
			return false
		}
	}
	sbMi := int(spec.Num_4x4_Blocks_Wide[t.sbSize()])
	sbPx := sbMi * spec.MI_SIZE
	activeSbRow := b.miRow / sbMi
	activeSb64Col := (b.miCol * spec.MI_SIZE) >> 6
	srcSbRow := ((srcBottom >> 3) - 1) / sbPx
	srcSb64Col := ((srcRight >> 3) - 1) >> 6
	totalSb64 := ((t.miColEnd - t.miColStart - 1) >> 4) + 1
	active := activeSbRow*totalSb64 + activeSb64Col
	src := srcSbRow*totalSb64 + srcSb64Col
	if src >= active-spec.INTRABC_DELAY_SB64 {
		return false
	}
	gradient := 1 + spec.INTRABC_DELAY_SB64
	if sbPx > 64 {
		gradient++
	}
	wf := gradient * (activeSbRow - srcSbRow)
	if srcSbRow > activeSbRow || srcSb64Col >= activeSb64Col-spec.INTRABC_DELAY_SB64+wf {
		return false
	}
	return true
}

// mvsValid is the range part of is_mv_valid (assign_mv semantics): every
// used motion vector component must be within (-(1<<14), 1<<14). libaom
// marks the frame corrupt otherwise.
func mvsValid(b *blockState) bool {
	n := 1
	if b.refFrame[1] > spec.INTRA_FRAME {
		n = 2
	}
	for i := 0; i < n; i++ {
		for _, v := range b.mv[i] {
			if v <= -(1<<14) || v >= 1<<14 {
				return false
			}
		}
	}
	return true
}
