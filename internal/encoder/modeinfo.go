package encoder

import "github.com/taigrr/gav1n/internal/spec"

// miInfo is the per-4x4 mode info the encoder keeps (subset of the
// decoder's MIInfo).
type miInfo struct {
	mv           [2]mv
	refFrame     [2]int8 // refFrame[0] == refNone: not yet coded this frame
	miSize       uint8
	yMode        uint8 // intra mode, or inter mode (NEARESTMV...) for inter blocks
	uvMode       uint8
	txSize       uint8 // InterTxSizes[][] value at this 4x4
	interp       [2]uint8
	motionMode   uint8
	compGroupIdx uint8
	compoundIdx  uint8
	skip         bool
	isInter      bool
	skipMode     bool
	isInterIntra bool
	segID        uint8
	pal          *paletteData // nil: no palette
	cmp          compInfo
}

// mv is a motion vector in 1/8 pel units: [0] = row, [1] = col.
type mv [2]int32

// refNone is the spec NONE reference frame value.
const refNone = -1

// blockInfo is the coded decision for one block.
type blockInfo struct {
	miRow, miCol, miSize int
	skip                 bool
	yMode, uvMode        int
	angleY, angleUV      int
	cflU, cflV           int
	useFilterIntra       bool
	filterIntraMode      int
	txSize               int
	txDepth              int
	txbStart, txbEnd     int
	cdefIdx              int // cdef index to signal (if this block signals it)

	// inter
	isInter      bool
	refFrame     [2]int
	mv           [2]mv
	refMvIdx     int
	interp       [2]int
	motionMode   int
	motionSym    int // motion mode symbol coded (motionSym*)
	compoundType int
	compoundIdx  int
	compGroupIdx int
	txSplit      int // uniform var-tx split depth for inter blocks
	skipMode     bool
	stack        *mvStack // MV prediction state seen by the decoder for this block
	pal          *paletteData
	cmp          compInfo // compound / inter-intra (compound.go)
	useIntrabc   bool
	dvPred       mv // intrabc DV predictor (PredMv[0])
}

func blockWidth(bs int) int  { return 4 * int(spec.Num_4x4_Blocks_Wide[bs]) }
func blockHeight(bs int) int { return 4 * int(spec.Num_4x4_Blocks_High[bs]) }

func isDirectional(mode int) bool { return mode >= spec.V_PRED && mode <= spec.D67_PRED }

func cflAllowed(miSize int, lossless bool, subX, subY int) bool {
	if lossless {
		return spec.Subsampled_Size[miSize][subX][subY] == spec.BLOCK_4X4
	}
	return max(blockWidth(miSize), blockHeight(miSize)) <= 32
}

// partitionCdf returns the partition cdf row.
func partitionCdf(c *CDFContext, bsl, ctx int) []uint16 {
	switch bsl {
	case 1:
		return c.PartitionW8[ctx][:]
	case 2:
		return c.PartitionW16[ctx][:]
	case 3:
		return c.PartitionW32[ctx][:]
	case 4:
		return c.PartitionW64[ctx][:]
	}
	return c.PartitionW128[ctx][:]
}

func invMass(cdf []uint16, s int) int {
	hi := 32768 - int(cdf[s])
	lo := 0
	if s > 0 {
		lo = 32768 - int(cdf[s-1])
	}
	return hi - lo
}

// writePartition codes the partition symbol for a node (or the implicit
// split/horz/vert bool at frame edges).
func writePartition(s *sink, c *CDFContext, bSize, ctx int, hasRows, hasCols bool, partition int) {
	if bSize < spec.BLOCK_8X8 {
		return
	}
	bsl := int(spec.Mi_Width_Log2[bSize])
	cdf := partitionCdf(c, bsl, ctx)
	switch {
	case hasRows && hasCols:
		s.symbol(partition, cdf)
	case hasCols:
		psum := invMass(cdf, spec.PARTITION_VERT) + invMass(cdf, spec.PARTITION_SPLIT) +
			invMass(cdf, spec.PARTITION_HORZ_A) + invMass(cdf, spec.PARTITION_VERT_A) +
			invMass(cdf, spec.PARTITION_VERT_B)
		if bSize != spec.BLOCK_128X128 {
			psum += invMass(cdf, spec.PARTITION_VERT_4)
		}
		s.boolInv(b2i(partition == spec.PARTITION_SPLIT), uint32(psum))
	case hasRows:
		psum := invMass(cdf, spec.PARTITION_HORZ) + invMass(cdf, spec.PARTITION_SPLIT) +
			invMass(cdf, spec.PARTITION_HORZ_A) + invMass(cdf, spec.PARTITION_HORZ_B) +
			invMass(cdf, spec.PARTITION_VERT_A)
		if bSize != spec.BLOCK_128X128 {
			psum += invMass(cdf, spec.PARTITION_HORZ_4)
		}
		s.boolInv(b2i(partition == spec.PARTITION_SPLIT), uint32(psum))
	}
}

