package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/dsp/ipred"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

const bdStride = 34

// planeBuf is one padded picture plane.
type planeBuf[P pixel.Pixel] struct {
	pix    []P
	stride int
	w, h   int // allocated
}

func newPlane[P pixel.Pixel](w, h int) planeBuf[P] {
	return planeBuf[P]{pix: make([]P, w*h), stride: w, w: w, h: h}
}

// blockGeom holds per-block geometry shared by search and recon.
type blockGeom struct {
	miRow, miCol, miSize int
	bw4, bh4             int
	hasChroma            bool
	availU, availL       bool
	availUChroma         bool
	availLChroma         bool
	maxLumaW, maxLumaH   int
}

// frameEnc encodes one frame. It is generic over the pixel type.
type frameEnc[P pixel.Pixel] struct {
	seq              *seqParams
	fp               *frameParams
	cfg              frameCfg
	sp               *speedCfg
	spInter, spIntra *speedCfg

	bitDepth       int
	subX, subY     int
	numPlanes      int
	miRows, miCols int
	sbSize         int
	sbSize4        int
	sbMask         int

	src  [3]planeBuf[P]
	rec  [3]planeBuf[P]
	visW [3]int
	visH [3]int

	grid modeGrid
	cdf  CDFContext // search CDFs (adapted per superblock)
	cc   coefCtx    // search coefficient contexts
	acc  coefCtx    // adapt-pass contexts

	blocks []blockInfo
	txbs   []txbInfo
	coefs  []int32
	// partitions per node, indexed by bsl (1..5) and mi position
	part [6][]uint8

	blockDecoded [3][bdStride * bdStride]bool

	qIdx     int
	dcQ, acQ [3]int
	lambda   int64
	// frameLambda is the frame-level lambda; lambda may be rescaled per
	// block by the tuning mode.
	frameLambda int64
	tune        int
	ssim        ssimMap
	lossless    bool

	// cdef index per 64x64 (-1 = none signalled)
	cdefIdx    []int8
	cdefStride int
	lr         *lrState[P]

	lfTx      [3][]uint8
	lfScratch [3][]P

	// scratch
	above, left [2*64 + 32]P
	params      ipred.Params
	cflAC       [32 * 32]int16
	resid       [64 * 64]int16
	coefBuf     [32 * 32]int32
	levelBuf    [32 * 32]int32
	bestLevels  [32 * 32]int32
	dqBuf       [32 * 32]int32
	predBuf     [64 * 64]P
	tmpBuf      [64 * 64]P
	bestBuf     [64 * 64]P
	quantScr    [1024]uint8
	snaps       [8][8]snapshot[P]

	// inter
	refs          [spec.NUM_REF_FRAMES]*refPic[P]
	interPreds    [2][128 * 128]int32
	mt            motionTools[P]
	upW           int // UpscaledWidth of the current frame
	mvp           mvPredFrame
	txTypes       []uint8
	activeRefs    []int
	endCDF        CDFContext
	refPool       []*refPic[P]
	workers       []*frameEnc[P]
	rowWorkerPool []*frameEnc[P]
	frameSeq      int
	mvCost        [2][]int32
	mvJointCost   [4]int32
	interPredSSE  int64
	dctOnly       bool
	nbScratch     mvNeighbours
	lumaCandBuf   []lumaCand
	stackArena    [][]mvStack
	stackUsed     int
	tmpStacks     [32]mvStack
	tmpStackN     int
	rowRes        []tileResult // per SB row search results (row-MT)
	tokens        chan struct{}
	candBuf       []interCand
	seenBuf       []interCand
	threads       int

	// screen content tools (palette.go, screen.go)
	pal paletteScratch
	ibc *ibcHash // intrabc source hash (intrabc.go)

	// segmentation / delta q / qm (segment.go)
	segScr  *segScratch[P]
	curSeg  int
	noResid bool
	// fastTx: intra mode evaluation pass (one tx type, no RDOQ); the
	// winner is recoded with the full search.
	fastTx    bool
	uvCandBuf []int
	coefCost  coefCostCache
	rdoqNZ    [1024]uint16
	rdoqZ     [1024]uint16
	rdoqGrid  [(32 + levGridPad) * (32 + levGridPad)]uint8
	curQM     []uint8

	// compound / inter-intra (compound.go, interintra.go)
	cs compScratch[P]
}

