package encoder

import (
	"math"
	"strconv"
	"strings"

	"github.com/taigrr/gav1n/internal/dsp/fdct"
	"github.com/taigrr/gav1n/internal/dsp/ipred"
	"github.com/taigrr/gav1n/internal/dsp/itx"
	"github.com/taigrr/gav1n/internal/spec"
)

// speedCfg selects the search effort.
type speedCfg struct {
	minBsize         int  // smallest square block size searched
	maxBsize         int  // largest block size coded with PARTITION_NONE
	rect             bool // HORZ/VERT partitions
	txTypes          int  // 0: DCT only, 1: reduced set, 2: all
	txDepth          int  // max tx split depth searched
	angles           bool // angle delta search
	cfl              bool
	filterIntra      bool
	lumaModes        []int
	uvModes          []int
	intraFastTx      bool // evaluate intra modes with one tx type and no RDOQ
	intraFastKeep    int  // intra modes recoded with the full search after the fast pass
	intraTxEst       int  // intra tx types: 1 = mode-implied type + one alternative (0 = all)
	intraDepthBest   int  // search intra tx depths > 0 only for this many best depth-0 modes (0 = all)
	lumaPruneRatio   int  // drop luma candidates whose SATD score exceeds the best by this percentage ratio (0 = off)
	uvPrune          int  // keep this many uv modes after a SATD pre-pass (0 = all)
	modePrune        int  // keep this many luma modes after a SATD pre-pass (0 = all)
	rdoq             bool
	noLoopFilter     bool
	cdefSpeed        int
	noLR             bool // skip the loop restoration search
	meRange          int
	subpelSteps      int
	interTxSplit     int
	skipIntraIfSkip  bool
	skipDupNew       bool
	compound         bool
	compTypes        bool // wedge / diffwtd / distance compound search
	interIntra       bool // inter-intra search
	compPerCand      bool // compound type search on every compound candidate
	pruneTxZero      bool
	interFullRD      int
	intraPrune       bool
	lateSubpel       bool
	lateTxType       bool
	rectPrune        bool
	skipSplitIfSkip  bool
	interpSearch     bool
	compoundLastOnly bool
	txKeep           int
	fastPrune        bool
	gmSearch         int  // global motion: 0 off, 1..3 reference subsets
	gmTrans          bool // also try TRANSLATION global motion
	primaryRef       int  // primary_ref_frame choice: 0 always LAST, 1 newest same-layer reference
	tplDQ            int  // TPL delta q offset scale in percent (AQDeltaQ)
	tplRD            int  // TPL per-block lambda: 0 off, 1 rk/rb_sb (libaom), 2 rk/rk_sb, 3 rk/r0
	tplPast          int  // nearest past references per TPL frame
	noKeyTPL         bool // code key frames immediately (no TPL key delay)
	noTF             bool // no temporal filtering of altrefs
	noTPL            bool // no TPL model
	tfStrength       int  // temporal filter strength
	tfFrames         int  // temporal filter frames each side (0 = by speed)
	tfLayer          int  // deepest hidden layer that is temporally filtered
	frameThreads     int  // frames encoded concurrently (0 = automatic)
	nRefs            int  // references searched per frame (0 = by speed)
	interp           int  // frame interpolation filter (-1 = by speed)
	tplScale         int  // TPL frame q delta scale in percent
	keyTPLScale      int  // TPL key frame q delta scale in percent
	lambdaLeafPct    int  // lambda scale of non-reference leaves
	lambdaAnchorPct  int  // lambda scale of key frames and altrefs
	gmRefine         int  // global motion refinement steps
	gmMaxSegs        int  // max error blocks per warp error (0 = all)
	obmc             bool
	localWarp        bool
	warpRefine       bool
	motionPrunePct   int  // motion mode RD only if its luma pred SSE < pct% of the best
	candRatio        int  // full RD only for inter candidates whose model RD is within this percentage of the best (0 = off)
	interpPrunePct   int  // interp filter trial only if its luma pred SSE < pct% of the winner's (0 = off)
	refPrunePct      int  // motion search a reference only if its best fullpel MV-candidate SSE is within pct% of the best reference's (0 = off)
	rectMinDiv       int  // with partOrder: rect only if the NONE luma SSE >= area * qstep^2 / div (0 = off)
	rectSplitPct     int  // with partOrder: rect only if SPLIT's RD is within pct% of NONE's (0 = off)
	intraPrunePct    int  // with intraPrune: skip intra when its simple-pred SSE exceeds the inter pred SSE by this percentage (min 100)
	rectMotionPct    int  // with partOrder: rect only if per-half full-pel motion cuts the NONE pred SSE by > pct% (0 = off) ...
	rectMotionMax    int  // ... for blocks up to this size
	rdBreak          int  // 1: skip chroma once the luma RD reaches the best; t: once it reaches (100-t+1)% of it (0 = off)
	skipResDiv       int  // code no residual when the pred SSE < area*qstep^2/div (0 = off)
	fullRDSmall      int  // interFullRD for blocks of <= 64 pixels (0 = same)
	interpMinPix     int  // switchable interp filter trials only for blocks of >= this many pixels
	txModeLargest    bool // inter frames: TX_MODE_LARGEST when no tx size search is done
	reducedTxSet     bool // reduced_tx_set
	dualFilterSearch bool // enable_dual_filter with per-direction interp filter trials
	partOrder        bool // NONE -> SPLIT -> rect partition order with pruning (partprune.go)
	rect8            int  // with partOrder: 8x4/4x8 partitions 0 always, 1 never, 2 residual-imbalance pruned
	rectAfterSplit   int  // with partOrder, rect after a winning SPLIT: 0 never, 1 where children are unsplit, 2 always
	skipSplitMax     int  // with partOrder: largest bsize whose SPLIT/rect is skipped when NONE is skip ...
	skipSplitDiv     int  // ... and its luma SSE < area * qstep^2 / div (0 = off)
	nonrd            bool // real-time: variance partitioning and model-RD mode decision (nonrd.go)
	varPart          bool // with nonrd: variance based partitioning of inter frames (experimental)
	vpRD             int  // varPart RD check: 0 off, 1 NONE and SPLIT (stop at a skip NONE), 2 NONE nodes only
	rtSpeed          int  // real-time speed 5..10 (0 = good quality)
	lfFromQ          bool // deblocking level from q (no search)
	cdefFromQ        bool // CDEF strength from q (no search)
}

