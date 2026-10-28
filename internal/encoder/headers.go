package encoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// OBU types.
const (
	obuSequenceHeader    = 1
	obuTemporalDelimiter = 2
	obuFrameHeader       = 3
	obuTileGroup         = 4
	obuFrame             = 6
)

const allFrames = (1 << spec.NUM_REF_FRAMES) - 1

// seqParams is the subset of sequence_header_obu the encoder emits.
type seqParams struct {
	profile        int
	levelIdx       int
	width, height  int
	widthBits      int
	heightBits     int
	use128         bool
	filterIntra    bool
	intraEdge      bool
	interIntra     bool
	masked         bool
	warped         bool
	dualFilter     bool
	orderHint      bool
	jntComp        bool
	refFrameMvs    bool
	orderHintBits  int
	superres       bool
	cdef           bool
	restoration    bool
	bitDepth       int
	mono           bool
	subX, subY     int
	colorRange     int
	separateUVDQ   bool
	numPlanes      int
	colorDescribed bool
	primaries      int
	transfer       int
	matrix         int
	samplePos      int
	opIdc          []int // operating_point_idc per operating point
	frameIDs       bool  // frame_id_numbers_present_flag
	// seq_force_screen_content_tools / seq_force_integer_mv: 0 SELECT
	// (signalled per frame), 1 forced on, 2 forced off
	forceSC, forceIntMv int
	tier                int  // seq_tier of every operating point
	timing              bool // timing_info_present_flag
	unitsPerTick        int  // num_units_in_display_tick
	timeScale           int
	decoderModel        bool // decoder_model_info_present_flag
	displayDelay        int  // initial_display_delay_minus_1 + 1 (0 = not signalled)
	seqExt
}

func bitsFor(v int) int {
	n := 1
	for (1 << uint(n)) < v {
		n++
	}
	return n
}

func writeOBU(dst []byte, obuType int, payload []byte) []byte {
	dst = append(dst, byte(obuType<<3|0x02))
	dst = bitio.AppendLEB128(dst, uint64(len(payload)), 1)
	return append(dst, payload...)
}

func (s *seqParams) write() []byte {
	w := bitio.NewWriter()
	w.F(s.profile, 3)
	w.Bool(s.stillPicture)
	w.Bool(s.reducedStill)
	if s.reducedStill {
		w.F(s.levelIdx, 5)
	} else {
		w.Bool(s.timing)
		if s.timing {
			w.F(s.unitsPerTick, 32)
			w.F(s.timeScale, 32)
			w.Bit(1)  // equal_picture_interval
			w.UVLC(0) // num_ticks_per_picture_minus_1
			w.Bool(s.decoderModel)
			if s.decoderModel {
				w.F(decBufDelayBits-1, 5)
				w.F(s.unitsPerTick, 32) // num_units_in_decoding_tick
				w.F(decRemovalBits-1, 5)
				w.F(decPresentBits-1, 5)
			}
		}
		w.Bool(s.displayDelay > 0)
		ops := s.opIdc
		if len(ops) == 0 {
			ops = []int{0}
		}
		w.F(len(ops)-1, 5) // operating_points_cnt_minus_1
		for _, idc := range ops {
			w.F(idc, 12)
			w.F(s.levelIdx, 5)
			if s.levelIdx > 7 {
				w.F(s.tier, 1)
			}
			if s.decoderModel {
				w.Bit(1) // decoder_model_present_for_this_op
				w.F(decBufferDelay, decBufDelayBits)
				w.F(encBufferDelay, decBufDelayBits)
				w.Bit(0) // low_delay_mode_flag
			}
			if s.displayDelay > 0 {
				w.Bit(1) // initial_display_delay_present_for_this_op
				w.F(s.displayDelay-1, 4)
			}
		}
	}
	w.F(s.widthBits-1, 4)
	w.F(s.heightBits-1, 4)
	w.F(s.width-1, s.widthBits)
	w.F(s.height-1, s.heightBits)
	if !s.reducedStill {
		w.Bool(s.frameIDs) // frame_id_numbers_present_flag
		if s.frameIDs {
			w.F(frameIDDeltaBits-2, 4) // delta_frame_id_length_minus_2
			w.F(frameIDBits-frameIDDeltaBits-1, 3)
		}
	}
	w.Bool(s.use128)
	w.Bool(s.filterIntra)
	w.Bool(s.intraEdge)
	if !s.reducedStill {
		w.Bool(s.interIntra)
		w.Bool(s.masked)
		w.Bool(s.warped)
		w.Bool(s.dualFilter)
		w.Bool(s.orderHint)
		if s.orderHint {
			w.Bool(s.jntComp)
			w.Bool(s.refFrameMvs)
		}
		w.Bool(s.forceSC == 0) // seq_choose_screen_content_tools
		if s.forceSC != 0 {
			w.Bool(s.forceSC == 1) // seq_force_screen_content_tools
		}
		if s.forceSC != 2 {
			w.Bool(s.forceIntMv == 0) // seq_choose_integer_mv
			if s.forceIntMv != 0 {
				w.Bool(s.forceIntMv == 1) // seq_force_integer_mv
			}
		}
		if s.orderHint {
			w.F(s.orderHintBits-1, 3)
		}
	}
	w.Bool(s.superres)
	w.Bool(s.cdef)
	w.Bool(s.restoration)
	// color_config
	w.Bool(s.bitDepth > 8)
	if s.profile == 2 && s.bitDepth > 8 {
		w.Bool(s.bitDepth == 12)
	}
	if s.profile != 1 {
		w.Bool(s.mono)
	}
	w.Bool(s.colorDescribed)
	if s.colorDescribed {
		w.F(s.primaries, 8)
		w.F(s.transfer, 8)
		w.F(s.matrix, 8)
	}
	if s.mono {
		w.F(s.colorRange, 1)
	} else {
		srgb := s.colorDescribed && s.primaries == 1 && s.transfer == 13 && s.matrix == 0
		if !srgb {
			w.F(s.colorRange, 1)
			if s.profile == 2 && s.bitDepth == 12 {
				w.F(s.subX, 1)
				if s.subX != 0 {
					w.F(s.subY, 1)
				}
			}
			if s.subX != 0 && s.subY != 0 {
				w.F(s.samplePos, 2)
			}
		}
		w.Bool(s.separateUVDQ)
	}
	w.Bool(s.filmGrain) // film_grain_params_present
	w.TrailingBits()
	return w.Bytes()
}

