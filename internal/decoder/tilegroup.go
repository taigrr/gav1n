package decoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// frameState holds per-frame arrays used during tile decoding and post
// filtering.
type frameState struct {
	cdefIdx    []int8 // per 64x64 block: [(row>>4)*cdefStride + (col>>4)]
	cdefStride int

	txTypes  []uint8 // per luma 4x4
	lfTxSize [3][]uint8
	lfStride [3]int

	lrType     [3][]uint8
	lrWiener   [3][][2][3]int8
	lrSgrSet   [3][]uint8
	lrSgrXqd   [3][][2]int8
	lrUnitRows [3]int
	lrUnitCols [3]int

	prevSegmentIDs []uint8
}

func (d *Decoder) allocFrameState() {
	fh := &d.fh
	fs := &d.fs
	n := fh.MiRows * fh.MiCols
	fs.cdefStride = (fh.MiCols + 15) >> 4
	fs.cdefIdx = resize(fs.cdefIdx, fs.cdefStride*((fh.MiRows+15)>>4))
	fs.txTypes = resize(fs.txTypes, n)
	for p := 0; p < d.seq.NumPlanes; p++ {
		fs.lfStride[p] = fh.MiCols
		fs.lfTxSize[p] = resize(fs.lfTxSize[p], n)
		if fh.FrameRestorationType[p] != spec.RESTORE_NONE {
			subX, subY := 0, 0
			if p > 0 {
				subX, subY = d.seq.SubsamplingX, d.seq.SubsamplingY
			}
			unit := fh.LoopRestorationSize[p]
			rows := countUnitsInFrame(unit, round2(fh.FrameHeight, subY))
			cols := countUnitsInFrame(unit, round2(fh.UpscaledWidth, subX))
			fs.lrUnitRows[p], fs.lrUnitCols[p] = rows, cols
			fs.lrType[p] = resize(fs.lrType[p], rows*cols)
			fs.lrWiener[p] = resize(fs.lrWiener[p], rows*cols)
			fs.lrSgrSet[p] = resize(fs.lrSgrSet[p], rows*cols)
			fs.lrSgrXqd[p] = resize(fs.lrSgrXqd[p], rows*cols)
		}
	}
}

func resize[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	s = s[:n]
	clear(s)
	return s
}

func round2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << uint(n-1))) >> uint(n)
}

func countUnitsInFrame(unitSize, frameSize int) int {
	return max((frameSize+(unitSize>>1))/unitSize, 1)
}

// startFrame prepares decoding of a new frame after its header was parsed.
// allocCur allocates the frame and per-frame state, which depend only on
// the frame header; runFrame calls it before waiting for the references.
func (d *Decoder) allocCur() error {
	fh := &d.fh
	seq := d.seq
	if seq.BitDepth != 8 && seq.BitDepth != 10 && seq.BitDepth != 12 {
		return ErrUnsupported
	}
	d.curAllocated = true
	d.cur = d.allocFrame(fh.UpscaledWidth, fh.FrameHeight, seq.BitDepth, seq.SubsamplingX, seq.SubsamplingY, seq.NumPlanes)
	d.cur.MI.alloc(fh.MiRows, fh.MiCols)
	d.cur.RenderW, d.cur.RenderH = fh.RenderWidth, fh.RenderHeight
	d.cur.FrameType = fh.FrameType
	d.cur.ShowableFrame = fh.ShowableFrame
	d.cur.FilmGrain = fh.FilmGrain
	d.allocFrameState()
	return nil
}

func (d *Decoder) startFrame() error {
	fh := &d.fh
	if !d.curAllocated {
		if err := d.allocCur(); err != nil {
			return err
		}
	}
	d.curAllocated = false
	// load_previous_segment_ids
	fs := &d.fs
	fs.prevSegmentIDs = resize(fs.prevSegmentIDs, fh.MiRows*fh.MiCols)
	if fh.PrimaryRefFrame != spec.PRIMARY_REF_NONE {
		ref := &d.refs[fh.RefFrameIdx[fh.PrimaryRefFrame]]
		if fh.SegmentationEnabled && ref.miCols == fh.MiCols && ref.miRows == fh.MiRows && ref.mi != nil {
			copy(fs.prevSegmentIDs, ref.mi.SegmentIDs)
		}
	}
	if fh.UseRefFrameMvs {
		if err := d.motionFieldEstimation(d.mfLazy); err != nil {
			return err
		}
	}
	return nil
}