var allYModes = []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.D45_PRED, spec.D135_PRED, spec.D113_PRED,
	spec.D157_PRED, spec.D203_PRED, spec.D67_PRED, spec.SMOOTH_PRED, spec.SMOOTH_V_PRED, spec.SMOOTH_H_PRED, spec.PAETH_PRED}

// speedTweak, when set (tests/experiments), adjusts every speed preset.
// testSpeedOverrides (GAV1N_SP in tests) is applied like Config.SpeedOverrides.
var testSpeedOverrides string

var speedTweak func(*speedCfg)

func speedPreset(speed int) *speedCfg {
	s := &speedCfg{
		gmTrans:         speed <= 2,
		primaryRef:      1,
		tplDQ:           100,
		tplPast:         3,
		tfStrength:      5,
		interp:          -1,
		tplScale:        40,
		keyTPLScale:     100,
		lambdaLeafPct:   130,
		lambdaAnchorPct: 80,
		minBsize:        spec.BLOCK_4X4,
		maxBsize:        spec.BLOCK_64X64,
		rect:            true,
		txTypes:         2,
		txDepth:         2,
		angles:          true,
		cfl:             true,
		filterIntra:     true,
		lumaModes:       allYModes,
		uvModes:         append(append([]int(nil), allYModes...), spec.UV_CFL_PRED),
		rdoq:            true,
		cdefSpeed:       speed,
		noLR:            speed > lrMaxSpeed,
		meRange:         16,
		subpelSteps:     3,
		interTxSplit:    1,
		compound:        true,
		compTypes:       true,
		interIntra:      true,
		compPerCand:     speed <= 4,
		interpSearch:    true,
		rdBreak:         1,
	}
	switch {
	case speed <= 1:
	case speed <= 3:
		s.txDepth = 1
		s.modePrune = 6
	case speed <= 5:
		s.txDepth = 1
		s.modePrune = 4
		s.txTypes = 1
		s.angles = false
	case speed <= 7:
		s.txDepth = 0
		s.modePrune = 3
		s.txTypes = 1
		s.angles = false
		s.filterIntra = false
		s.minBsize = spec.BLOCK_8X8
	default:
		s.txDepth = 0
		s.modePrune = 2
		s.txTypes = 1
		s.angles = false
		s.filterIntra = false
		s.rect = false
		if speed >= 9 {
			s.minBsize = spec.BLOCK_8X8
		}
		if speed >= 10 {
			s.txTypes = 0
		}
		s.uvModes = []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.SMOOTH_PRED, spec.UV_CFL_PRED}
	}
	motionToolSpeed(s, speed)
	if speed >= 6 {
		s.interFullRD = 4
		s.lateSubpel = true
		s.interpSearch = speed <= 8
		s.meRange = 8
		s.interTxSplit = 0
		s.skipIntraIfSkip = true
		s.skipDupNew = true
		s.partOrder = true
		s.txModeLargest = true
		s.reducedTxSet = true
		s.rectAfterSplit = 1
		s.rectSplitPct = 15
		s.skipSplitMax = spec.BLOCK_32X32
		s.skipSplitDiv = 128
		s.fastPrune = true
	}
	if speed >= 7 {
		s.fullRDSmall = 2
		s.interpMinPix = 256
		s.interpPrunePct = 100
		s.candRatio = 50
		s.refPrunePct = 300
	}
	if speed >= 7 {
		s.compTypes = false
		s.interIntra = false
	}
	if speed >= 8 {
		s.subpelSteps = 2
		s.pruneTxZero = speed >= 9
		s.interFullRD = []int{3, 2, 1}[min(speed-8, 2)]
		s.intraPrune = true
		s.lateTxType = speed >= 9
		s.skipSplitIfSkip = speed >= 9
		s.compoundLastOnly = true
		if speed >= 9 {
			s.txKeep = 2
			s.fastPrune = true
		}
	}
	if speed >= 9 {
		s.meRange = 4
		s.subpelSteps = 1
		s.compound = false
	}
	applyIntraSpeed(s, speed)
	applySpeedOverrides(s, testSpeedOverrides)
	if speed >= 10 {
		s.minBsize = spec.BLOCK_16X16
		s.lumaModes = []int{spec.DC_PRED, spec.V_PRED, spec.H_PRED, spec.SMOOTH_PRED, spec.PAETH_PRED}
		s.modePrune = 1
		s.uvModes = []int{spec.DC_PRED, spec.UV_CFL_PRED}
	}
	if speedTweak != nil {
		speedTweak(s)
	}
	return s
}