// modeGrid gives neighbour access to the mode info grid.
type modeGrid struct {
	mi                 []miInfo
	stride             int
	miRows, miCols     int
	tileRow0, tileRow1 int
	tileCol0, tileCol1 int
}

func (g *modeGrid) at(r, c int) *miInfo { return &g.mi[r*g.stride+c] }

func (g *modeGrid) inside(r, c int) bool {
	return c >= g.tileCol0 && c < g.tileCol1 && r >= g.tileRow0 && r < g.tileRow1
}

func (g *modeGrid) partitionCtx(r, c, bSize int) int {
	bsl := int(spec.Mi_Width_Log2[bSize])
	ctx := 0
	if g.inside(r-1, c) && int(spec.Mi_Width_Log2[g.at(r-1, c).miSize]) < bsl {
		ctx++
	}
	if g.inside(r, c-1) && int(spec.Mi_Height_Log2[g.at(r, c-1).miSize]) < bsl {
		ctx += 2
	}
	return ctx
}

func (g *modeGrid) skipCtx(r, c int) int {
	ctx := 0
	if g.inside(r-1, c) && g.at(r-1, c).skip {
		ctx++
	}
	if g.inside(r, c-1) && g.at(r, c-1).skip {
		ctx++
	}
	return ctx
}

func (g *modeGrid) yModeCtx(r, c int) (int, int) {
	above, left := spec.DC_PRED, spec.DC_PRED
	if g.inside(r-1, c) {
		above = int(g.at(r-1, c).yMode)
	}
	if g.inside(r, c-1) {
		left = int(g.at(r, c-1).yMode)
	}
	return int(spec.Intra_Mode_Context[above]), int(spec.Intra_Mode_Context[left])
}

// txSizeCtx mirrors the context of read_tx_size for intra blocks.
func (g *modeGrid) txSizeCtx(r, c, miSize int) int {
	maxRect := int(spec.Max_Tx_Size_Rect[miSize])
	maxW := int(spec.Tx_Width[maxRect])
	maxH := int(spec.Tx_Height[maxRect])
	aboveW, leftH := 0, 0
	if g.inside(r-1, c) {
		mi := g.at(r-1, c)
		if mi.isInter {
			aboveW = blockWidth(int(mi.miSize))
		} else if mi.skip && mi.isInter {
			aboveW = blockWidth(int(mi.miSize))
		} else {
			aboveW = int(spec.Tx_Width[mi.txSize])
		}
	}
	if g.inside(r, c-1) {
		mi := g.at(r, c-1)
		if mi.isInter {
			leftH = blockHeight(int(mi.miSize))
		} else {
			leftH = int(spec.Tx_Height[mi.txSize])
		}
	}
	return b2i(aboveW >= maxW) + b2i(leftH >= maxH)
}

func writeTxDepth(s *sink, c *CDFContext, miSize, ctx, depth int) {
	switch int(spec.Max_Tx_Depth[miSize]) {
	case 4:
		s.symbol(depth, c.Tx64x64[ctx][:])
	case 3:
		s.symbol(depth, c.Tx32x32[ctx][:])
	case 2:
		s.symbol(depth, c.Tx16x16[ctx][:])
	default:
		s.symbol(depth, c.Tx8x8[ctx][:])
	}
}

// frameCfg holds frame-level switches the mode info writer depends on.
type frameCfg struct {
	txModeSelect   bool
	enableFilterIn bool
	cdefBits       int
	cdefEnabled    bool
	lossless       bool
	subX, subY     int
	numPlanes      int
	use128         bool
	allowSC        bool // allow_screen_content_tools
	allowIntrabc   bool
	bitDepth       int
}

// writeIntraFrameModeInfo codes intra_frame_mode_info for blk, plus tx_size.
// cdefPending reports whether the cdef index must be coded here.
func writeIntraFrameModeInfo(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo, hasChroma, cdefPending bool) {
	r, col := blk.miRow, blk.miCol
	s.symbol(b2i(blk.skip), c.Skip[g.skipCtx(r, col)][:])
	if cdefPending && !blk.skip && f.cdefEnabled && !f.lossless {
		s.literal(blk.cdefIdx, f.cdefBits)
	}
	if writeIntrabcInfo(s, c, g, f, blk, f.lossless) {
		return
	}
	actx, lctx := g.yModeCtx(r, col)
	s.symbol(blk.yMode, c.IntraFrameYMode[actx][lctx][:])
	writeIntraModesTail(s, c, g, f, blk, hasChroma)
	writeTxSizeIntra(s, c, g, f, blk)
}

