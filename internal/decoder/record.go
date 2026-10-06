package decoder

import (
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/spec"
)

// Two-pass decoding: the parse pass records, for every block, the mode
// information needed for reconstruction plus the dequantized coefficients of
// each transform block. The reconstruction pass replays the records. AV1
// parsing never depends on reconstructed pixels, so the passes can run on
// different goroutines (and overlap across frames).

type reconBlock struct {
	miRow, miCol   int32
	miSize         uint8
	bw4, bh4       uint8
	hasChroma      bool
	availU, availL bool
	availUChroma   bool
	availLChroma   bool
	skip           bool
	lossless       bool
	isInter        bool
	useIntrabc     bool
	useFilterIntra bool
	interintra     bool
	wedgeInter     bool
	localValid     bool
	yMode, uvMode  uint8
	angleDeltaY    int8
	angleDeltaUV   int8
	cflAlphaU      int8
	cflAlphaV      int8
	filterIntraMd  uint8
	paletteSizeY   uint8
	paletteSizeUV  uint8
	motionMode     uint8
	interintraMode uint8
	wedgeIndex     uint8
	wedgeSign      uint8
	maskType       uint8
	compoundType   uint8
	txSize         uint8
	segmentID      uint8
	refFrame       [2]int8
	interpFilter   [2]uint8
	mv             [2]Mv
	tx0, tx1       int32
	pal            int32 // index into palettes, -1 if none
	warp           int32 // index into warps, -1 if none
}

type txRecord struct {
	startX, startY int32
	x, y           int16
	eob            int16
	plane          uint8
	txSz           uint8
	txType         uint8
	c0, c1         int32
}

type coefEntry struct {
	pos uint16
	v   int32
}

type sbRecord struct {
	r, c       int32
	blk0, blk1 int32
}

type paletteRecord struct {
	colorsY, colorsU, colorsV [8]uint16
	mapY, mapUV               [64 * 64]uint8
}

// tileRecord holds the parse output of one tile.
type tileRecord struct {
	sbs      []sbRecord
	blocks   []reconBlock
	txs      []txRecord
	coefs    []coefEntry
	palettes []paletteRecord
	warps    [][6]int
}

func (r *tileRecord) reset() {
	r.sbs = r.sbs[:0]
	r.blocks = r.blocks[:0]
	r.txs = r.txs[:0]
	r.coefs = r.coefs[:0]
	r.palettes = r.palettes[:0]
	r.warps = r.warps[:0]
}

func (r *tileRecord) beginSB(row, col int) {
	n := int32(len(r.blocks))
	r.sbs = append(r.sbs, sbRecord{r: int32(row), c: int32(col), blk0: n, blk1: n})
}

// recordBlock stores the reconstruction inputs of the block in t.b.
func (t *tileState) recordBlock() {
	b := &t.b
	rec := t.rec
	rb := reconBlock{
		miRow: int32(b.miRow), miCol: int32(b.miCol), miSize: uint8(b.miSize),
		bw4: uint8(b.bw4), bh4: uint8(b.bh4), hasChroma: b.hasChroma,
		availU: b.availU, availL: b.availL, availUChroma: b.availUChroma, availLChroma: b.availLChroma,
		skip: b.skip, lossless: b.lossless, isInter: b.isInter, useIntrabc: b.useIntrabc,
		useFilterIntra: b.useFilterIntra, interintra: b.interintra, wedgeInter: b.wedgeInterintra,
		yMode: uint8(b.yMode), uvMode: uint8(b.uvMode),
		angleDeltaY: int8(b.angleDeltaY), angleDeltaUV: int8(b.angleDeltaUV),
		cflAlphaU: int8(b.cflAlphaU), cflAlphaV: int8(b.cflAlphaV),
		filterIntraMd: uint8(b.filterIntraMode), paletteSizeY: uint8(b.paletteSizeY),
		paletteSizeUV: uint8(b.paletteSizeUV), motionMode: uint8(b.motionMode),
		interintraMode: uint8(b.interintraMode), wedgeIndex: uint8(b.wedgeIndex),
		wedgeSign: uint8(b.wedgeSign), maskType: uint8(b.maskType),
		compoundType: uint8(b.compoundType), txSize: uint8(b.txSize), segmentID: uint8(b.segmentID),
		refFrame:     [2]int8{int8(b.refFrame[0]), int8(b.refFrame[1])},
		interpFilter: [2]uint8{uint8(b.interpFilter[0]), uint8(b.interpFilter[1])},
		mv:           b.mv,
		pal:          -1, warp: -1,
	}
	if b.paletteSizeY > 0 || b.paletteSizeUV > 0 {
		rb.pal = int32(len(rec.palettes))
		rec.palettes = append(rec.palettes, paletteRecord{
			colorsY: b.paletteColorsY, colorsU: b.paletteColorsU, colorsV: b.paletteColorsV,
			mapY: t.pal.colorMapY, mapUV: t.pal.colorMapUV,
		})
	}
	if b.isInter && b.motionMode == spec.LOCALWARP {
		params, valid := mc.WarpEstimation(b.candList[:b.numSamples], int(b.mv[0][0]), int(b.mv[0][1]),
			b.miRow, b.miCol, b.bw4, b.bh4)
		if valid {
			_, valid = mc.SetupShear(&params)
		}
		rb.localValid = valid
		rb.warp = int32(len(rec.warps))
		rec.warps = append(rec.warps, params)
	}
	n := int32(len(rec.txs))
	rb.tx0, rb.tx1 = n, n
	rec.blocks = append(rec.blocks, rb)
	rec.sbs[len(rec.sbs)-1].blk1 = int32(len(rec.blocks))
}

