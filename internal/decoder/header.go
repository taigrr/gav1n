package decoder

import (
	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// refSlot is the saved state of one reference frame slot (section 7.20).
type refSlot struct {
	valid           bool
	frameID         int
	upscaledWidth   int
	frameWidth      int
	frameHeight     int
	renderWidth     int
	renderHeight    int
	miCols, miRows  int
	frameType       int
	subX, subY      int
	bitDepth        int
	orderHint       int
	savedOrderHints [spec.TOTAL_REFS_PER_FRAME]int
	gmParams        [spec.TOTAL_REFS_PER_FRAME][6]int
	cdf             *CDFContext
	grain           FilmGrainParams
	lfRefDeltas     [spec.TOTAL_REFS_PER_FRAME]int
	lfModeDeltas    [2]int
	featureEnabled  [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool
	featureData     [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int
	frame           *Frame // reconstructed frame (filled in worker snapshots)
	task            *frameTask
	mi              *FrameMI // saved motion field / segment ids (worker snapshots)
	showable        bool
}

func (d *Decoder) getRelativeDist(a, b int) int {
	if !d.seq.EnableOrderHint {
		return 0
	}
	diff := a - b
	m := 1 << uint(d.seq.OrderHintBits-1)
	return (diff & (m - 1)) - (diff & m)
}

func (d *Decoder) parseUncompressedHeader(r *bitio.Reader, fh *FrameHeader) error {
	seq := d.seq
	idLen := 0
	if seq.FrameIDNumbersPresent {
		idLen = seq.AdditionalFrameIDLengthMinus1 + seq.DeltaFrameIDLengthMinus2 + 3
	}
	const allFrames = (1 << spec.NUM_REF_FRAMES) - 1
	if seq.ReducedStillPictureHeader {
		fh.FrameType = spec.KEY_FRAME
		fh.FrameIsIntra = true
		fh.ShowFrame = true
	} else {
		fh.ShowExistingFrame = r.Bool()
		if fh.ShowExistingFrame {
			if d.seqChanged {
				return invalidf("new sequence header starts with a show_existing_frame")
			}
			fh.FrameToShowMapIdx = r.F(3)
			if seq.DecoderModelInfoPresent && !seq.EqualPictureInterval {
				r.F(seq.FramePresentationTimeLenMinus1 + 1)
			}
			displayID := -1
			if seq.FrameIDNumbersPresent {
				displayID = r.F(idLen)
			}
			ref := &d.refs[fh.FrameToShowMapIdx]
			if !ref.valid {
				return invalidf("show_existing_frame of empty slot %d", fh.FrameToShowMapIdx)
			}
			if displayID >= 0 && displayID != ref.frameID {
				return invalidf("display_frame_id %d does not match slot %d", displayID, fh.FrameToShowMapIdx)
			}
			if !ref.showable {
				return invalidf("show_existing_frame of non-showable frame in slot %d", fh.FrameToShowMapIdx)
			}
			fh.FrameType = ref.frameType
			if fh.FrameType == spec.KEY_FRAME {
				fh.RefreshFrameFlags = allFrames
				// refreshing every slot resynchronizes like a key frame
				d.needResync = false
			}
			if seq.FilmGrainParamsPresent {
				fh.FilmGrain = ref.grain
			}
			return r.Err
		}
		fh.FrameType = r.F(2)
		fh.FrameIsIntra = fh.FrameType == spec.INTRA_ONLY_FRAME || fh.FrameType == spec.KEY_FRAME
		fh.ShowFrame = r.Bool()
		if fh.ShowFrame && seq.DecoderModelInfoPresent && !seq.EqualPictureInterval {
			r.F(seq.FramePresentationTimeLenMinus1 + 1)
		}
		if fh.ShowFrame {
			fh.ShowableFrame = fh.FrameType != spec.KEY_FRAME
		} else {
			fh.ShowableFrame = r.Bool()
		}
		if fh.FrameType == spec.SWITCH_FRAME || (fh.FrameType == spec.KEY_FRAME && fh.ShowFrame) {
			fh.ErrorResilientMode = true
		} else {
			fh.ErrorResilientMode = r.Bool()
		}
		if seq.StillPicture && (fh.FrameType != spec.KEY_FRAME || !fh.ShowFrame) {
			return invalidf("still pictures must be coded as shown key frames")
		}
	}
	if d.seqChanged {
		// a changed sequence header starts a new coded video sequence,
		// which must begin with a key frame (spec 7.5)
		if fh.FrameType != spec.KEY_FRAME {
			return invalidf("sequence header changed without a key frame")
		}
		d.seqChanged = false
		d.havePrevFrameID = false
		d.resetRefs()
	}
	if d.needResync {
		// libaom: after an error (or at the start) only a key or intra-only
		// frame can resynchronize; it also drops every reference
		if !fh.FrameIsIntra {
			return invalidf("key or intra-only frame required to reset decoder state")
		}
		d.resetRefs()
		d.needResync = false
	}
	if fh.FrameType == spec.KEY_FRAME && fh.ShowFrame {
		d.resetRefs()
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			fh.OrderHints[spec.LAST_FRAME+i] = 0
		}
	}
	fh.DisableCdfUpdate = r.Bool()
	if seq.SeqForceScreenContentTools == spec.SELECT_SCREEN_CONTENT_TOOLS {
		fh.AllowScreenContentTools = r.F(1)
	} else {
		fh.AllowScreenContentTools = seq.SeqForceScreenContentTools
	}
	if fh.AllowScreenContentTools != 0 {
		if seq.SeqForceIntegerMv == spec.SELECT_INTEGER_MV {
			fh.ForceIntegerMv = r.F(1)
		} else {
			fh.ForceIntegerMv = seq.SeqForceIntegerMv
		}
	}
	if fh.FrameIsIntra {
		fh.ForceIntegerMv = 1
	}
	if seq.FrameIDNumbersPresent {
		fh.CurrentFrameID = r.F(idLen)
		if d.havePrevFrameID && !(fh.FrameType == spec.KEY_FRAME && fh.ShowFrame) {
			diff := (fh.CurrentFrameID - d.prevFrameID + (1 << uint(idLen))) % (1 << uint(idLen))
			if diff == 0 || diff >= 1<<uint(idLen-1) {
				return invalidf("current_frame_id %d invalid after %d", fh.CurrentFrameID, d.prevFrameID)
			}
		}
		d.prevFrameID, d.havePrevFrameID = fh.CurrentFrameID, true
		diffLen := seq.DeltaFrameIDLengthMinus2 + 2
		cur := fh.CurrentFrameID
		for i := range d.refs {
			id := d.refs[i].frameID
			if cur > (1 << uint(diffLen)) {
				if id > cur || id < cur-(1<<uint(diffLen)) {
					d.refs[i].valid = false
				}
			} else if id > cur && id < (1<<uint(idLen))+cur-(1<<uint(diffLen)) {
				d.refs[i].valid = false
			}
		}
	}
	switch {
	case fh.FrameType == spec.SWITCH_FRAME:
		fh.FrameSizeOverride = true
	case seq.ReducedStillPictureHeader:
	default:
		fh.FrameSizeOverride = r.Bool()
	}
	fh.OrderHint = r.F(seq.OrderHintBits)
	if fh.FrameIsIntra || fh.ErrorResilientMode {
		fh.PrimaryRefFrame = spec.PRIMARY_REF_NONE
	} else {
		fh.PrimaryRefFrame = r.F(3)
	}
	if seq.DecoderModelInfoPresent {
		if r.Bool() { // buffer_removal_time_present_flag
			for _, op := range seq.OperatingPoints {
				if op.DecoderModelPresent {
					inT := (op.Idc >> uint(fh.TemporalID)) & 1
					inS := (op.Idc >> uint(fh.SpatialID+8)) & 1
					if op.Idc == 0 || (inT != 0 && inS != 0) {
						r.F(seq.BufferRemovalTimeLenMinus1 + 1)
					}
				}
			}
		}
	}
	if fh.FrameType == spec.SWITCH_FRAME || (fh.FrameType == spec.KEY_FRAME && fh.ShowFrame) {
		fh.RefreshFrameFlags = allFrames
	} else {
		fh.RefreshFrameFlags = r.F(8)
		if fh.FrameType == spec.INTRA_ONLY_FRAME && fh.RefreshFrameFlags == allFrames {
			return invalidf("intra_only frame with refresh_frame_flags 0xff")
		}
	}
	if !fh.FrameIsIntra || fh.RefreshFrameFlags != allFrames {
		if fh.ErrorResilientMode && seq.EnableOrderHint {
			for i := 0; i < spec.NUM_REF_FRAMES; i++ {
				fh.RefOrderHint[i] = r.F(seq.OrderHintBits)
				if fh.RefOrderHint[i] != d.refs[i].orderHint || !d.refs[i].valid {
					// 7.20: a missing reference is synthesised (section 7.20 note / 6.8.2)
					d.setInvalidRef(i, fh.RefOrderHint[i])
				}
			}
		}
	}
	if fh.FrameIsIntra {
		if err := d.frameSize(r, fh); err != nil {
			return err
		}
		d.renderSize(r, fh)
		if fh.AllowScreenContentTools != 0 && fh.UpscaledWidth == fh.FrameWidth {
			fh.AllowIntrabc = r.Bool()
		}
	} else {
		if seq.EnableOrderHint {
			fh.FrameRefsShortSignaling = r.Bool()
			if fh.FrameRefsShortSignaling {
				last := r.F(3)
				gold := r.F(3)
				d.setFrameRefs(fh, last, gold)
			}
		}
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			if !fh.FrameRefsShortSignaling {
				fh.RefFrameIdx[i] = r.F(3)
			}
			if seq.FrameIDNumbersPresent {
				delta := r.F(seq.DeltaFrameIDLengthMinus2+2) + 1
				exp := (fh.CurrentFrameID + (1 << uint(idLen)) - delta) % (1 << uint(idLen))
				if s := fh.RefFrameIdx[i]; d.refs[s].valid && d.refs[s].frameID != exp {
					return invalidf("delta_frame_id %d does not match the frame id of slot %d", delta, s)
				}
			}
		}
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			if !d.refs[fh.RefFrameIdx[i]].valid {
				return invalidf("reference to invalid slot %d", fh.RefFrameIdx[i])
			}
		}
		if fh.FrameSizeOverride && !fh.ErrorResilientMode {
			found := false
			for i := 0; i < spec.REFS_PER_FRAME; i++ {
				if r.Bool() {
					ref := &d.refs[fh.RefFrameIdx[i]]
					fh.UpscaledWidth = ref.upscaledWidth
					fh.FrameWidth = fh.UpscaledWidth
					fh.FrameHeight = ref.frameHeight
					fh.RenderWidth = ref.renderWidth
					fh.RenderHeight = ref.renderHeight
					found = true
					break
				}
			}
			if !found {
				if err := d.frameSize(r, fh); err != nil {
					return err
				}
				d.renderSize(r, fh)
			} else {
				d.superresParams(r, fh)
				computeImageSize(fh)
			}
		} else {
			if err := d.frameSize(r, fh); err != nil {
				return err
			}
			d.renderSize(r, fh)
		}
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			ref := &d.refs[fh.RefFrameIdx[i]]
			if 2*fh.FrameWidth < ref.upscaledWidth || 2*fh.FrameHeight < ref.frameHeight ||
				fh.FrameWidth > 16*ref.upscaledWidth || fh.FrameHeight > 16*ref.frameHeight {
				return invalidf("reference %d (%dx%d) out of the scaling range of a %dx%d frame", i, ref.upscaledWidth, ref.frameHeight, fh.FrameWidth, fh.FrameHeight)
			}
		}
		if fh.ForceIntegerMv != 0 {
			fh.AllowHighPrecisionMv = false
		} else {
			fh.AllowHighPrecisionMv = r.Bool()
		}
		if r.Bool() {
			fh.InterpolationFilter = spec.SWITCHABLE
		} else {
			fh.InterpolationFilter = r.F(2)
		}
		fh.IsMotionModeSwitchable = r.Bool()
		if fh.ErrorResilientMode || !seq.EnableRefFrameMvs {
			fh.UseRefFrameMvs = false
		} else {
			fh.UseRefFrameMvs = r.Bool()
		}
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			refFrame := spec.LAST_FRAME + i
			hint := d.refs[fh.RefFrameIdx[i]].orderHint
			fh.OrderHints[refFrame] = hint
			if seq.EnableOrderHint && d.getRelativeDist(hint, fh.OrderHint) > 0 {
				fh.RefFrameSignBias[refFrame] = 1
			} else {
				fh.RefFrameSignBias[refFrame] = 0
			}
		}
	}
	if seq.ReducedStillPictureHeader || fh.DisableCdfUpdate {
		fh.DisableFrameEndUpdateCdf = true
	} else {
		fh.DisableFrameEndUpdateCdf = r.Bool()
	}
	var prevGm [spec.TOTAL_REFS_PER_FRAME][6]int
	if fh.PrimaryRefFrame == spec.PRIMARY_REF_NONE {
		d.setupPastIndependence(fh, &prevGm)
	} else {
		ref := &d.refs[fh.RefFrameIdx[fh.PrimaryRefFrame]]
		if ref.task == nil && ref.cdf == nil {
			return invalidf("primary_ref_frame without saved CDFs")
		}
		prevGm = ref.gmParams
		fh.LoopFilterRefDeltas = ref.lfRefDeltas
		fh.LoopFilterModeDeltas = ref.lfModeDeltas
		fh.FeatureEnabled = ref.featureEnabled
		fh.FeatureData = ref.featureData
	}
	// motion_field_estimation is run by the frame decode after header parse.
	if err := d.tileInfo(r, fh); err != nil {
		return err
	}
	d.quantizationParams(r, fh)
	d.segmentationParams(r, fh)
	fh.DeltaQRes, fh.DeltaQPresent = 0, false
	if fh.BaseQIdx > 0 {
		fh.DeltaQPresent = r.Bool()
	}
	if fh.DeltaQPresent {
		fh.DeltaQRes = r.F(2)
	}
	fh.DeltaLfPresent, fh.DeltaLfRes, fh.DeltaLfMulti = false, 0, false
	if fh.DeltaQPresent {
		if !fh.AllowIntrabc {
			fh.DeltaLfPresent = r.Bool()
		}
		if fh.DeltaLfPresent {
			fh.DeltaLfRes = r.F(2)
			fh.DeltaLfMulti = r.Bool()
		}
	}
	fh.CodedLossless = true
	for seg := 0; seg < spec.MAX_SEGMENTS; seg++ {
		q := getQIndex(fh, true, seg, 0)
		ll := q == 0 && fh.DeltaQYDc == 0 && fh.DeltaQUAc == 0 && fh.DeltaQUDc == 0 &&
			fh.DeltaQVAc == 0 && fh.DeltaQVDc == 0
		fh.LosslessArray[seg] = ll
		if !ll {
			fh.CodedLossless = false
		}
		if fh.UsingQmatrix {
			if ll {
				fh.SegQMLevel[0][seg], fh.SegQMLevel[1][seg], fh.SegQMLevel[2][seg] = 15, 15, 15
			} else {
				fh.SegQMLevel[0][seg], fh.SegQMLevel[1][seg], fh.SegQMLevel[2][seg] = fh.QmY, fh.QmU, fh.QmV
			}
		}
	}
	fh.AllLossless = fh.CodedLossless && fh.FrameWidth == fh.UpscaledWidth
	d.loopFilterParams(r, fh)
	d.cdefParams(r, fh)
	d.lrParams(r, fh)
	if fh.CodedLossless {
		fh.TxMode = spec.ONLY_4X4
	} else if r.Bool() {
		fh.TxMode = spec.TX_MODE_SELECT
	} else {
		fh.TxMode = spec.TX_MODE_LARGEST
	}
	if !fh.FrameIsIntra {
		fh.ReferenceSelect = r.Bool()
	}
	d.skipModeParams(r, fh)
	if fh.FrameIsIntra || fh.ErrorResilientMode || !seq.EnableWarpedMotion {
		fh.AllowWarpedMotion = false
	} else {
		fh.AllowWarpedMotion = r.Bool()
	}
	fh.ReducedTxSet = r.Bool()
	d.globalMotionParams(r, fh, &prevGm)
	d.filmGrainParams(r, fh)
	if r.Err != nil {
		return invalidf("truncated frame header")
	}
	if fh.grainRefBad {
		return invalidf("film_grain_params_ref_idx is not a reference of the frame")
	}
	if err := d.checkFilmGrain(&fh.FilmGrain); err != nil {
		return err
	}
	return nil
}