// frameParams carries everything the frame header writer needs.
type frameParams struct {
	// explicit tile sizes in superblocks (non-uniform tile spacing)
	tileWidthsSB, tileHeightsSB []int
	uniform                     bool
	tileSizesSB                 [2][]int // laid out sizes (cols, rows)
	tileMaxSB, tileFrameSB      [2]int
	tileGroups                  int      // tile group OBUs per frame (0/1 = one OBU_FRAME)
	tgs                         [][]byte // tile group payloads when tileGroups > 1
	frameID                     int      // current_frame_id
	tid, sid                    int      // temporal / spatial layer
	removalTime                 int      // buffer_removal_time (decoding ticks since the key frame)
	refIDDelta                  [spec.REFS_PER_FRAME]int
	lst                         bool     // large scale tile camera frame (lst.go)
	lstTiles                    [][]byte // coded tile data of a camera frame, raster order
	frameType                   int
	showFrame                   bool
	showable                    bool
	errorRes                    bool
	disableCDFUpd               bool
	orderHint                   int
	primaryRef                  int
	refreshFlags                int
	refFrameIdx                 [spec.REFS_PER_FRAME]int
	refOrderHint                [spec.NUM_REF_FRAMES]int
	highPrecMv                  bool
	allowSC                     bool // allow_screen_content_tools
	interpFilter                int  // spec.SWITCHABLE or a fixed filter
	motionSwitch                bool
	useRefMvs                   bool
	disableEndUpd               bool
	tileColsLog2                int
	tileRowsLog2                int
	tileSizeBytes               int
	ctxUpdateTile               int
	baseQIdx                    int
	dqYDc                       int
	dqUDc, dqUAc                int
	dqVDc, dqVAc                int
	lfLevel                     [4]int
	lfSharpness                 int
	lfDeltaEnabled              bool
	lfDeltaUpdate               bool
	lfRefDeltas                 [spec.TOTAL_REFS_PER_FRAME]int
	lfModeDeltas                [2]int
	cdefDamping                 int
	cdefBits                    int
	cdefY                       [8][2]int
	cdefUV                      [8][2]int
	txModeSelect                bool
	referenceSel                bool
	skipModePres                bool
	refHints                    [spec.REFS_PER_FRAME]int
	skipModeFrame               [2]int
	allowWarped                 bool
	gm                          gmParams                          // global motion of this frame
	gmPrev                      [spec.TOTAL_REFS_PER_FRAME][6]int // PrevGmParams
	reducedTxSet                bool
	lrType                      [3]int // frame restoration type, coded form (lr_type)
	lrUnitShift                 int
	lrUVShift                   int
	activeRefs                  []int
	lambdaPct                   int                      // lambda scale in percent (0 = 100)
	refPics                     [spec.NUM_REF_FRAMES]any // reference handles (*refPic[P])
	outRef                      any                      // handle produced by this frame (nil if no refresh)
	aq                          *aqFrame                 // segmentation / delta q / qm (segment.go)
	aqp                         aqPlan
	frameExt

	// derived
	miCols, miRows int
	frameIsIntra   bool
	codedLossless  bool
	tileCols       int
	tileRows       int
	miColStarts    []int
	miRowStarts    []int
}