func (fe *frameEnc[P]) bd(plane, y, x int) *bool {
	return &fe.blockDecoded[plane][(y+1)*bdStride+x+1]
}

func (fe *frameEnc[P]) clearBlockDecoded(row, col int) {
	for plane := 0; plane < fe.numPlanes; plane++ {
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = fe.subX, fe.subY
		}
		sbWidth4 := (fe.grid.tileCol1 - col) >> uint(subX)
		sbHeight4 := (fe.grid.tileRow1 - row) >> uint(subY)
		for y := -1; y <= fe.sbSize4>>uint(subY); y++ {
			for x := -1; x <= fe.sbSize4>>uint(subX); x++ {
				v := false
				if y < 0 && x < sbWidth4 {
					v = true
				} else if x < 0 && y < sbHeight4 {
					v = true
				}
				*fe.bd(plane, y, x) = v
			}
		}
		*fe.bd(plane, fe.sbSize4>>uint(subY), -1) = false
	}
}

func (fe *frameEnc[P]) markDecoded(plane, sbRow4, sbCol4, stepX, stepY int) {
	for i := 0; i < stepY; i++ {
		for j := 0; j < stepX; j++ {
			y, x := sbRow4+i, sbCol4+j
			if y < bdStride-1 && x < bdStride-1 {
				*fe.bd(plane, y, x) = true
			}
		}
	}
}

func (fe *frameEnc[P]) planeSub(plane int) (int, int) {
	if plane == 0 {
		return 0, 0
	}
	return fe.subX, fe.subY
}

func (fe *frameEnc[P]) setupGeom(g *blockGeom, r, c, bsize int) {
	*g = blockGeom{miRow: r, miCol: c, miSize: bsize}
	g.bw4 = int(spec.Num_4x4_Blocks_Wide[bsize])
	g.bh4 = int(spec.Num_4x4_Blocks_High[bsize])
	switch {
	case g.bh4 == 1 && fe.subY != 0 && (r&1) == 0:
		g.hasChroma = false
	case g.bw4 == 1 && fe.subX != 0 && (c&1) == 0:
		g.hasChroma = false
	default:
		g.hasChroma = fe.numPlanes > 1
	}
	g.availU = fe.grid.inside(r-1, c)
	g.availL = fe.grid.inside(r, c-1)
	g.availUChroma, g.availLChroma = g.availU, g.availL
	if g.hasChroma {
		if fe.subY != 0 && g.bh4 == 1 {
			g.availUChroma = fe.grid.inside(r-2, c)
		}
		if fe.subX != 0 && g.bw4 == 1 {
			g.availLChroma = fe.grid.inside(r, c-2)
		}
	} else {
		g.availUChroma, g.availLChroma = false, false
	}
}

func (fe *frameEnc[P]) isSmooth(row, col, plane int) bool {
	mi := fe.grid.at(row, col)
	if plane == 0 {
		return isSmoothMode(int(mi.yMode))
	}
	if mi.refFrame[0] > spec.INTRA_FRAME {
		return false
	}
	return isSmoothMode(int(mi.uvMode))
}

func isSmoothMode(m int) bool {
	return m == spec.SMOOTH_PRED || m == spec.SMOOTH_V_PRED || m == spec.SMOOTH_H_PRED
}