func (d *Decoder) setupPastIndependence(fh *FrameHeader, prevGm *[spec.TOTAL_REFS_PER_FRAME][6]int) {
	fh.FeatureData = [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int{}
	fh.FeatureEnabled = [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool{}
	for ref := spec.LAST_FRAME; ref <= spec.ALTREF_FRAME; ref++ {
		for i := 0; i < 6; i++ {
			if i%3 == 2 {
				prevGm[ref][i] = 1 << spec.WARPEDMODEL_PREC_BITS
			} else {
				prevGm[ref][i] = 0
			}
		}
	}
	fh.LoopFilterDeltaEnabled = true
	fh.LoopFilterRefDeltas = [spec.TOTAL_REFS_PER_FRAME]int{1, 0, 0, 0, -1, 0, -1, -1}
	fh.LoopFilterModeDeltas = [2]int{}
}

func (d *Decoder) setFrameRefs(fh *FrameHeader, lastIdx, goldIdx int) {
	for i := range fh.RefFrameIdx {
		fh.RefFrameIdx[i] = -1
	}
	fh.RefFrameIdx[spec.LAST_FRAME-spec.LAST_FRAME] = lastIdx
	fh.RefFrameIdx[spec.GOLDEN_FRAME-spec.LAST_FRAME] = goldIdx
	var used [spec.NUM_REF_FRAMES]bool
	used[lastIdx] = true
	used[goldIdx] = true
	curFrameHint := 1 << uint(d.seq.OrderHintBits-1)
	var shifted [spec.NUM_REF_FRAMES]int
	for i := range shifted {
		shifted[i] = curFrameHint + d.getRelativeDist(d.refs[i].orderHint, fh.OrderHint)
	}
	findLatestBackward := func() int {
		ref, latest := -1, 0
		for i := range shifted {
			h := shifted[i]
			if !used[i] && h >= curFrameHint && (ref < 0 || h >= latest) {
				ref, latest = i, h
			}
		}
		return ref
	}
	findEarliestBackward := func() int {
		ref, earliest := -1, 0
		for i := range shifted {
			h := shifted[i]
			if !used[i] && h >= curFrameHint && (ref < 0 || h < earliest) {
				ref, earliest = i, h
			}
		}
		return ref
	}
	findLatestForward := func() int {
		ref, latest := -1, 0
		for i := range shifted {
			h := shifted[i]
			if !used[i] && h < curFrameHint && (ref < 0 || h >= latest) {
				ref, latest = i, h
			}
		}
		return ref
	}
	if ref := findLatestBackward(); ref >= 0 {
		fh.RefFrameIdx[spec.ALTREF_FRAME-spec.LAST_FRAME] = ref
		used[ref] = true
	}
	if ref := findEarliestBackward(); ref >= 0 {
		fh.RefFrameIdx[spec.BWDREF_FRAME-spec.LAST_FRAME] = ref
		used[ref] = true
	}
	if ref := findEarliestBackward(); ref >= 0 {
		fh.RefFrameIdx[spec.ALTREF2_FRAME-spec.LAST_FRAME] = ref
		used[ref] = true
	}
	for i := 0; i < spec.REFS_PER_FRAME-2; i++ {
		refFrame := int(spec.Ref_Frame_List[i])
		if fh.RefFrameIdx[refFrame-spec.LAST_FRAME] < 0 {
			if ref := findLatestForward(); ref >= 0 {
				fh.RefFrameIdx[refFrame-spec.LAST_FRAME] = ref
				used[ref] = true
			}
		}
	}
	ref, earliest := -1, 0
	for i := range shifted {
		h := shifted[i]
		if ref < 0 || h < earliest {
			ref, earliest = i, h
		}
	}
	for i := range fh.RefFrameIdx {
		if fh.RefFrameIdx[i] < 0 {
			fh.RefFrameIdx[i] = ref
		}
	}
}

func (d *Decoder) frameSize(r *bitio.Reader, fh *FrameHeader) error {
	if fh.FrameSizeOverride {
		fh.FrameWidth = r.F(d.seq.FrameWidthBits) + 1
		fh.FrameHeight = r.F(d.seq.FrameHeightBits) + 1
	} else {
		fh.FrameWidth = d.seq.MaxFrameWidth
		fh.FrameHeight = d.seq.MaxFrameHeight
	}
	if fh.FrameWidth > d.seq.MaxFrameWidth || fh.FrameHeight > d.seq.MaxFrameHeight {
		return invalidf("frame size %dx%d exceeds max", fh.FrameWidth, fh.FrameHeight)
	}
	d.superresParams(r, fh)
	computeImageSize(fh)
	return nil
}

func (d *Decoder) superresParams(r *bitio.Reader, fh *FrameHeader) {
	fh.UseSuperres = false
	if d.seq.EnableSuperres {
		fh.UseSuperres = r.Bool()
	}
	if fh.UseSuperres {
		fh.SuperresDenom = r.F(spec.SUPERRES_DENOM_BITS) + spec.SUPERRES_DENOM_MIN
	} else {
		fh.SuperresDenom = spec.SUPERRES_NUM
	}
	fh.UpscaledWidth = fh.FrameWidth
	fh.FrameWidth = (fh.UpscaledWidth*spec.SUPERRES_NUM + fh.SuperresDenom/2) / fh.SuperresDenom
}

func computeImageSize(fh *FrameHeader) {
	fh.MiCols = 2 * ((fh.FrameWidth + 7) >> 3)
	fh.MiRows = 2 * ((fh.FrameHeight + 7) >> 3)
}

func (d *Decoder) renderSize(r *bitio.Reader, fh *FrameHeader) {
	if r.Bool() {
		fh.RenderWidth = r.F(16) + 1
		fh.RenderHeight = r.F(16) + 1
	} else {
		fh.RenderWidth = fh.UpscaledWidth
		fh.RenderHeight = fh.FrameHeight
	}
}

func tileLog2(blk, target int) int {
	k := 0
	for (blk << uint(k)) < target {
		k++
	}
	return k
}

func (d *Decoder) tileInfo(r *bitio.Reader, fh *FrameHeader) error {
	var sbCols, sbRows, sbShift int
	if d.seq.Use128x128 {
		sbCols, sbRows, sbShift = (fh.MiCols+31)>>5, (fh.MiRows+31)>>5, 5
	} else {
		sbCols, sbRows, sbShift = (fh.MiCols+15)>>4, (fh.MiRows+15)>>4, 4
	}
	sbSize := sbShift + 2
	maxTileWidthSb := spec.MAX_TILE_WIDTH >> uint(sbSize)
	maxTileAreaSb := spec.MAX_TILE_AREA >> uint(2*sbSize)
	minLog2TileCols := tileLog2(maxTileWidthSb, sbCols)
	maxLog2TileCols := tileLog2(1, min(sbCols, spec.MAX_TILE_COLS))
	maxLog2TileRows := tileLog2(1, min(sbRows, spec.MAX_TILE_ROWS))
	minLog2Tiles := max(minLog2TileCols, tileLog2(maxTileAreaSb, sbRows*sbCols))
	if r.Bool() { // uniform_tile_spacing_flag
		fh.TileColsLog2 = minLog2TileCols
		for fh.TileColsLog2 < maxLog2TileCols && r.Bool() {
			fh.TileColsLog2++
		}
		tileWidthSb := (sbCols + (1 << uint(fh.TileColsLog2)) - 1) >> uint(fh.TileColsLog2)
		i := 0
		for start := 0; start < sbCols; start += tileWidthSb {
			fh.MiColStarts[i] = start << uint(sbShift)
			i++
		}
		fh.MiColStarts[i] = fh.MiCols
		fh.TileCols = i
		minLog2TileRows := max(minLog2Tiles-fh.TileColsLog2, 0)
		fh.TileRowsLog2 = minLog2TileRows
		for fh.TileRowsLog2 < maxLog2TileRows && r.Bool() {
			fh.TileRowsLog2++
		}
		tileHeightSb := (sbRows + (1 << uint(fh.TileRowsLog2)) - 1) >> uint(fh.TileRowsLog2)
		i = 0
		for start := 0; start < sbRows; start += tileHeightSb {
			fh.MiRowStarts[i] = start << uint(sbShift)
			i++
		}
		fh.MiRowStarts[i] = fh.MiRows
		fh.TileRows = i
	} else {
		widestTileSb := 0
		start := 0
		i := 0
		for ; start < sbCols; i++ {
			if i >= spec.MAX_TILE_COLS {
				return invalidf("too many tile columns")
			}
			fh.MiColStarts[i] = start << uint(sbShift)
			maxWidth := min(sbCols-start, maxTileWidthSb)
			size := r.NS(maxWidth) + 1
			widestTileSb = max(size, widestTileSb)
			start += size
		}
		fh.MiColStarts[i] = fh.MiCols
		fh.TileCols = i
		fh.TileColsLog2 = tileLog2(1, fh.TileCols)
		if minLog2Tiles > 0 {
			maxTileAreaSb = (sbRows * sbCols) >> uint(minLog2Tiles+1)
		} else {
			maxTileAreaSb = sbRows * sbCols
		}
		maxTileHeightSb := max(maxTileAreaSb/widestTileSb, 1)
		start = 0
		i = 0
		for ; start < sbRows; i++ {
			if i >= spec.MAX_TILE_ROWS {
				return invalidf("too many tile rows")
			}
			fh.MiRowStarts[i] = start << uint(sbShift)
			maxHeight := min(sbRows-start, maxTileHeightSb)
			start += r.NS(maxHeight) + 1
		}
		fh.MiRowStarts[i] = fh.MiRows
		fh.TileRows = i
		fh.TileRowsLog2 = tileLog2(1, fh.TileRows)
	}
	if fh.TileColsLog2 > 0 || fh.TileRowsLog2 > 0 {
		fh.ContextUpdateTileID = r.F(fh.TileRowsLog2 + fh.TileColsLog2)
		fh.TileSizeBytes = r.F(2) + 1
		if fh.ContextUpdateTileID >= fh.TileCols*fh.TileRows {
			return invalidf("context_update_tile_id out of range")
		}
	} else {
		fh.ContextUpdateTileID = 0
	}
	return nil
}

func readDeltaQ(r *bitio.Reader) int {
	if r.Bool() {
		return r.SU(7)
	}
	return 0
}

func (d *Decoder) quantizationParams(r *bitio.Reader, fh *FrameHeader) {
	fh.BaseQIdx = r.F(8)
	fh.DeltaQYDc = readDeltaQ(r)
	if d.seq.NumPlanes > 1 {
		diffUV := false
		if d.seq.SeparateUVDeltaQ {
			diffUV = r.Bool()
		}
		fh.DeltaQUDc = readDeltaQ(r)
		fh.DeltaQUAc = readDeltaQ(r)
		if diffUV {
			fh.DeltaQVDc = readDeltaQ(r)
			fh.DeltaQVAc = readDeltaQ(r)
		} else {
			fh.DeltaQVDc, fh.DeltaQVAc = fh.DeltaQUDc, fh.DeltaQUAc
		}
	} else {
		fh.DeltaQUDc, fh.DeltaQUAc, fh.DeltaQVDc, fh.DeltaQVAc = 0, 0, 0, 0
	}
	fh.UsingQmatrix = r.Bool()
	if fh.UsingQmatrix {
		fh.QmY = r.F(4)
		fh.QmU = r.F(4)
		if !d.seq.SeparateUVDeltaQ {
			fh.QmV = fh.QmU
		} else {
			fh.QmV = r.F(4)
		}
	}
}

func (d *Decoder) segmentationParams(r *bitio.Reader, fh *FrameHeader) {
	fh.SegmentationEnabled = r.Bool()
	if fh.SegmentationEnabled {
		if fh.PrimaryRefFrame == spec.PRIMARY_REF_NONE {
			fh.SegmentationUpdateMap = true
			fh.SegmentationTemporalUpdate = false
			fh.SegmentationUpdateData = true
		} else {
			fh.SegmentationUpdateMap = r.Bool()
			if fh.SegmentationUpdateMap {
				fh.SegmentationTemporalUpdate = r.Bool()
			}
			fh.SegmentationUpdateData = r.Bool()
		}
		if fh.SegmentationUpdateData {
			for i := 0; i < spec.MAX_SEGMENTS; i++ {
				for j := 0; j < spec.SEG_LVL_MAX; j++ {
					en := r.Bool()
					fh.FeatureEnabled[i][j] = en
					v := 0
					if en {
						bits := int(spec.Segmentation_Feature_Bits[j])
						limit := int(spec.Segmentation_Feature_Max[j])
						if spec.Segmentation_Feature_Signed[j] == 1 {
							v = clip3(-limit, limit, r.SU(1+bits))
						} else {
							v = clip3(0, limit, r.F(bits))
						}
					}
					fh.FeatureData[i][j] = v
				}
			}
		}
	} else {
		fh.FeatureEnabled = [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]bool{}
		fh.FeatureData = [spec.MAX_SEGMENTS][spec.SEG_LVL_MAX]int{}
	}
	fh.SegIDPreSkip = false
	fh.LastActiveSegID = 0
	for i := 0; i < spec.MAX_SEGMENTS; i++ {
		for j := 0; j < spec.SEG_LVL_MAX; j++ {
			if fh.FeatureEnabled[i][j] {
				fh.LastActiveSegID = i
				if j >= spec.SEG_LVL_REF_FRAME {
					fh.SegIDPreSkip = true
				}
			}
		}
	}
}

func (d *Decoder) loopFilterParams(r *bitio.Reader, fh *FrameHeader) {
	if fh.CodedLossless || fh.AllowIntrabc {
		fh.LoopFilterLevel[0], fh.LoopFilterLevel[1] = 0, 0
		fh.LoopFilterRefDeltas = [spec.TOTAL_REFS_PER_FRAME]int{1, 0, 0, 0, -1, 0, -1, -1}
		fh.LoopFilterModeDeltas = [2]int{}
		return
	}
	fh.LoopFilterLevel[0] = r.F(6)
	fh.LoopFilterLevel[1] = r.F(6)
	if d.seq.NumPlanes > 1 && (fh.LoopFilterLevel[0] != 0 || fh.LoopFilterLevel[1] != 0) {
		fh.LoopFilterLevel[2] = r.F(6)
		fh.LoopFilterLevel[3] = r.F(6)
	}
	fh.LoopFilterSharpness = r.F(3)
	fh.LoopFilterDeltaEnabled = r.Bool()
	if fh.LoopFilterDeltaEnabled {
		if r.Bool() {
			for i := 0; i < spec.TOTAL_REFS_PER_FRAME; i++ {
				if r.Bool() {
					fh.LoopFilterRefDeltas[i] = r.SU(7)
				}
			}
			for i := 0; i < 2; i++ {
				if r.Bool() {
					fh.LoopFilterModeDeltas[i] = r.SU(7)
				}
			}
		}
	}
}

func (d *Decoder) cdefParams(r *bitio.Reader, fh *FrameHeader) {
	if fh.CodedLossless || fh.AllowIntrabc || !d.seq.EnableCdef {
		fh.CdefBits = 0
		fh.CdefYPriStrength[0], fh.CdefYSecStrength[0] = 0, 0
		fh.CdefUVPriStrength[0], fh.CdefUVSecStrength[0] = 0, 0
		fh.CdefDamping = 3
		return
	}
	fh.CdefDamping = r.F(2) + 3
	fh.CdefBits = r.F(2)
	for i := 0; i < 1<<uint(fh.CdefBits); i++ {
		fh.CdefYPriStrength[i] = r.F(4)
		fh.CdefYSecStrength[i] = r.F(2)
		if fh.CdefYSecStrength[i] == 3 {
			fh.CdefYSecStrength[i]++
		}
		if d.seq.NumPlanes > 1 {
			fh.CdefUVPriStrength[i] = r.F(4)
			fh.CdefUVSecStrength[i] = r.F(2)
			if fh.CdefUVSecStrength[i] == 3 {
				fh.CdefUVSecStrength[i]++
			}
		}
	}
}

func (d *Decoder) lrParams(r *bitio.Reader, fh *FrameHeader) {
	fh.FrameRestorationType = [3]int{}
	fh.UsesLr = false
	if fh.AllLossless || fh.AllowIntrabc || !d.seq.EnableRestoration {
		return
	}
	usesChromaLr := false
	for i := 0; i < d.seq.NumPlanes; i++ {
		t := int(spec.Remap_Lr_Type[r.F(2)])
		fh.FrameRestorationType[i] = t
		if t != spec.RESTORE_NONE {
			fh.UsesLr = true
			if i > 0 {
				usesChromaLr = true
			}
		}
	}
	if fh.UsesLr {
		shift := 0
		if d.seq.Use128x128 {
			shift = r.F(1) + 1
		} else {
			shift = r.F(1)
			if shift != 0 {
				shift += r.F(1)
			}
		}
		fh.LoopRestorationSize[0] = spec.RESTORATION_TILESIZE_MAX >> uint(2-shift)
		uvShift := 0
		if d.seq.SubsamplingX != 0 && d.seq.SubsamplingY != 0 && usesChromaLr {
			uvShift = r.F(1)
		}
		fh.LoopRestorationSize[1] = fh.LoopRestorationSize[0] >> uint(uvShift)
		fh.LoopRestorationSize[2] = fh.LoopRestorationSize[0] >> uint(uvShift)
	}
}

func (d *Decoder) skipModeParams(r *bitio.Reader, fh *FrameHeader) {
	allowed := false
	if !fh.FrameIsIntra && fh.ReferenceSelect && d.seq.EnableOrderHint {
		fwdIdx, bwdIdx := -1, -1
		var fwdHint, bwdHint int
		for i := 0; i < spec.REFS_PER_FRAME; i++ {
			h := d.refs[fh.RefFrameIdx[i]].orderHint
			if d.getRelativeDist(h, fh.OrderHint) < 0 {
				if fwdIdx < 0 || d.getRelativeDist(h, fwdHint) > 0 {
					fwdIdx, fwdHint = i, h
				}
			} else if d.getRelativeDist(h, fh.OrderHint) > 0 {
				if bwdIdx < 0 || d.getRelativeDist(h, bwdHint) < 0 {
					bwdIdx, bwdHint = i, h
				}
			}
		}
		switch {
		case fwdIdx < 0:
		case bwdIdx >= 0:
			allowed = true
			fh.SkipModeFrame[0] = spec.LAST_FRAME + min(fwdIdx, bwdIdx)
			fh.SkipModeFrame[1] = spec.LAST_FRAME + max(fwdIdx, bwdIdx)
		default:
			sfIdx, sfHint := -1, 0
			for i := 0; i < spec.REFS_PER_FRAME; i++ {
				h := d.refs[fh.RefFrameIdx[i]].orderHint
				if d.getRelativeDist(h, fwdHint) < 0 {
					if sfIdx < 0 || d.getRelativeDist(h, sfHint) > 0 {
						sfIdx, sfHint = i, h
					}
				}
			}
			if sfIdx >= 0 {
				allowed = true
				fh.SkipModeFrame[0] = spec.LAST_FRAME + min(fwdIdx, sfIdx)
				fh.SkipModeFrame[1] = spec.LAST_FRAME + max(fwdIdx, sfIdx)
			}
		}
	}
	if allowed {
		fh.SkipModePresent = r.Bool()
	} else {
		fh.SkipModePresent = false
	}
}

func (d *Decoder) globalMotionParams(r *bitio.Reader, fh *FrameHeader, prevGm *[spec.TOTAL_REFS_PER_FRAME][6]int) {
	for ref := spec.LAST_FRAME; ref <= spec.ALTREF_FRAME; ref++ {
		fh.GmType[ref] = spec.IDENTITY
		for i := 0; i < 6; i++ {
			if i%3 == 2 {
				fh.GmParams[ref][i] = 1 << spec.WARPEDMODEL_PREC_BITS
			} else {
				fh.GmParams[ref][i] = 0
			}
		}
	}
	if fh.FrameIsIntra {
		return
	}
	for ref := spec.LAST_FRAME; ref <= spec.ALTREF_FRAME; ref++ {
		typ := spec.IDENTITY
		if r.Bool() {
			if r.Bool() {
				typ = spec.ROTZOOM
			} else if r.Bool() {
				typ = spec.TRANSLATION
			} else {
				typ = spec.AFFINE
			}
		}
		fh.GmType[ref] = typ
		if typ >= spec.ROTZOOM {
			d.readGlobalParam(r, fh, prevGm, typ, ref, 2)
			d.readGlobalParam(r, fh, prevGm, typ, ref, 3)
			if typ == spec.AFFINE {
				d.readGlobalParam(r, fh, prevGm, typ, ref, 4)
				d.readGlobalParam(r, fh, prevGm, typ, ref, 5)
			} else {
				fh.GmParams[ref][4] = -fh.GmParams[ref][3]
				fh.GmParams[ref][5] = fh.GmParams[ref][2]
			}
		}
		if typ >= spec.TRANSLATION {
			d.readGlobalParam(r, fh, prevGm, typ, ref, 0)
			d.readGlobalParam(r, fh, prevGm, typ, ref, 1)
		}
	}
}

func (d *Decoder) readGlobalParam(r *bitio.Reader, fh *FrameHeader, prevGm *[spec.TOTAL_REFS_PER_FRAME][6]int, typ, ref, idx int) {
	absBits := spec.GM_ABS_ALPHA_BITS
	precBits := spec.GM_ALPHA_PREC_BITS
	if idx < 2 {
		if typ == spec.TRANSLATION {
			hp := 0
			if !fh.AllowHighPrecisionMv {
				hp = 1
			}
			absBits = spec.GM_ABS_TRANS_ONLY_BITS - hp
			precBits = spec.GM_TRANS_ONLY_PREC_BITS - hp
		} else {
			absBits = spec.GM_ABS_TRANS_BITS
			precBits = spec.GM_TRANS_PREC_BITS
		}
	}
	precDiff := spec.WARPEDMODEL_PREC_BITS - precBits
	round, sub := 0, 0
	if idx%3 == 2 {
		round = 1 << spec.WARPEDMODEL_PREC_BITS
		sub = 1 << uint(precBits)
	}
	mx := 1 << uint(absBits)
	rr := (prevGm[ref][idx] >> uint(precDiff)) - sub
	fh.GmParams[ref][idx] = (decodeSignedSubexpWithRef(r, -mx, mx+1, rr) << uint(precDiff)) + round
}

func decodeSignedSubexpWithRef(r *bitio.Reader, low, high, ref int) int {
	return decodeUnsignedSubexpWithRef(r, high-low, ref-low) + low
}

func decodeUnsignedSubexpWithRef(r *bitio.Reader, mx, ref int) int {
	v := decodeSubexp(r, mx)
	if (ref << 1) <= mx {
		return inverseRecenter(ref, v)
	}
	return mx - 1 - inverseRecenter(mx-1-ref, v)
}

func decodeSubexp(r *bitio.Reader, numSyms int) int {
	i, mk, k := 0, 0, 3
	for {
		b2 := k
		if i != 0 {
			b2 = k + i - 1
		}
		a := 1 << uint(b2)
		if numSyms <= mk+3*a {
			return r.NS(numSyms-mk) + mk
		}
		if r.Bool() {
			i++
			mk += a
		} else {
			return r.F(b2) + mk
		}
	}
}

func inverseRecenter(r, v int) int {
	switch {
	case v > 2*r:
		return v
	case v&1 != 0:
		return r - ((v + 1) >> 1)
	default:
		return r + (v >> 1)
	}
}

func (d *Decoder) filmGrainParams(r *bitio.Reader, fh *FrameHeader) {
	g := &fh.FilmGrain
	if !d.seq.FilmGrainParamsPresent || (!fh.ShowFrame && !fh.ShowableFrame) {
		*g = FilmGrainParams{}
		return
	}
	g.ApplyGrain = r.Bool()
	if !g.ApplyGrain {
		*g = FilmGrainParams{}
		return
	}
	g.GrainSeed = r.F(16)
	if fh.FrameType == spec.INTER_FRAME {
		g.UpdateGrain = r.Bool()
	} else {
		g.UpdateGrain = true
	}
	if !g.UpdateGrain {
		idx := r.F(3)
		fh.grainRefBad = true
		for _, s := range fh.RefFrameIdx {
			if s == idx {
				fh.grainRefBad = false
			}
		}
		seed := g.GrainSeed
		// it is a requirement that idx is one of ref_frame_idx
		*g = d.refs[idx].grain
		g.GrainSeed = seed
		return
	}
	g.NumYPoints = r.F(4)
	for i := 0; i < g.NumYPoints; i++ {
		g.PointYValue[i] = r.F(8)
		g.PointYScaling[i] = r.F(8)
	}
	if d.seq.MonoChrome {
		g.ChromaScalingFromLuma = false
	} else {
		g.ChromaScalingFromLuma = r.Bool()
	}
	if d.seq.MonoChrome || g.ChromaScalingFromLuma ||
		(d.seq.SubsamplingX == 1 && d.seq.SubsamplingY == 1 && g.NumYPoints == 0) {
		g.NumCbPoints, g.NumCrPoints = 0, 0
	} else {
		g.NumCbPoints = r.F(4)
		for i := 0; i < g.NumCbPoints; i++ {
			g.PointCbValue[i] = r.F(8)
			g.PointCbScaling[i] = r.F(8)
		}
		g.NumCrPoints = r.F(4)
		for i := 0; i < g.NumCrPoints; i++ {
			g.PointCrValue[i] = r.F(8)
			g.PointCrScaling[i] = r.F(8)
		}
	}
	g.GrainScalingMinus8 = r.F(2)
	g.ArCoeffLag = r.F(2)
	numPosLuma := 2 * g.ArCoeffLag * (g.ArCoeffLag + 1)
	numPosChroma := numPosLuma
	if g.NumYPoints != 0 {
		numPosChroma = numPosLuma + 1
		for i := 0; i < numPosLuma; i++ {
			g.ArCoeffsYPlus128[i] = r.F(8)
		}
	}
	if g.ChromaScalingFromLuma || g.NumCbPoints != 0 {
		for i := 0; i < numPosChroma; i++ {
			g.ArCoeffsCbPlus128[i] = r.F(8)
		}
	}
	if g.ChromaScalingFromLuma || g.NumCrPoints != 0 {
		for i := 0; i < numPosChroma; i++ {
			g.ArCoeffsCrPlus128[i] = r.F(8)
		}
	}
	g.ArCoeffShiftMinus6 = r.F(2)
	g.GrainScaleShift = r.F(2)
	if g.NumCbPoints != 0 {
		g.CbMult = r.F(8)
		g.CbLumaMult = r.F(8)
		g.CbOffset = r.F(9)
	}
	if g.NumCrPoints != 0 {
		g.CrMult = r.F(8)
		g.CrLumaMult = r.F(8)
		g.CrOffset = r.F(9)
	}
	g.OverlapFlag = r.Bool()
	g.ClipToRestrictedRange = r.Bool()
}

// getQIndex implements get_qindex( ignoreDeltaQ, segmentId ).
func getQIndex(fh *FrameHeader, ignoreDeltaQ bool, segmentID int, currentQIndex int) int {
	if fh.SegmentationEnabled && fh.FeatureEnabled[segmentID][spec.SEG_LVL_ALT_Q] {
		data := fh.FeatureData[segmentID][spec.SEG_LVL_ALT_Q]
		q := fh.BaseQIdx + data
		if !ignoreDeltaQ && fh.DeltaQPresent {
			q = currentQIndex + data
		}
		return clip3(0, 255, q)
	}
	if !ignoreDeltaQ && fh.DeltaQPresent {
		return currentQIndex
	}
	return fh.BaseQIdx
}

func clip3(lo, hi, v int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// checkFilmGrain enforces the film_grain_params conformance requirements
// that the grain synthesis relies on (point counts, increasing values).
func (d *Decoder) checkFilmGrain(g *FilmGrainParams) error {
	if !g.ApplyGrain {
		return nil
	}
	if g.NumYPoints > 14 || g.NumCbPoints > 10 || g.NumCrPoints > 10 {
		return invalidf("film grain: %d/%d/%d scaling points", g.NumYPoints, g.NumCbPoints, g.NumCrPoints)
	}
	inc := func(v []int) bool {
		for i := 1; i < len(v); i++ {
			if v[i] <= v[i-1] {
				return false
			}
		}
		return true
	}
	if !inc(g.PointYValue[:g.NumYPoints]) || !inc(g.PointCbValue[:g.NumCbPoints]) || !inc(g.PointCrValue[:g.NumCrPoints]) {
		return invalidf("film grain: scaling point values not increasing")
	}
	if d.seq.SubsamplingX == 1 && d.seq.SubsamplingY == 1 && (g.NumCbPoints == 0) != (g.NumCrPoints == 0) {
		return invalidf("film grain: 4:2:0 with only one chroma plane scaled")
	}
	return nil
}

// checkTrailingBits checks trailing_bits() up to the next byte boundary:
// a one bit followed by zeros (libaom av1_check_trailing_bits).
func checkTrailingBits(r *bitio.Reader, what string) error {
	n := 8 - r.Pos()%8
	if v := r.F(n); v != 1<<uint(n-1) || r.Err != nil {
		return invalidf("%s trailing bits invalid", what)
	}
	return nil
}

// checkAlignmentZero checks that byte_alignment() bits are zero.
func checkAlignmentZero(r *bitio.Reader) error {
	if n := (8 - r.Pos()%8) % 8; n > 0 && r.F(n) != 0 {
		return invalidf("byte_alignment() is not all 0 bits")
	}
	return nil
}

// resetRefs marks every reference slot empty.
func (d *Decoder) resetRefs() {
	for i := range d.refs {
		d.refs[i].valid = false
		d.refs[i].orderHint = 0
	}
}