func writeDeltaQ(w *bitio.Writer, v int) {
	if v == 0 {
		w.Bit(0)
		return
	}
	w.Bit(1)
	w.SU(v, 7)
}

// tileLayout computes tile starts from the log2 counts (uniform spacing).
func (f *frameParams) tileLayout(s *seqParams) (minCols, maxCols, minRows, maxRows int) {
	sbShift := 4
	if s.use128 {
		sbShift = 5
	}
	sbCols := (f.miCols + (1 << uint(sbShift)) - 1) >> uint(sbShift)
	sbRows := (f.miRows + (1 << uint(sbShift)) - 1) >> uint(sbShift)
	sbSize := sbShift + 2
	maxTileWidthSb := spec.MAX_TILE_WIDTH >> uint(sbSize)
	maxTileAreaSb := spec.MAX_TILE_AREA >> uint(2*sbSize)
	minCols = tileLog2(maxTileWidthSb, sbCols)
	maxCols = tileLog2(1, min(sbCols, spec.MAX_TILE_COLS))
	maxRows = tileLog2(1, min(sbRows, spec.MAX_TILE_ROWS))
	minLog2Tiles := max(minCols, tileLog2(maxTileAreaSb, sbRows*sbCols))
	if len(f.tileWidthsSB) > 0 || len(f.tileHeightsSB) > 0 {
		f.nonUniformLayout(sbShift, sbCols, sbRows, maxTileWidthSb, minLog2Tiles)
		return
	}
	f.tileColsLog2 = min(max(f.tileColsLog2, minCols), maxCols)
	minRows = max(minLog2Tiles-f.tileColsLog2, 0)
	f.tileRowsLog2 = min(max(f.tileRowsLog2, minRows), maxRows)
	tw := (sbCols + (1 << uint(f.tileColsLog2)) - 1) >> uint(f.tileColsLog2)
	f.miColStarts = f.miColStarts[:0]
	for start := 0; start < sbCols; start += tw {
		f.miColStarts = append(f.miColStarts, start<<uint(sbShift))
	}
	f.tileCols = len(f.miColStarts)
	f.miColStarts = append(f.miColStarts, f.miCols)
	th := (sbRows + (1 << uint(f.tileRowsLog2)) - 1) >> uint(f.tileRowsLog2)
	f.miRowStarts = f.miRowStarts[:0]
	for start := 0; start < sbRows; start += th {
		f.miRowStarts = append(f.miRowStarts, start<<uint(sbShift))
	}
	f.tileRows = len(f.miRowStarts)
	f.miRowStarts = append(f.miRowStarts, f.miRows)
	return
}