// tileGroupOBU parses a tile group header and queues its tiles on the frame
// in progress; the last tile group launches decoding of the frame.
func (d *Decoder) tileGroupOBU(data []byte, inFrameOBU bool) error {
	w := d.w
	if w == nil {
		return invalidf("tile group without a frame in progress")
	}
	fh := &w.fh
	r := bitio.NewReader(data)
	numTiles := fh.TileCols * fh.TileRows
	startEndPresent := false
	if numTiles > 1 {
		startEndPresent = r.Bool()
	}
	if startEndPresent && inFrameOBU {
		return invalidf("tile_start_and_end_present_flag set in an OBU_FRAME")
	}
	tgStart, tgEnd := 0, numTiles-1
	if numTiles > 1 && startEndPresent {
		bits := fh.TileColsLog2 + fh.TileRowsLog2
		tgStart = r.F(bits)
		tgEnd = r.F(bits)
	}
	r.ByteAlign()
	pos := r.Pos() >> 3
	if tgEnd >= numTiles || tgStart > tgEnd {
		return invalidf("bad tile group range %d..%d", tgStart, tgEnd)
	}
	if tgStart != w.nextTile {
		return invalidf("tg_start %d, expected %d", tgStart, w.nextTile)
	}
	w.nextTile = tgEnd + 1
	buf := d.tileBuf(len(data))
	copy(buf, data)
	for tileNum := tgStart; tileNum <= tgEnd; tileNum++ {
		tileRow := tileNum / fh.TileCols
		tileCol := tileNum % fh.TileCols
		var size int
		if tileNum == tgEnd {
			size = len(buf) - pos
		} else {
			if pos+fh.TileSizeBytes > len(buf) {
				return invalidf("truncated tile size")
			}
			v := 0
			for i := 0; i < fh.TileSizeBytes; i++ {
				v |= int(buf[pos+i]) << (8 * uint(i))
			}
			size = v + 1
			pos += fh.TileSizeBytes
		}
		if size <= 0 || pos+size > len(buf) {
			return invalidf("tile size %d exceeds data", size)
		}
		d.tileJobs = append(d.tileJobs, tileJob{buf[pos : pos+size], tileNum, tileRow, tileCol})
		pos += size
	}
	if tgEnd == numTiles-1 {
		d.seenFrameHeader = false
		d.launchFrame()
	}
	return nil
}

type tileJob struct {
	data                      []byte
	tileNum, tileRow, tileCol int
}

// decodeFrameTiles decodes all tiles of the frame on worker d and runs the
// frame end processes.
func (d *Decoder) decodeFrameTiles(jobs []tileJob) error {
	fh := &d.fh
	if err := d.runTiles(len(jobs), func(t *tileState, i int) error {
		j := jobs[i]
		return d.decodeTile(t, j.data, j.tileNum, j.tileRow, j.tileCol)
	}); err != nil {
		return err
	}
	if !fh.DisableFrameEndUpdateCdf {
		*d.cdf = *d.saved
	}
	return d.decodeFrameWrapup()
}

func (d *Decoder) decodeTile(t *tileState, data []byte, tileNum, tileRow, tileCol int) error {
	d.beginTile(t, data, tileNum, tileRow, tileCol)
	sbSize4 := d.sbSize4()
	for r := t.miRowStart; r < t.miRowEnd; r += sbSize4 {
		if err := t.decodeSBRow(r); err != nil {
			return err
		}
	}
	if !t.sd.TrailingOK() {
		return errTileTrailing
	}
	d.endTile(t)
	return nil
}

// errTileTrailing reports tile data shorter than its symbols need (the
// exit_symbol requirement SymbolMaxBits >= -14, spec 8.2.4).
var errTileTrailing = invalidf("tile data overread or bad trailing bits after the last symbol")

func (d *Decoder) sbSize4() int {
	if d.seq.Use128x128 {
		return 32
	}
	return 16
}

// beginTile initialises t for decoding tile tileNum from data.
func (d *Decoder) beginTile(t *tileState, data []byte, tileNum, tileRow, tileCol int) {
	fh := &d.fh
	t.tileNum = tileNum
	t.miRowStart = fh.MiRowStarts[tileRow]
	t.miRowEnd = fh.MiRowStarts[tileRow+1]
	t.miColStart = fh.MiColStarts[tileCol]
	t.miColEnd = fh.MiColStarts[tileCol+1]
	t.currentQIndex = fh.BaseQIdx
	*t.cdf = *d.cdf
	t.sd.Init(data, fh.DisableCdfUpdate)
	t.clearAboveContext()
	t.deltaLF = [spec.FRAME_LF_COUNT]int{}
	for p := 0; p < d.seq.NumPlanes; p++ {
		for pass := 0; pass < 2; pass++ {
			t.refSgrXqd[p][pass] = int(spec.Sgrproj_Xqd_Mid[pass])
			for i := 0; i < spec.WIENER_COEFFS; i++ {
				t.refLrWiener[p][pass][i] = int(spec.Wiener_Taps_Mid[i])
			}
		}
	}
}