// lambdaFor returns the fixed point (x16) Lagrangian multiplier for SSE in
// native pixel units per bit.
var lambdaScale = 0.08

func lambdaFor(qIdx, bitDepth int) int64 {
	q := float64(spec.Ac_Qlookup[(bitDepth-8)>>1][qIdx])
	step := q / 8
	l := lambdaScale * step * step * 16
	return max(int64(math.Round(l)), 1)
}

func (fe *frameEnc[P]) rd(rate int, dist int64) int64 {
	return dist<<(costShift+4) + fe.lambda*int64(rate)
}

func (fe *frameEnc[P]) countSink() sink { return sink{counting: true} }

// codeIntraTx predicts, transforms, quantizes and reconstructs one intra
// transform block, choosing the best transform type. It appends the txb and
// returns its distortion and rate.
func (fe *frameEnc[P]) codeIntraTx(g *blockGeom, b *blockCtx, plane, startX, startY, txSz, x, y int, m *intraMode, cflAlpha int) (int64, int) {
	return fe.codeTx(g, b, plane, startX, startY, txSz, x, y, m, cflAlpha, -1)
}

// codeTx codes one transform block. For intra blocks (m != nil) the
// prediction is formed here; for inter blocks it is read from the
// reconstruction. chromaType is the derived chroma transform type for inter
// blocks (-1 otherwise).
func (fe *frameEnc[P]) codeTx(g *blockGeom, b *blockCtx, plane, startX, startY, txSz, x, y int, m *intraMode, cflAlpha, chromaType int) (int64, int) {
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	pred := fe.predBuf[:w*h]
	if m == nil {
		rp := &fe.rec[plane]
		copyBlock(pred, w, rp.pix[startY*rp.stride+startX:], rp.stride, w, h)
	} else if m.mode == spec.UV_CFL_PRED {
		dc := intraMode{mode: spec.DC_PRED}
		fe.predictTx(g, plane, startX, startY, txSz, x, y, &dc, pred, w)
		ac := fe.cflACFor(g, startX, startY, w, h)
		ipred.CflPredict(pred, w, w, h, ac, cflAlpha, fe.bitDepth)
	} else {
		fe.predictTx(g, plane, startX, startY, txSz, x, y, m, pred, w)
	}
	src := &fe.src[plane]
	resid := fe.resid[:w*h]
	for i := 0; i < h; i++ {
		srow := src.pix[(startY+i)*src.stride+startX:]
		prow := pred[i*w:]
		rrow := resid[i*w:]
		for j := 0; j < w; j++ {
			rrow[j] = int16(int(srow[j]) - int(prow[j]))
		}
	}
	subX, subY := fe.planeSub(plane)
	maxX4 := fe.miCols >> uint(subX)
	maxY4 := fe.miRows >> uint(subY)
	x4, y4 := startX>>2, startY>>2
	w4, h4 := w>>2, h>>2
	tw, th := min(w, 32), min(h, 32)
	n := tw * th

	// candidate: no residual
	bestRate, _, _ := coeffRate(&fe.cdf, &fe.cc, b, maxX4, maxY4, plane, x4, y4, txSz, spec.DCT_DCT, 0, nil)
	bestDist := fe.sseClip(plane, startX, startY, w, h, pred, w)
	bestCul, bestDcCat := 0, 0
	bestJ := fe.rd(bestRate, bestDist)
	bestEob := 0
	bestType := spec.DCT_DCT
	copy(fe.bestBuf[:w*h], pred)

	var types [16]int
	nt := 0
	if plane == 0 && fe.fastTx && m != nil {
		types[0] = fastIntraTxType(fe, b, txSz, m)
		nt = 1
	} else if plane == 0 {
		if !fe.lossless && txTypeCoded(b, txSz) && fe.sp.txTypes > 0 && !fe.dctOnly {
			set := getTxSet(txSz, b.isInter, b.reducedTxSet)
			for t := 0; t < spec.TX_TYPES; t++ {
				if !txTypeInSet(set, t, b.isInter) {
					continue
				}
				if fe.sp.txTypes == 1 && !(t == spec.DCT_DCT || t == spec.ADST_DCT || t == spec.DCT_ADST || t == spec.ADST_ADST || (b.isInter && t == spec.IDTX)) {
					continue
				}
				types[nt] = t
				nt++
			}
		} else {
			types[0] = spec.DCT_DCT
			nt = 1
		}
	} else if m == nil {
		types[0] = chromaType
		nt = 1
	} else {
		types[0] = fe.chromaTxType(b, txSz, m.mode)
		nt = 1
	}
	if fe.noResid {
		nt = 0
	}
	dcQ, acQ := fe.dcQ[plane], fe.acQ[plane]
	if k := fe.sp.txKeep; k > 0 && nt > k && !fe.lossless {
		// rank transform types by coefficient L1 norm (sparsity proxy)
		var score [16]int64
		coefs := fe.coefBuf[:n]
		for i, t := range types[:nt] {
			fdct.Forward(coefs, resid, w, txSz, t, fe.bitDepth)
			var l1 int64
			for _, c := range coefs {
				if c < 0 {
					c = -c
				}
				l1 += int64(c)
			}
			score[i] = l1
		}
		for i := 1; i < nt; i++ {
			for j := i; j > 0 && score[j] < score[j-1]; j-- {
				score[j], score[j-1] = score[j-1], score[j]
				types[j], types[j-1] = types[j-1], types[j]
			}
		}
		// keep DCT_DCT available as a safe default
		hasDCT := false
		for _, t := range types[:k] {
			hasDCT = hasDCT || t == spec.DCT_DCT
		}
		if !hasDCT {
			types[k-1] = spec.DCT_DCT
		}
		nt = k
	}
	if k := fe.sp.intraTxEst; k > 0 && m != nil && plane == 0 && nt > k && !fe.lossless && !fe.fastTx {
		nt = modeTxTypes(types[:nt], fe.chromaTxType(b, txSz, m.mode))
	}
	for ti, txType := range types[:nt] {
		if ti > 0 && fe.sp.pruneTxZero && bestEob == 0 {
			break
		}
		coefs := fe.coefBuf[:n]
		if fe.lossless {
			fdct.ForwardWHT(coefs, resid, w)
		} else {
			fdct.Forward(coefs, resid, w, txSz, txType, fe.bitDepth)
		}
		scan := scanFor(txSz, txType)
		rndDC, rndAC := 64, 48
		if fe.sp.rdoq && !(fe.fastTx) {
			rndDC, rndAC = 64, 64
		}
		qm := fe.qmFor(plane, txSz, txType)
		fe.curQM = qm
		var eob int
		if qm != nil {
			eob = quantizeQM(fe.levelBuf[:], coefs, n, scan, txSz, dcQ, acQ, rndDC, rndAC, qm)
		} else {
			eob = quantize(fe.levelBuf[:], coefs, n, scan, txSz, dcQ, acQ, rndDC, rndAC)
		}
		if eob == 0 {
			continue
		}
		var rate, cul, dcCat int
		if fe.sp.rdoq && !fe.lossless && !fe.fastTx {
			head, dcCdf := coeffRateHead(&fe.cdf, &fe.cc, b, maxX4, maxY4, plane, x4, y4, txSz, txType)
			eob, rate, cul, dcCat = fe.optimizeTxbRate(fe.levelBuf[:n], coefs, scan, eob, txSz, txType, plane, dcQ, acQ, dcCdf)
			rate += head
		} else {
			rate, cul, dcCat = coeffRate(&fe.cdf, &fe.cc, b, maxX4, maxY4, plane, x4, y4, txSz, txType, eob, fe.levelBuf[:n])
		}
		tmp := fe.tmpBuf[:w*h]
		copy(tmp, pred)
		if qm != nil {
			dequantizeQM(fe.dqBuf[:], fe.levelBuf[:], n, scan, eob, txSz, dcQ, acQ, fe.bitDepth, qm)
		} else {
			dequantize(fe.dqBuf[:], fe.levelBuf[:], n, scan, eob, txSz, dcQ, acQ, fe.bitDepth)
		}
		itx.InvTxfmAdd(tmp, w, fe.dqBuf[:n], txSz, txType, eob, fe.lossless, fe.bitDepth)
		dist := fe.sseClip(plane, startX, startY, w, h, tmp, w)
		j := fe.rd(rate, dist)
		if j < bestJ {
			bestJ, bestDist, bestRate, bestEob, bestType = j, dist, rate, eob, txType
			bestCul, bestDcCat = cul, dcCat
			copy(fe.bestLevels[:n], fe.levelBuf[:n])
			copy(fe.bestBuf[:w*h], tmp)
		}
	}
	rp := &fe.rec[plane]
	copyBlock(rp.pix[startY*rp.stride+startX:], rp.stride, fe.bestBuf[:w*h], w, w, h)
	if bestEob == 0 && plane == 0 {
		bestType = spec.DCT_DCT
	}
	var lv []int32
	if bestEob > 0 {
		lv = fe.bestLevels[:n]
	}
	setCoefCtx(&fe.cc, plane, x4, y4, txSz, bestCul, bestDcCat)
	tb := txbInfo{plane: plane, x4: x4, y4: y4, txSz: txSz, txType: bestType, eob: bestEob, coefOff: len(fe.coefs)}
	if bestEob > 0 {
		fe.coefs = append(fe.coefs, lv...)
		tb.coefLen = n
	}
	fe.txbs = append(fe.txbs, tb)
	if plane == 0 {
		fe.setTxTypes(x4, y4, txSz, bestType)
	}
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	fe.markDecoded(plane, (row&fe.sbMask)>>uint(subY), (col&fe.sbMask)>>uint(subX), w4, h4)
	return bestDist, bestRate
}