// nonUniformLayout lays out explicit tile sizes (uniform_tile_spacing_flag
// = 0): tileWidthsSB / tileHeightsSB are repeated cyclically and clipped to
// the spec maxima (MAX_TILE_WIDTH, the area derived maximum height, 64
// tiles per dimension).
func (f *frameParams) nonUniformLayout(sbShift, sbCols, sbRows, maxTileWidthSb, minLog2Tiles int) {
	f.uniform = false
	ws := f.tileWidthsSB
	if len(ws) == 0 {
		ws = []int{sbCols}
	}
	f.tileSizesSB[0] = f.tileSizesSB[0][:0]
	f.miColStarts = f.miColStarts[:0]
	widest := 0
	for start, i := 0, 0; start < sbCols; i++ {
		sz := min(max(ws[i%len(ws)], 1), sbCols-start, maxTileWidthSb)
		if i == spec.MAX_TILE_COLS-1 {
			sz = sbCols - start
		}
		f.miColStarts = append(f.miColStarts, start<<uint(sbShift))
		f.tileSizesSB[0] = append(f.tileSizesSB[0], sz)
		widest = max(widest, sz)
		start += sz
	}
	f.tileCols = len(f.miColStarts)
	f.miColStarts = append(f.miColStarts, f.miCols)
	f.tileColsLog2 = tileLog2(1, f.tileCols)
	maxArea := sbRows * sbCols
	if minLog2Tiles > 0 {
		maxArea = (sbRows * sbCols) >> uint(minLog2Tiles+1)
	}
	maxH := max(maxArea/widest, 1)
	hs := f.tileHeightsSB
	if len(hs) == 0 {
		hs = []int{sbRows}
	}
	f.tileSizesSB[1] = f.tileSizesSB[1][:0]
	f.miRowStarts = f.miRowStarts[:0]
	for start, i := 0, 0; start < sbRows; i++ {
		sz := min(max(hs[i%len(hs)], 1), sbRows-start, maxH)
		if i == spec.MAX_TILE_ROWS-1 {
			sz = sbRows - start
		}
		f.miRowStarts = append(f.miRowStarts, start<<uint(sbShift))
		f.tileSizesSB[1] = append(f.tileSizesSB[1], sz)
		start += sz
	}
	f.tileRows = len(f.miRowStarts)
	f.miRowStarts = append(f.miRowStarts, f.miRows)
	f.tileRowsLog2 = tileLog2(1, f.tileRows)
	f.tileMaxSB = [2]int{maxTileWidthSb, maxH}
	f.tileFrameSB = [2]int{sbCols, sbRows}
}

func tileLog2(blk, target int) int {
	k := 0
	for (blk << uint(k)) < target {
		k++
	}
	return k
}