// recordTx stores one transform block; the nonzero coefficients are moved
// out of t.dequant (which is left zeroed).
func (t *tileState) recordTx(plane, startX, startY, txSz, x, y, eob, txType int, c0 int32) {
	rec := t.rec
	rec.txs = append(rec.txs, txRecord{
		startX: int32(startX), startY: int32(startY), x: int16(x), y: int16(y), eob: int16(eob),
		plane: uint8(plane), txSz: uint8(txSz), txType: uint8(txType), c0: c0, c1: int32(len(rec.coefs)),
	})
	rec.blocks[len(rec.blocks)-1].tx1 = int32(len(rec.txs))
}

// restoreBlock loads a record into t.b for reconstruction.
func (t *tileState) restoreBlock(rb *reconBlock) {
	b := &t.b
	b.miRow, b.miCol, b.miSize = int(rb.miRow), int(rb.miCol), int(rb.miSize)
	b.bw4, b.bh4, b.hasChroma = int(rb.bw4), int(rb.bh4), rb.hasChroma
	b.availU, b.availL, b.availUChroma, b.availLChroma = rb.availU, rb.availL, rb.availUChroma, rb.availLChroma
	b.skip, b.lossless, b.isInter, b.useIntrabc = rb.skip, rb.lossless, rb.isInter, rb.useIntrabc
	b.useFilterIntra, b.interintra, b.wedgeInterintra = rb.useFilterIntra, rb.interintra, rb.wedgeInter
	b.yMode, b.uvMode = int(rb.yMode), int(rb.uvMode)
	b.angleDeltaY, b.angleDeltaUV = int(rb.angleDeltaY), int(rb.angleDeltaUV)
	b.cflAlphaU, b.cflAlphaV = int(rb.cflAlphaU), int(rb.cflAlphaV)
	b.filterIntraMode = int(rb.filterIntraMd)
	b.paletteSizeY, b.paletteSizeUV = int(rb.paletteSizeY), int(rb.paletteSizeUV)
	b.motionMode, b.interintraMode = int(rb.motionMode), int(rb.interintraMode)
	b.wedgeIndex, b.wedgeSign, b.maskType = int(rb.wedgeIndex), int(rb.wedgeSign), int(rb.maskType)
	b.compoundType, b.txSize, b.segmentID = int(rb.compoundType), int(rb.txSize), int(rb.segmentID)
	b.refFrame = [2]int{int(rb.refFrame[0]), int(rb.refFrame[1])}
	b.interpFilter = [2]int{int(rb.interpFilter[0]), int(rb.interpFilter[1])}
	b.mv = rb.mv
	b.warpPrecomputed = false
	if rb.pal >= 0 {
		p := &t.rec.palettes[rb.pal]
		b.paletteColorsY, b.paletteColorsU, b.paletteColorsV = p.colorsY, p.colorsU, p.colorsV
		t.pal.colorMapY = p.mapY
		t.pal.colorMapUV = p.mapUV
	}
	if rb.warp >= 0 {
		b.localWarpParams = t.rec.warps[rb.warp]
		b.localValid = rb.localValid
		b.warpPrecomputed = true
	}
}

// reconSBRow reconstructs the superblocks of the tile in MI row r from the
// tile record.
func (t *tileState) reconSBRow(r int) {
	rec := t.rec
	sb4 := 16
	if t.seq.Use128x128 {
		sb4 = 32
	}
	for t.sbCursor < len(rec.sbs) && int(rec.sbs[t.sbCursor].r) == r {
		sb := &rec.sbs[t.sbCursor]
		t.sbCursor++
		t.recon.clearBlockDecoded(t, int(sb.r), int(sb.c), sb4)
		for bi := sb.blk0; bi < sb.blk1; bi++ {
			rb := &rec.blocks[bi]
			t.restoreBlock(rb)
			t.recon.computePrediction(t)
			for ti := rb.tx0; ti < rb.tx1; ti++ {
				tx := &rec.txs[ti]
				t.replayTx(tx)
			}
		}
	}
}

func (t *tileState) replayTx(tx *txRecord) {
	b := &t.b
	plane := int(tx.plane)
	startX, startY := int(tx.startX), int(tx.startY)
	txSz := int(tx.txSz)
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
	}
	stepX := int(spec.Tx_Width[txSz]) >> spec.MI_SIZE_LOG2
	stepY := int(spec.Tx_Height[txSz]) >> spec.MI_SIZE_LOG2
	if !b.isInter {
		t.recon.predictTx(t, plane, startX, startY, txSz, int(tx.x), int(tx.y))
		if plane == 0 {
			b.maxLumaW = startX + stepX*4
			b.maxLumaH = startY + stepY*4
		}
	}
	if tx.eob > 0 {
		dq := t.dequant[:]
		for _, c := range t.rec.coefs[tx.c0:tx.c1] {
			dq[c.pos] = c.v
		}
		t.recon.reconstruct(t, plane, startX, startY, txSz, int(tx.txType), int(tx.eob))
	}
	sbMask := 15
	if t.seq.Use128x128 {
		sbMask = 31
	}
	row := (startY << uint(subY)) >> spec.MI_SIZE_LOG2
	col := (startX << uint(subX)) >> spec.MI_SIZE_LOG2
	t.recon.markDecoded(t, plane, (row&sbMask)>>uint(subY), (col&sbMask)>>uint(subX), stepX, stepY)
}