func (fe *frameEnc[P]) chromaTxType(b *blockCtx, txSz, uvMode int) int {
	if fe.lossless || spec.Tx_Size_Sqr_Up[txSz] > spec.TX_32X32 {
		return spec.DCT_DCT
	}
	set := getTxSet(txSz, b.isInter, b.reducedTxSet)
	t := int(spec.Mode_To_Txfm[uvMode])
	if !txTypeInSet(set, t, b.isInter) {
		return spec.DCT_DCT
	}
	return t
}

// codeLuma codes all luma transform blocks of an intra block.
func (fe *frameEnc[P]) codeLuma(g *blockGeom, b *blockCtx, m *intraMode, txSz int) (int64, int) {
	stepX := int(spec.Tx_Width[txSz]) >> 2
	stepY := int(spec.Tx_Height[txSz]) >> 2
	maxX := fe.miCols * spec.MI_SIZE
	maxY := fe.miRows * spec.MI_SIZE
	baseX := g.miCol * spec.MI_SIZE
	baseY := g.miRow * spec.MI_SIZE
	var dist int64
	rate := 0
	for y := 0; y < g.bh4; y += stepY {
		for x := 0; x < g.bw4; x += stepX {
			startX := baseX + 4*x
			startY := baseY + 4*y
			if startX >= maxX || startY >= maxY {
				continue
			}
			d, r := fe.codeIntraTx(g, b, 0, startX, startY, txSz, x, y, m, 0)
			dist += d
			rate += r
			g.maxLumaW = startX + stepX*4
			g.maxLumaH = startY + stepY*4
		}
	}
	return dist, rate
}