// writeHeader writes uncompressed_header() (not byte aligned).
func (f *frameParams) writeHeader(w *bitio.Writer, s *seqParams) {
	if !s.reducedStill {
		w.Bit(0) // show_existing_frame
		w.F(f.frameType, 2)
		w.Bool(f.showFrame)
		if !f.showFrame {
			w.Bool(f.showable)
		}
		if !(f.frameType == spec.SWITCH_FRAME || (f.frameType == spec.KEY_FRAME && f.showFrame)) {
			w.Bool(f.errorRes)
		}
	}
	w.Bool(f.disableCDFUpd)
	if s.forceSC == 0 {
		w.Bool(f.allowSC) // allow_screen_content_tools
	}
	if f.allowSC && (s.forceIntMv == 0 || s.forceSC == 2) {
		w.Bool(f.forceIntMv) // force_integer_mv
	}
	if s.frameIDs && !s.reducedStill {
		w.F(f.frameID, frameIDBits) // current_frame_id
	}
	if f.frameType != spec.SWITCH_FRAME && !s.reducedStill {
		w.Bool(f.sizeOverride) // frame_size_override_flag
	}
	if s.orderHint {
		w.F(f.orderHint, s.orderHintBits)
	}
	if !(f.frameIsIntra || f.errorRes) {
		w.F(f.primaryRef, 3)
	}
	if s.decoderModel {
		w.Bit(1) // buffer_removal_time_present_flag
		ops := s.opIdc
		if len(ops) == 0 {
			ops = []int{0}
		}
		for _, idc := range ops {
			inT := (idc >> uint(f.tid)) & 1
			inS := (idc >> uint(f.sid+8)) & 1
			if idc == 0 || (inT != 0 && inS != 0) {
				w.F(f.removalTime&(1<<decRemovalBits-1), decRemovalBits) // buffer_removal_time
			}
		}
	}
	if !(f.frameType == spec.SWITCH_FRAME || (f.frameType == spec.KEY_FRAME && f.showFrame)) {
		w.F(f.refreshFlags, 8)
	}
	if !f.frameIsIntra || f.refreshFlags != allFrames {
		if f.errorRes && s.orderHint {
			for i := 0; i < spec.NUM_REF_FRAMES; i++ {
				w.F(f.refOrderHint[i], s.orderHintBits)
			}
		}
	}
	if f.frameIsIntra {
		f.writeFrameSize(w, s)
		if f.allowSC && f.superresDenom == 0 {
			w.Bool(f.allowIntrabc)
		}
	} else {
		f.writeFrameRefs(w, s)
		f.writeInterFrameSize(w, s)
		if !f.forceIntMv {
			w.Bool(f.highPrecMv)
		}
		if f.interpFilter == spec.SWITCHABLE {
			w.Bit(1)
		} else {
			w.Bit(0)
			w.F(f.interpFilter, 2)
		}
		w.Bool(f.motionSwitch)
		if !f.errorRes && s.refFrameMvs {
			w.Bool(f.useRefMvs)
		}
	}
	if !f.disableCDFUpd && !s.reducedStill {
		w.Bool(f.disableEndUpd)
	}
	// tile_info
	f.uniform = true
	minCols, maxCols, minRows, maxRows := f.tileLayout(s)
	w.Bool(f.uniform) // uniform_tile_spacing_flag
	if !f.uniform {
		for d := 0; d < 2; d++ {
			start := 0
			for _, sz := range f.tileSizesSB[d] {
				w.NS(sz-1, min(f.tileFrameSB[d]-start, f.tileMaxSB[d]))
				start += sz
			}
		}
	}
	for i := minCols; i < maxCols && f.uniform; i++ {
		if i < f.tileColsLog2 {
			w.Bit(1)
		} else {
			w.Bit(0)
			break
		}
	}
	for i := minRows; i < maxRows && f.uniform; i++ {
		if i < f.tileRowsLog2 {
			w.Bit(1)
		} else {
			w.Bit(0)
			break
		}
	}
	if f.tileColsLog2 > 0 || f.tileRowsLog2 > 0 {
		w.F(f.ctxUpdateTile, f.tileRowsLog2+f.tileColsLog2)
		w.F(f.tileSizeBytes-1, 2)
	}
	// quantization_params
	w.F(f.baseQIdx, 8)
	writeDeltaQ(w, f.dqYDc)
	if s.numPlanes > 1 {
		diff := f.dqUDc != f.dqVDc || f.dqUAc != f.dqVAc
		if s.separateUVDQ {
			w.Bool(diff)
		}
		writeDeltaQ(w, f.dqUDc)
		writeDeltaQ(w, f.dqUAc)
		if s.separateUVDQ && diff {
			writeDeltaQ(w, f.dqVDc)
			writeDeltaQ(w, f.dqVAc)
		}
	}
	f.writeQMSegDelta(w, s)
	if !f.codedLossless && !f.allowIntrabc {
		w.F(f.lfLevel[0], 6)
		w.F(f.lfLevel[1], 6)
		if s.numPlanes > 1 && (f.lfLevel[0] != 0 || f.lfLevel[1] != 0) {
			w.F(f.lfLevel[2], 6)
			w.F(f.lfLevel[3], 6)
		}
		w.F(f.lfSharpness, 3)
		w.Bool(f.lfDeltaEnabled)
		if f.lfDeltaEnabled {
			w.Bool(f.lfDeltaUpdate)
			if f.lfDeltaUpdate {
				for i := 0; i < spec.TOTAL_REFS_PER_FRAME; i++ {
					w.Bit(1)
					w.SU(f.lfRefDeltas[i], 7)
				}
				for i := 0; i < 2; i++ {
					w.Bit(1)
					w.SU(f.lfModeDeltas[i], 7)
				}
			}
		}
		if s.cdef {
			w.F(f.cdefDamping-3, 2)
			w.F(f.cdefBits, 2)
			for i := 0; i < 1<<uint(f.cdefBits); i++ {
				w.F(f.cdefY[i][0], 4)
				sec := f.cdefY[i][1]
				if sec == 4 {
					sec = 3
				}
				w.F(sec, 2)
				if s.numPlanes > 1 {
					w.F(f.cdefUV[i][0], 4)
					sec = f.cdefUV[i][1]
					if sec == 4 {
						sec = 3
					}
					w.F(sec, 2)
				}
			}
		}
		if s.restoration {
			uses, chroma := false, false
			for i := 0; i < s.numPlanes; i++ {
				w.F(f.lrType[i], 2)
				if f.lrType[i] != 0 {
					uses = true
					if i > 0 {
						chroma = true
					}
				}
			}
			if uses {
				if s.use128 {
					w.F(f.lrUnitShift-1, 1)
				} else {
					w.Bool(f.lrUnitShift > 0)
					if f.lrUnitShift > 0 {
						w.Bool(f.lrUnitShift > 1)
					}
				}
				if s.subX != 0 && s.subY != 0 && chroma {
					w.F(f.lrUVShift, 1)
				}
			}
		}
	}
	if !f.codedLossless {
		w.Bool(f.txModeSelect)
	}
	if !f.frameIsIntra {
		w.Bool(f.referenceSel)
	}
	if f.skipModeAllowed(s) {
		w.Bool(f.skipModePres)
	}
	if !(f.frameIsIntra || f.errorRes || !s.warped) {
		w.Bool(f.allowWarped)
	}
	w.Bool(f.reducedTxSet)
	if !f.frameIsIntra {
		f.writeGlobalMotion(w)
	}
	f.writeFilmGrain(w, s)
}