// decodeSBRow decodes the superblock row starting at MI row r of the tile.
func (t *tileState) decodeSBRow(r int) error {
	fh := t.fh
	sbSize := spec.BLOCK_64X64
	if t.seq.Use128x128 {
		sbSize = spec.BLOCK_128X128
	}
	sbSize4 := int(spec.Num_4x4_Blocks_Wide[sbSize])
	t.clearLeftContext()
	for c := t.miColStart; c < t.miColEnd; c += sbSize4 {
		t.readDeltas = fh.DeltaQPresent
		t.clearCdef(r, c)
		if t.rec != nil {
			t.rec.beginSB(r, c)
		} else {
			t.recon.clearBlockDecoded(t, r, c, sbSize4)
		}
		t.readLR(r, c, sbSize)
		if err := t.decodePartition(r, c, sbSize); err != nil {
			return err
		}
	}
	return nil
}

// endTile saves the context-tile CDFs.
func (d *Decoder) endTile(t *tileState) {
	fh := &d.fh
	if !fh.DisableFrameEndUpdateCdf && t.tileNum == fh.ContextUpdateTileID {
		*d.saved = *t.cdf
	}
}

func (t *tileState) clearAboveContext() {
	cols := t.fh.MiCols + 32
	for p := 0; p < 3; p++ {
		t.aboveLevelCtx[p] = resize(t.aboveLevelCtx[p], cols)
		t.aboveDcCtx[p] = resize(t.aboveDcCtx[p], cols)
	}
	t.aboveSegPred = resize(t.aboveSegPred, cols)
	for p := 0; p < 2; p++ {
		t.abovePalette[p] = resize(t.abovePalette[p], cols)
	}
}

func (t *tileState) clearLeftContext() {
	rows := t.fh.MiRows + 32
	for p := 0; p < 3; p++ {
		t.leftLevelCtx[p] = resize(t.leftLevelCtx[p], rows)
		t.leftDcCtx[p] = resize(t.leftDcCtx[p], rows)
	}
	t.leftSegPred = resize(t.leftSegPred, rows)
	for p := 0; p < 2; p++ {
		t.leftPalette[p] = resize(t.leftPalette[p], rows)
	}
}

func (t *tileState) clearCdef(r, c int) {
	fs := &t.d.fs
	fs.cdefIdx[(r>>4)*fs.cdefStride+(c>>4)] = -1
	if t.seq.Use128x128 {
		if c+16 < t.fh.MiCols {
			fs.cdefIdx[(r>>4)*fs.cdefStride+(c>>4)+1] = -1
		}
		if r+16 < t.fh.MiRows {
			fs.cdefIdx[((r>>4)+1)*fs.cdefStride+(c>>4)] = -1
			if c+16 < t.fh.MiCols {
				fs.cdefIdx[((r>>4)+1)*fs.cdefStride+(c>>4)+1] = -1
			}
		}
	}
}

func (t *tileState) readCdef() {
	b := &t.b
	fh := t.fh
	if b.skip || fh.CodedLossless || !t.seq.EnableCdef || fh.AllowIntrabc {
		return
	}
	fs := &t.d.fs
	r := b.miRow &^ 15
	c := b.miCol &^ 15
	idx := (r>>4)*fs.cdefStride + (c >> 4)
	if fs.cdefIdx[idx] == -1 {
		v := int8(t.lit(fh.CdefBits))
		fs.cdefIdx[idx] = v
		w4, h4 := b.bw4, b.bh4
		for i := r; i < r+h4; i += 16 {
			for j := c; j < c+w4; j += 16 {
				if i < fh.MiRows && j < fh.MiCols {
					fs.cdefIdx[(i>>4)*fs.cdefStride+(j>>4)] = v
				}
			}
		}
	}
}