// codeChroma codes the chroma transform blocks of an intra block.
func (fe *frameEnc[P]) codeChroma(g *blockGeom, b *blockCtx, m *intraMode, alphaU, alphaV int) (int64, int) {
	txSz := spec.TX_4X4
	if !fe.lossless {
		txSz = fe.getTxSizeUV(g.miSize)
	}
	stepX := int(spec.Tx_Width[txSz]) >> 2
	stepY := int(spec.Tx_Height[txSz]) >> 2
	planeSz := int(spec.Subsampled_Size[g.miSize][fe.subX][fe.subY])
	num4x4W := int(spec.Num_4x4_Blocks_Wide[planeSz])
	num4x4H := int(spec.Num_4x4_Blocks_High[planeSz])
	maxX := (fe.miCols * spec.MI_SIZE) >> uint(fe.subX)
	maxY := (fe.miRows * spec.MI_SIZE) >> uint(fe.subY)
	baseX := (g.miCol >> uint(fe.subX)) * spec.MI_SIZE
	baseY := (g.miRow >> uint(fe.subY)) * spec.MI_SIZE
	var dist int64
	rate := 0
	for plane := 1; plane < 3; plane++ {
		alpha := alphaU
		if plane == 2 {
			alpha = alphaV
		}
		for y := 0; y < num4x4H; y += stepY {
			for x := 0; x < num4x4W; x += stepX {
				startX := baseX + 4*x
				startY := baseY + 4*y
				if startX >= maxX || startY >= maxY {
					continue
				}
				d, r := fe.codeIntraTx(g, b, plane, startX, startY, txSz, x, y, m, alpha)
				dist += d
				rate += r
			}
		}
	}
	return dist, rate
}

// lumaCand is one luma mode candidate.
type lumaCand struct {
	m     intraMode
	score int64
	pal   int // 1-based palette candidate index (0: none)
}