// skipModeAllowed mirrors the decoder's skip_mode_params derivation and
// records SkipModeFrame.
func (f *frameParams) skipModeAllowed(s *seqParams) bool {
	if f.frameIsIntra || !f.referenceSel || !s.orderHint {
		return false
	}
	rel := func(a, b int) int {
		diff := a - b
		m := 1 << uint(s.orderHintBits-1)
		return (diff & (m - 1)) - (diff & m)
	}
	fwdIdx, bwdIdx := -1, -1
	var fwdHint, bwdHint int
	for i := 0; i < spec.REFS_PER_FRAME; i++ {
		h := f.refHints[i]
		if rel(h, f.orderHint) < 0 {
			if fwdIdx < 0 || rel(h, fwdHint) > 0 {
				fwdIdx, fwdHint = i, h
			}
		} else if rel(h, f.orderHint) > 0 {
			if bwdIdx < 0 || rel(h, bwdHint) < 0 {
				bwdIdx, bwdHint = i, h
			}
		}
	}
	switch {
	case fwdIdx < 0:
		return false
	case bwdIdx >= 0:
		f.skipModeFrame = [2]int{spec.LAST_FRAME + min(fwdIdx, bwdIdx), spec.LAST_FRAME + max(fwdIdx, bwdIdx)}
		return true
	}
	sfIdx, sfHint := -1, 0
	for i := 0; i < spec.REFS_PER_FRAME; i++ {
		h := f.refHints[i]
		if rel(h, fwdHint) < 0 {
			if sfIdx < 0 || rel(h, sfHint) > 0 {
				sfIdx, sfHint = i, h
			}
		}
	}
	if sfIdx < 0 {
		return false
	}
	f.skipModeFrame = [2]int{spec.LAST_FRAME + min(fwdIdx, sfIdx), spec.LAST_FRAME + max(fwdIdx, sfIdx)}
	return true
}

// writeFrameSize writes frame_size() and render_size().
func (f *frameParams) writeFrameSize(w *bitio.Writer, s *seqParams) {
	upW, fh := f.codedUpW(s), f.codedH(s)
	if f.sizeOverride || f.frameType == spec.SWITCH_FRAME {
		w.F(upW-1, s.widthBits)
		w.F(fh-1, s.heightBits)
	}
	f.writeSuperres(w, s)
	// the render size is always the sequence size
	if upW != s.width || fh != s.height {
		w.Bit(1) // render_and_frame_size_different
		w.F(s.width-1, 16)
		w.F(s.height-1, 16)
	} else {
		w.Bit(0)
	}
}

func (f *frameParams) writeSuperres(w *bitio.Writer, s *seqParams) {
	if s.superres {
		w.Bool(f.superresDenom != 0) // use_superres
		if f.superresDenom != 0 {
			w.F(f.superresDenom-spec.SUPERRES_DENOM_MIN, spec.SUPERRES_DENOM_BITS)
		}
	}
}

// writeInterFrameSize writes the frame size of an inter frame: with
// frame_size_override_flag and not error resilient, frame_size_with_refs()
// (found_ref picks the first reference of the same size; render sizes
// always equal the sequence size).
func (f *frameParams) writeInterFrameSize(w *bitio.Writer, s *seqParams) {
	if !f.sizeOverride || f.errorRes {
		f.writeFrameSize(w, s)
		return
	}
	sz := [2]int{f.codedUpW(s), f.codedH(s)}
	for i := 0; i < spec.REFS_PER_FRAME; i++ {
		if f.refSizes[i] == sz {
			w.Bit(1) // found_ref
			f.writeSuperres(w, s)
			return
		}
		w.Bit(0)
	}
	f.writeFrameSize(w, s)
}