func (t *tileState) readLR(r, c, bSize int) {
	fh := t.fh
	if fh.AllowIntrabc {
		return
	}
	w := int(spec.Num_4x4_Blocks_Wide[bSize])
	h := int(spec.Num_4x4_Blocks_High[bSize])
	fs := &t.d.fs
	for plane := 0; plane < t.seq.NumPlanes; plane++ {
		if fh.FrameRestorationType[plane] == spec.RESTORE_NONE {
			continue
		}
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = t.seq.SubsamplingX, t.seq.SubsamplingY
		}
		unitSize := fh.LoopRestorationSize[plane]
		unitRows := fs.lrUnitRows[plane]
		unitCols := fs.lrUnitCols[plane]
		unitRowStart := (r*(spec.MI_SIZE>>uint(subY)) + unitSize - 1) / unitSize
		unitRowEnd := min(unitRows, ((r+h)*(spec.MI_SIZE>>uint(subY))+unitSize-1)/unitSize)
		var num, den int
		if fh.UseSuperres {
			num = (spec.MI_SIZE >> uint(subX)) * fh.SuperresDenom
			den = unitSize * spec.SUPERRES_NUM
		} else {
			num = spec.MI_SIZE >> uint(subX)
			den = unitSize
		}
		unitColStart := (c*num + den - 1) / den
		unitColEnd := min(unitCols, ((c+w)*num+den-1)/den)
		for ur := unitRowStart; ur < unitRowEnd; ur++ {
			for uc := unitColStart; uc < unitColEnd; uc++ {
				t.readLRUnit(plane, ur*unitCols+uc)
			}
		}
	}
}

func (t *tileState) readLRUnit(plane, idx int) {
	fh := t.fh
	fs := &t.d.fs
	var rt int
	switch fh.FrameRestorationType[plane] {
	case spec.RESTORE_WIENER:
		if t.sym(t.cdf.UseWiener[:]) != 0 {
			rt = spec.RESTORE_WIENER
		}
	case spec.RESTORE_SGRPROJ:
		if t.sym(t.cdf.UseSgrproj[:]) != 0 {
			rt = spec.RESTORE_SGRPROJ
		}
	default:
		rt = t.sym(t.cdf.RestorationType[:])
	}
	fs.lrType[plane][idx] = uint8(rt)
	switch rt {
	case spec.RESTORE_WIENER:
		for pass := 0; pass < 2; pass++ {
			first := 0
			if plane > 0 {
				first = 1
				fs.lrWiener[plane][idx][pass][0] = 0
			}
			for j := first; j < 3; j++ {
				mn := int(spec.Wiener_Taps_Min[j])
				mx := int(spec.Wiener_Taps_Max[j])
				k := int(spec.Wiener_Taps_K[j])
				v := t.decodeSignedSubexpWithRefBool(mn, mx+1, k, t.refLrWiener[plane][pass][j])
				fs.lrWiener[plane][idx][pass][j] = int8(v)
				t.refLrWiener[plane][pass][j] = v
			}
		}
	case spec.RESTORE_SGRPROJ:
		set := t.lit(spec.SGRPROJ_PARAMS_BITS)
		fs.lrSgrSet[plane][idx] = uint8(set)
		for i := 0; i < 2; i++ {
			radius := spec.Sgr_Params[set][i*2]
			mn := int(spec.Sgrproj_Xqd_Min[i])
			mx := int(spec.Sgrproj_Xqd_Max[i])
			v := 0
			if radius != 0 {
				v = t.decodeSignedSubexpWithRefBool(mn, mx+1, spec.SGRPROJ_PRJ_SUBEXP_K, t.refSgrXqd[plane][i])
			} else if i == 1 {
				v = clip3(mn, mx, (1<<spec.SGRPROJ_PRJ_BITS)-t.refSgrXqd[plane][0])
			}
			fs.lrSgrXqd[plane][idx][i] = int8(v)
			t.refSgrXqd[plane][i] = v
		}
	}
}

func (t *tileState) decodeSignedSubexpWithRefBool(low, high, k, r int) int {
	mx := high - low
	rr := r - low
	v := t.decodeSubexpBool(mx, k)
	var x int
	if (rr << 1) <= mx {
		x = inverseRecenter(rr, v)
	} else {
		x = mx - 1 - inverseRecenter(mx-1-rr, v)
	}
	return x + low
}

func (t *tileState) decodeSubexpBool(numSyms, k int) int {
	i, mk := 0, 0
	for {
		b2 := k
		if i != 0 {
			b2 = k + i - 1
		}
		a := 1 << uint(b2)
		if numSyms <= mk+3*a {
			return t.ns(numSyms-mk) + mk
		}
		if t.lit(1) != 0 {
			i++
			mk += a
		} else {
			return t.lit(b2) + mk
		}
	}
}