// searchIntraBlock chooses the modes of one intra block and leaves the
// block coded (recon, contexts, block list). It returns the RD cost.
func (fe *frameEnc[P]) searchIntraBlock(r, c, bsize, depth int) int64 {
	var g blockGeom
	fe.setupGeom(&g, r, c, bsize)
	s0 := &fe.snaps[depth][2]
	sb := &fe.snaps[depth][3]
	s0.save(fe, r, c, bsize, 7, false, nil)
	txbStart := s0.nTxbs
	blk := blockInfo{miRow: r, miCol: c, miSize: bsize}

	// Provisional mode info so that neighbour lookups inside are valid.
	blk.yMode = spec.DC_PRED
	fe.grid.storeMI(&blk, false, g.hasChroma)

	var cnt sink
	yCdf := fe.cdf.YMode[spec.Size_Group[bsize]][:]
	if fe.fp.frameIsIntra {
		actx, lctx := fe.grid.yModeCtx(r, c)
		yCdf = fe.cdf.IntraFrameYMode[actx][lctx][:]
	}

	maxRect := int(spec.Max_Tx_Size_Rect[bsize])
	maxDepth := 0
	if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless {
		maxDepth = min(int(spec.Max_Tx_Depth[bsize]), fe.sp.txDepth, spec.MAX_TX_DEPTH)
	}
	txCtx := fe.grid.txSizeCtx(r, c, bsize)

	cands := fe.lumaCandidates(&g, bsize, depth)
	cands = fe.lumaPaletteCands(cands, r, c, bsize)
	bestJ := int64(math.MaxInt64)
	var best intraMode
	bestDepth := 0
	bestTx := maxRect
	var bestDist int64
	bestRate := 0
	var bestG blockGeom
	evalLuma := func(m *intraMode, d int, palRate int) (int64, int, blockGeom) {
		txSz := maxRect
		if fe.lossless {
			txSz = spec.TX_4X4
		}
		for i := 0; i < d; i++ {
			txSz = int(spec.Split_Tx_Size[txSz])
		}
		s0.restore(fe)
		cnt = fe.countSink()
		cnt.symbol(m.mode, yCdf)
		if bsize >= spec.BLOCK_8X8 && isDirectional(m.mode) {
			cnt.symbol(m.angleDelta+spec.MAX_ANGLE_DELTA, fe.cdf.AngleDelta[m.mode-spec.V_PRED][:])
		}
		if fe.seq.filterIntra && m.mode == spec.DC_PRED && m.pal == nil && max(blockWidth(bsize), blockHeight(bsize)) <= 32 {
			cnt.symbol(b2i(m.useFilterIntra), fe.cdf.FilterIntra[bsize][:])
			if m.useFilterIntra {
				cnt.symbol(m.filterIntraMode, fe.cdf.FilterIntraMode[:])
			}
		}
		if fe.cfg.txModeSelect && bsize > spec.BLOCK_4X4 && !fe.lossless {
			writeTxDepth(&cnt, &fe.cdf, bsize, txCtx, d)
		}
		bc := fe.blockCtxFor(&g, false, m.mode, m)
		gg := g
		dist, rate := fe.codeLuma(&gg, &bc, m, txSz)
		return dist, rate + cnt.cost + palRate, gg
	}
	fe.fastTx = fe.sp.intraFastTx && len(cands)*(maxDepth+1) > 1
	type fastCand struct {
		j       int64
		m       intraMode
		d       int
		palRate int
	}
	var top, depthTop [4]fastCand
	nTop, nDT := 0, 0
	keep := min(max(fe.sp.intraFastKeep, 1), len(top))
	for _, cd := range cands {
		m := cd.m
		if cd.pal > 0 {
			m.pal = fe.setupLumaPalette(r, c, bsize, cd.pal-1)
		}
		palRate := 0
		if m.mode == spec.DC_PRED {
			palRate = fe.paletteYRate(r, c, bsize, m.pal)
		}
		fast := fe.fastTx
		if m.pal != nil {
			fe.fastTx = false
		}
		dMax := maxDepth
		if fe.sp.intraDepthBest > 0 && m.pal == nil {
			dMax = 0
		}
		for d := 0; d <= dMax; d++ {
			dist, rate, gg := evalLuma(&m, d, palRate)
			j := fe.rd(rate, dist)
			if dMax == 0 && maxDepth > 0 && m.pal == nil {
				nd := min(fe.sp.intraDepthBest, len(depthTop))
				if nDT < nd || j < depthTop[nDT-1].j {
					if nDT < nd {
						nDT++
					}
					k := nDT - 1
					for k > 0 && depthTop[k-1].j > j {
						depthTop[k] = depthTop[k-1]
						k--
					}
					depthTop[k] = fastCand{j, m, 0, palRate}
				}
			}
			if fe.fastTx {
				if nTop < keep || j < top[nTop-1].j {
					if nTop < keep {
						nTop++
					}
					k := nTop - 1
					for k > 0 && top[k-1].j > j {
						top[k] = top[k-1]
						k--
					}
					top[k] = fastCand{j, m, d, palRate}
				}
				continue
			}
			if j < bestJ {
				bestJ, best, bestDepth, bestTx, bestDist, bestRate, bestG = j, m, d, intraTxSz(maxRect, d, fe.lossless), dist, rate, gg
				if m.pal != nil {
					best.pal = fe.keepLumaPalette(m.pal)
				}
				sb.save(fe, r, c, bsize, 1, true, s0)
			}
		}
		fe.fastTx = fast
	}
	if fe.fastTx {
		fe.fastTx = false
		for _, fc := range top[:nTop] {
			dist, rate, gg := evalLuma(&fc.m, fc.d, fc.palRate)
			if j := fe.rd(rate, dist); j < bestJ {
				bestJ, best, bestDepth, bestTx, bestDist, bestRate, bestG = j, fc.m, fc.d, intraTxSz(maxRect, fc.d, fe.lossless), dist, rate, gg
				sb.save(fe, r, c, bsize, 1, true, s0)
			}
		}
	}
	fe.fastTx = false
	for _, dc := range depthTop[:nDT] {
		for d := 1; d <= maxDepth; d++ {
			dist, rate, gg := evalLuma(&dc.m, d, dc.palRate)
			if j := fe.rd(rate, dist); j < bestJ {
				bestJ, best, bestDepth, bestTx, bestDist, bestRate, bestG = j, dc.m, d, intraTxSz(maxRect, d, fe.lossless), dist, rate, gg
				sb.save(fe, r, c, bsize, 1, true, s0)
			} else {
				break
			}
		}
	}
	sb.restore(fe)
	g = bestG
	blk.yMode = best.mode
	blk.angleY = best.angleDelta
	blk.useFilterIntra = best.useFilterIntra
	blk.filterIntraMode = best.filterIntraMode
	blk.txSize = bestTx
	blk.txDepth = bestDepth
	blk.pal = combinePalette(best.pal, nil)
	best.pal = blk.pal
	fe.grid.storeMI(&blk, false, g.hasChroma)
	totalDist, totalRate := bestDist, bestRate

	if g.hasChroma {
		s0.save(fe, r, c, bsize, 6, false, nil)
		cflOK := cflAllowed(bsize, fe.lossless, fe.subX, fe.subY)
		uvCdf := fe.cdf.UVModeCflNotAllowed[blk.yMode][:]
		if cflOK {
			uvCdf = fe.cdf.UVModeCflAllowed[blk.yMode][:]
		}
		bestJ = math.MaxInt64
		var bestUV intraMode
		bestAU, bestAV := 0, 0
		var cDist int64
		cRate := 0
		bc := fe.blockCtxFor(&g, false, blk.yMode, &best)
		for _, uv := range fe.uvCandidates(&g, uvCdf, cflOK) {
			if uv == spec.UV_CFL_PRED && (!cflOK || !fe.sp.cfl) {
				continue
			}
			deltas := []int{0}
			if fe.sp.angles && bsize >= spec.BLOCK_8X8 && isDirectional(uv) {
				deltas = []int{0, -1, 1, -2, 2, -3, 3}
			}
			au, av := 0, 0
			if uv == spec.UV_CFL_PRED {
				s0.restore(fe)
				au, av = fe.searchCflAlphas(&g)
				if au == 0 && av == 0 {
					continue
				}
			}
			for _, delta := range deltas {
				m := intraMode{mode: uv, angleDelta: delta}
				s0.restore(fe)
				cnt = fe.countSink()
				cnt.symbol(uv, uvCdf)
				if uv == spec.UV_CFL_PRED {
					writeCflAlphas(&cnt, &fe.cdf, au, av)
				}
				if bsize >= spec.BLOCK_8X8 && isDirectional(uv) {
					cnt.symbol(delta+spec.MAX_ANGLE_DELTA, fe.cdf.AngleDelta[uv-spec.V_PRED][:])
				}
				blk.uvMode = uv
				dist, rate := fe.codeChroma(&g, &bc, &m, au, av)
				rate += cnt.cost
				if uv == spec.DC_PRED {
					rate += fe.paletteUVRate(r, c, bsize, blk.pal, nil)
				}
				j := fe.rd(rate, dist)
				if j < bestJ {
					bestJ, bestUV, bestAU, bestAV, cDist, cRate = j, m, au, av, dist, rate
					sb.save(fe, r, c, bsize, 6, true, s0)
				}
			}
		}
		for i := range fe.chromaPaletteCands(r, c, bsize) {
			pd := fe.setupChromaPalette(r, c, bsize, i)
			m := intraMode{mode: spec.DC_PRED, pal: pd}
			s0.restore(fe)
			cnt = fe.countSink()
			cnt.symbol(spec.DC_PRED, uvCdf)
			blk.uvMode = spec.DC_PRED
			dist, rate := fe.codeChroma(&g, &bc, &m, 0, 0)
			rate += cnt.cost + fe.paletteUVRate(r, c, bsize, blk.pal, pd)
			j := fe.rd(rate, dist)
			if j < bestJ {
				bestJ, bestUV, bestAU, bestAV, cDist, cRate = j, m, 0, 0, dist, rate
				bestUV.pal = fe.keepChromaPalette(pd)
				sb.save(fe, r, c, bsize, 6, true, s0)
			}
		}
		sb.restore(fe)
		blk.pal = combinePalette(blk.pal, bestUV.pal)
		blk.uvMode = bestUV.mode
		blk.angleUV = bestUV.angleDelta
		blk.cflU, blk.cflV = bestAU, bestAV
		totalDist += cDist
		totalRate += cRate
	}

	// skip flag
	blk.txbStart = txbStart
	blk.txbEnd = len(fe.txbs)
	allZero := true
	for i := blk.txbStart; i < blk.txbEnd; i++ {
		if fe.txbs[i].eob != 0 {
			allZero = false
			break
		}
	}
	cnt = fe.countSink()
	skCtx := fe.grid.skipCtx(r, c)
	if allZero {
		blk.skip = true
		// coefficient rates (all_zero flags) are not coded when skipping
		totalRate = fe.modeOnlyRate(&blk, &g, totalRate)
		cnt.symbol(1, fe.cdf.Skip[skCtx][:])
	} else {
		cnt.symbol(0, fe.cdf.Skip[skCtx][:])
	}
	totalRate += cnt.cost
	fe.grid.storeMI(&blk, false, g.hasChroma)
	fe.blocks = append(fe.blocks, blk)
	return fe.rd(totalRate, totalDist)
}