func (fe *frameEnc[P]) filterType(g *blockGeom, plane int) bool {
	aboveSmooth, leftSmooth := false, false
	availU, availL := g.availU, g.availL
	if plane > 0 {
		availU, availL = g.availUChroma, g.availLChroma
	}
	if availU {
		r, c := g.miRow-1, g.miCol
		if plane > 0 {
			if fe.subX != 0 && g.miCol&1 == 0 {
				c++
			}
			if fe.subY != 0 && g.miRow&1 != 0 {
				r--
			}
		}
		aboveSmooth = fe.isSmooth(r, c, plane)
	}
	if availL {
		r, c := g.miRow, g.miCol-1
		if plane > 0 {
			if fe.subX != 0 && g.miCol&1 != 0 {
				c--
			}
			if fe.subY != 0 && g.miRow&1 == 0 {
				r++
			}
		}
		leftSmooth = fe.isSmooth(r, c, plane)
	}
	return aboveSmooth || leftSmooth
}

// intraMode describes the prediction parameters of one plane.
type intraMode struct {
	mode            int
	angleDelta      int
	useFilterIntra  bool
	filterIntraMode int
	pal             *paletteData // palette prediction (DC_PRED blocks only)
}

// predictIntra mirrors the decoder's intra prediction process. dst receives
// the prediction (stride dstStride); edges are read from the recon plane.
func (fe *frameEnc[P]) predictIntra(g *blockGeom, plane, x, y int, haveLeft, haveAbove, haveAboveRight, haveBelowLeft bool,
	m *intraMode, log2W, log2H int, dst []P, dstStride int) {
	bitDepth := fe.bitDepth
	w := 1 << uint(log2W)
	h := 1 << uint(log2H)
	subX, subY := fe.planeSub(plane)
	maxX := ((fe.miCols * spec.MI_SIZE) >> uint(subX)) - 1
	maxY := ((fe.miRows * spec.MI_SIZE) >> uint(subY)) - 1
	pb := &fe.rec[plane]
	pix := pb.pix
	st := pb.stride
	n := w + h
	above := fe.above[:n]
	left := fe.left[:n]
	switch {
	case !haveAbove && haveLeft:
		v := pix[y*st+x-1]
		for i := range above {
			above[i] = v
		}
	case !haveAbove && !haveLeft:
		v := P((1 << uint(bitDepth-1)) - 1)
		for i := range above {
			above[i] = v
		}
	default:
		ar := w
		if haveAboveRight {
			ar = 2 * w
		}
		aboveLimit := min(maxX, x+ar-1)
		row := pix[(y-1)*st:]
		for i := range above {
			above[i] = row[min(aboveLimit, x+i)]
		}
	}
	switch {
	case !haveLeft && haveAbove:
		v := pix[(y-1)*st+x]
		for i := range left {
			left[i] = v
		}
	case !haveLeft && !haveAbove:
		v := P((1 << uint(bitDepth-1)) + 1)
		for i := range left {
			left[i] = v
		}
	default:
		bl := h
		if haveBelowLeft {
			bl = 2 * h
		}
		leftLimit := min(maxY, y+bl-1)
		for i := range left {
			left[i] = pix[min(leftLimit, y+i)*st+x-1]
		}
	}
	var topLeft P
	switch {
	case haveAbove && haveLeft:
		topLeft = pix[(y-1)*st+x-1]
	case haveAbove:
		topLeft = pix[(y-1)*st+x]
	case haveLeft:
		topLeft = pix[y*st+x-1]
	default:
		topLeft = P(1 << uint(bitDepth-1))
	}
	p := &fe.params
	p.HaveLeft, p.HaveAbove = haveLeft, haveAbove
	p.AngleDelta = m.angleDelta
	p.UseFilterIntra = plane == 0 && m.useFilterIntra
	p.FilterIntraMode = m.filterIntraMode
	p.EnableEdgeFilter = fe.seq.intraEdge
	if p.EnableEdgeFilter && isDirectional(m.mode) {
		p.SmoothNeighbor = fe.filterType(g, plane)
	} else {
		p.SmoothNeighbor = false
	}
	p.AboveInFrame = maxX - x + 1
	p.LeftInFrame = maxY - y + 1
	ipred.Predict(dst, dstStride, m.mode, w, h, above, left, topLeft, p, bitDepth)
}