// writeIntraModesTail codes everything after y_mode in an intra block:
// angle_y, uv_mode, cfl, angle_uv, palette, filter intra, palette tokens.
func writeIntraModesTail(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo, hasChroma bool) {
	if blk.miSize >= spec.BLOCK_8X8 && isDirectional(blk.yMode) {
		s.symbol(blk.angleY+spec.MAX_ANGLE_DELTA, c.AngleDelta[blk.yMode-spec.V_PRED][:])
	}
	if hasChroma {
		if cflAllowed(blk.miSize, f.lossless, f.subX, f.subY) {
			s.symbol(blk.uvMode, c.UVModeCflAllowed[blk.yMode][:])
		} else {
			s.symbol(blk.uvMode, c.UVModeCflNotAllowed[blk.yMode][:])
		}
		if blk.uvMode == spec.UV_CFL_PRED {
			writeCflAlphas(s, c, blk.cflU, blk.cflV)
		}
		if blk.miSize >= spec.BLOCK_8X8 && isDirectional(blk.uvMode) {
			s.symbol(blk.angleUV+spec.MAX_ANGLE_DELTA, c.AngleDelta[blk.uvMode-spec.V_PRED][:])
		}
	}
	writePaletteModeInfo(s, c, g, f, blk, hasChroma)
	if f.enableFilterIn && blk.yMode == spec.DC_PRED && blk.pal.size(0) == 0 && max(blockWidth(blk.miSize), blockHeight(blk.miSize)) <= 32 {
		s.symbol(b2i(blk.useFilterIntra), c.FilterIntra[blk.miSize][:])
		if blk.useFilterIntra {
			s.symbol(blk.filterIntraMode, c.FilterIntraMode[:])
		}
	}
	writePaletteTokens(s, c, g, f, blk)
}

func writeTxSizeIntra(s *sink, c *CDFContext, g *modeGrid, f *frameCfg, blk *blockInfo) {
	if f.lossless || blk.miSize == spec.BLOCK_4X4 || !f.txModeSelect {
		return
	}
	writeTxDepth(s, c, blk.miSize, g.txSizeCtx(blk.miRow, blk.miCol, blk.miSize), blk.txDepth)
}

func cflSignOf(a int) int {
	switch {
	case a == 0:
		return spec.CFL_SIGN_ZERO
	case a < 0:
		return spec.CFL_SIGN_NEG
	}
	return spec.CFL_SIGN_POS
}

func writeCflAlphas(s *sink, c *CDFContext, au, av int) {
	signU := cflSignOf(au)
	signV := cflSignOf(av)
	s.symbol(signU*3+signV-1, c.CflSign[:])
	if signU != spec.CFL_SIGN_ZERO {
		ctx := (signU-1)*3 + signV
		s.symbol(abs(au)-1, c.CflAlpha[ctx][:])
	}
	if signV != spec.CFL_SIGN_ZERO {
		ctx := (signV-1)*3 + signU
		s.symbol(abs(av)-1, c.CflAlpha[ctx][:])
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// storeMI writes the block's mode info into the grid.
func (g *modeGrid) storeMI(blk *blockInfo, isInter bool, hasChroma bool) {
	bw4 := int(spec.Num_4x4_Blocks_Wide[blk.miSize])
	bh4 := int(spec.Num_4x4_Blocks_High[blk.miSize])
	rows := min(bh4, g.miRows-blk.miRow)
	cols := min(bw4, g.miCols-blk.miCol)
	for y := 0; y < rows; y++ {
		row := g.mi[(blk.miRow+y)*g.stride+blk.miCol:]
		for x := 0; x < cols; x++ {
			mi := &row[x]
			mi.miSize = uint8(blk.miSize)
			mi.yMode = uint8(blk.yMode)
			if hasChroma {
				mi.uvMode = uint8(blk.uvMode)
			}
			mi.refFrame = [2]int8{spec.INTRA_FRAME, spec.NONE}
			mi.isInter = isInter
			mi.skip = blk.skip
			mi.skipMode = false
			mi.txSize = uint8(blk.txSize)
			mi.pal = blk.pal
		}
	}
}

func (g *modeGrid) skipModeCtx(r, c int) int {
	ctx := 0
	if g.inside(r-1, c) && g.at(r-1, c).skipMode {
		ctx++
	}
	if g.inside(r, c-1) && g.at(r, c-1).skipMode {
		ctx++
	}
	return ctx
}