// modeOnlyRate recomputes the rate of a skipped block (mode info only).
func (fe *frameEnc[P]) modeOnlyRate(blk *blockInfo, g *blockGeom, _ int) int {
	cnt := fe.countSink()
	fe.writeModeTail(&cnt, blk, g)
	return cnt.cost
}

// writeModeTail costs the intra mode syntax after skip (without cdef).
func (fe *frameEnc[P]) writeModeTail(s *sink, blk *blockInfo, g *blockGeom) {
	if fe.fp.frameIsIntra {
		actx, lctx := fe.grid.yModeCtx(blk.miRow, blk.miCol)
		s.symbol(blk.yMode, fe.cdf.IntraFrameYMode[actx][lctx][:])
	} else {
		s.symbol(blk.yMode, fe.cdf.YMode[spec.Size_Group[blk.miSize]][:])
	}
	writeIntraModesTail(s, &fe.cdf, &fe.grid, &fe.cfg, blk, g.hasChroma)
	writeTxSizeIntra(s, &fe.cdf, &fe.grid, &fe.cfg, blk)
}

// lumaCandidates returns the luma modes to evaluate with full RD.
func (fe *frameEnc[P]) lumaCandidates(g *blockGeom, bsize, depth int) []lumaCand {
	out := fe.lumaCandBuf[:0]
	defer func() { fe.lumaCandBuf = out[:0] }()
	for _, mode := range fe.sp.lumaModes {
		out = append(out, lumaCand{m: intraMode{mode: mode}})
		if fe.sp.angles && bsize >= spec.BLOCK_8X8 && isDirectional(mode) {
			for _, d := range []int{-1, 1, -2, 2, -3, 3} {
				out = append(out, lumaCand{m: intraMode{mode: mode, angleDelta: d}})
			}
		}
	}
	if fe.sp.filterIntra && fe.seq.filterIntra && max(blockWidth(bsize), blockHeight(bsize)) <= 32 {
		for fm := 0; fm < 5; fm++ {
			out = append(out, lumaCand{m: intraMode{mode: spec.DC_PRED, useFilterIntra: true, filterIntraMode: fm}})
		}
	}
	if fe.sp.modePrune > 0 && len(out) > fe.sp.modePrune {
		out = fe.pruneLuma(g, bsize, out, depth)
	}
	return out
}