// predictTx predicts one intra transform block into dst. x, y are the
// 4x4 offsets of the transform block inside the block (plane units).
func (fe *frameEnc[P]) predictTx(g *blockGeom, plane, startX, startY, txSz, x, y int, m *intraMode, dst []P, dstStride int) {
	subX, subY := fe.planeSub(plane)
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	if n := m.pal.size(plane); n > 0 {
		if plane == 0 {
			ipred.Palette(dst, dstStride, w, h, m.pal.colors[0][:], m.pal.mapY[(y*4)*m.pal.strideY+x*4:], m.pal.strideY)
		} else {
			ipred.Palette(dst, dstStride, w, h, m.pal.colors[plane][:], m.pal.mapUV[(y*4)*m.pal.strideUV+x*4:], m.pal.strideUV)
		}
		return
	}
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	sbr := (row & fe.sbMask) >> uint(subY)
	sbc := (col & fe.sbMask) >> uint(subX)
	stepX := w >> 2
	stepY := h >> 2
	availL, availU := g.availL, g.availU
	if plane > 0 {
		availL, availU = g.availLChroma, g.availUChroma
	}
	haveAboveRight := *fe.bd(plane, sbr-1, sbc+stepX)
	haveBelowLeft := *fe.bd(plane, sbr+stepY, sbc-1)
	fe.predictIntra(g, plane, startX, startY, availL || x > 0, availU || y > 0,
		haveAboveRight, haveBelowLeft, m, int(spec.Tx_Width_Log2[txSz]), int(spec.Tx_Height_Log2[txSz]), dst, dstStride)
}

// cflACFor computes the CfL AC buffer for a chroma transform block.
func (fe *frameEnc[P]) cflACFor(g *blockGeom, startX, startY, w, h int) []int16 {
	lx := startX << uint(fe.subX)
	ly := startY << uint(fe.subY)
	luma := fe.rec[0].pix
	lst := fe.rec[0].stride
	ac := fe.cflAC[:w*h]
	ipred.CflAC(ac, luma[ly*lst+lx:], lst, w, h, fe.subX, fe.subY, g.maxLumaW-lx, g.maxLumaH-ly)
	return ac
}

// getTxSizeUV returns the chroma transform size of a block.
func (fe *frameEnc[P]) getTxSizeUV(miSize int) int {
	uvTx := int(spec.Max_Tx_Size_Rect[spec.Subsampled_Size[miSize][fe.subX][fe.subY]])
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

func (fe *frameEnc[P]) blockCtxFor(g *blockGeom, isInter bool, yMode int, m *intraMode) blockCtx {
	b := blockCtx{
		miSize:       g.miSize,
		planeSize:    g.miSize,
		planeSizeUV:  int(spec.Subsampled_Size[g.miSize][fe.subX][fe.subY]),
		isInter:      isInter,
		yMode:        yMode,
		qIdx:         fe.qIdx,
		reducedTxSet: fe.fp.reducedTxSet,
	}
	if m != nil {
		b.useFilterIntra = m.useFilterIntra
		b.filterIntraMode = m.filterIntraMode
	}
	return b
}

// sse computes the sum of squared differences between src and rec over a
// w x h area clipped to the visible plane.
func (fe *frameEnc[P]) sseClip(plane, x, y, w, h int, rec []P, recStride int) int64 {
	w = min(w, fe.visW[plane]-x)
	h = min(h, fe.visH[plane]-y)
	if w <= 0 || h <= 0 {
		return 0
	}
	s := &fe.src[plane]
	return encdsp.SSE(s.pix[y*s.stride+x:], s.stride, rec, recStride, w, h)
}

func copyBlock[P pixel.Pixel](dst []P, dstStride int, src []P, srcStride, w, h int) {
	for i := 0; i < h; i++ {
		copy(dst[i*dstStride:i*dstStride+w], src[i*srcStride:i*srcStride+w])
	}
}