func (fe *frameEnc[P]) setTxTypes(x4, y4, txSz, txType int) {
	w4 := int(spec.Tx_Width[txSz]) >> 2
	h4 := int(spec.Tx_Height[txSz]) >> 2
	for j := 0; j < h4 && y4+j < fe.miRows; j++ {
		row := fe.txTypes[(y4+j)*fe.miCols:]
		for i := 0; i < w4 && x4+i < fe.miCols; i++ {
			row[x4+i] = uint8(txType)
		}
	}
}

// applySpeedOverrides applies "key=value,..." speed feature overrides
// (GAV1N_SP / GAV1N_SPI debugging knobs).
func applySpeedOverrides(s *speedCfg, v string) {
	if v == "" {
		return
	}
	for _, kv := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(kv, "=")
		n, _ := strconv.Atoi(val)
		switch k {
		case "nokeytpl":
			s.noKeyTPL = n != 0
		case "notf":
			s.noTF = n != 0
		case "notpl":
			s.noTPL = n != 0
		case "tfstr":
			s.tfStrength = n
		case "tfframes":
			s.tfFrames = n
		case "tflayer":
			s.tfLayer = n
		case "framethreads":
			s.frameThreads = n
		case "vprd":
			s.vpRD = n
		case "varpart":
			s.varPart = n != 0
		case "nrefs":
			s.nRefs = n
		case "interpfilter":
			s.interp = n
		case "tplscale":
			s.tplScale = n
		case "keytplscale":
			s.keyTPLScale = n
		case "lamleaf":
			s.lambdaLeafPct = n
		case "lamanchor":
			s.lambdaAnchorPct = n
		case "gmtrans":
			s.gmTrans = n != 0
		case "primaryref":
			s.primaryRef = n
		case "tpldq":
			s.tplDQ = n
		case "tplrd":
			s.tplRD = n
		case "tplpast":
			s.tplPast = n
		case "rect":
			s.rect = n != 0
		case "txtypes":
			s.txTypes = n
		case "prune":
			s.modePrune = n
		case "txdepth":
			s.txDepth = n
		case "minb":
			s.minBsize = n
		case "uvall":
			s.uvModes = append(append([]int(nil), allYModes...), spec.UV_CFL_PRED)
		case "subpel":
			s.subpelSteps = n
		case "me":
			s.meRange = n
		case "intertx":
			s.interTxSplit = n
		case "intraprune":
			s.intraPrune = n != 0
		case "rectprune":
			s.rectPrune = n != 0
		case "skipsplit":
			s.skipSplitIfSkip = n != 0
		case "fastprune":
			s.fastPrune = n != 0
		case "txkeep":
			s.txKeep = n
		case "complast":
			s.compoundLastOnly = n != 0
		case "comptypes":
			s.compTypes = n != 0
		case "comppercand":
			s.compPerCand = n != 0
		case "interintra":
			s.interIntra = n != 0
		case "interp":
			s.interpSearch = n != 0
		case "latetx":
			s.lateTxType = n != 0
		case "late":
			s.lateSubpel = n != 0
		case "fullrd":
			s.interFullRD = n
		case "prunetx":
			s.pruneTxZero = n != 0
		case "ifasttx":
			s.intraFastTx = n != 0
		case "ifastkeep":
			s.intraFastKeep = n
		case "itxest":
			s.intraTxEst = n
		case "idepthbest":
			s.intraDepthBest = n
		case "lumaratio":
			s.lumaPruneRatio = n
		case "uvprune":
			s.uvPrune = n
		case "lr":
			s.noLR = n == 0
		case "obmc":
			s.obmc = n != 0
		case "lwarp":
			s.localWarp = n != 0
		case "candratio":
			s.candRatio = n
		case "interpprune":
			s.interpPrunePct = n
		case "refprune":
			s.refPrunePct = n
		case "rectmindiv":
			s.rectMinDiv = n
		case "rectsplitpct":
			s.rectSplitPct = n
		case "intraprunepct":
			s.intraPrunePct = n
		case "rectmotion":
			s.rectMotionPct = n
		case "rectmotionmax":
			s.rectMotionMax = n
		case "rdbreak":
			s.rdBreak = n
		case "skipres":
			s.skipResDiv = n
		case "fullrdsmall":
			s.fullRDSmall = n
		case "interpmin":
			s.interpMinPix = n
		case "txlargest":
			s.txModeLargest = n != 0
		case "reducedtx":
			s.reducedTxSet = n != 0
		case "dualfilter":
			s.dualFilterSearch = n != 0
		case "porder":
			s.partOrder = n != 0
		case "rect8":
			s.rect8 = n
		case "rectsplit":
			s.rectAfterSplit = n
		case "skipsplitdiv":
			s.skipSplitDiv = n
		case "skipsplitmax":
			s.skipSplitMax = n
		case "angles":
			s.angles = n != 0
		}
	}
}
