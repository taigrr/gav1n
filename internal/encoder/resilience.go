package encoder

import (
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/dsp/fg"
	"github.com/taigrr/gav1n/internal/spec"
)

// ToolConfig selects the optional frame-level coding tools.
type ToolConfig struct {
	// ErrorResilient codes every inter frame with error_resilient_mode.
	ErrorResilient bool
	// SwitchFrameInterval > 0 codes every n-th shown frame (counted from
	// the last key frame) as an S-frame (low-delay coding only).
	SwitchFrameInterval int
	// ShortRefs uses frame_refs_short_signaling, adopting the derived
	// reference assignment.
	ShortRefs bool
	// StillPicture marks the stream as a single still picture;
	// ReducedStillHeader additionally uses reduced_still_picture_header.
	StillPicture       bool
	ReducedStillHeader bool
	// FilmGrain estimates the source noise and signals film grain.
	FilmGrain bool
	// DenoiseLevel (0..50) denoises the source before coding; with
	// FilmGrain the removed noise is resynthesised by the decoder. 0 with
	// FilmGrain selects 25 (remove the estimated noise exactly).
	DenoiseLevel int
	// FilmGrainTable is a libaom-format film grain table file whose
	// parameters are signalled instead of estimated ones.
	FilmGrainTable string
	// SuperresMode selects superres: 0 off, 1 fixed (SuperresDenom), 2
	// qindex-based (frames with qindex above SuperresQThresh are
	// downscaled, more so the higher the qindex).
	SuperresMode    int
	SuperresDenom   int
	SuperresQThresh int
	// NoIntraBC disables intra block copy on screen content key frames.
	NoIntraBC bool
	// SpeedOverrides / IntraSpeedOverrides adjust the speed preset
	// ("key=value,..." as applySpeedOverrides parses; experiments only).
	SpeedOverrides, IntraSpeedOverrides string
	// Scalability selects a layered (SVC) structure (ScalabilityL1T2...).
	Scalability int
	// ResizeMode codes frames at a reduced size (references of other sizes
	// are used through scaled prediction): 0 off, 1 fixed (ResizeDenom for
	// inter frames, ResizeKFDenom for key frames), 2 random per frame
	// (testing), 3 dynamic (rate control driven, CBR/VBR). Denominators
	// are 8..16; the scale is 8/denom.
	// FwdKF codes key frames as forward key frames: hidden anchors of the
	// preceding mini-GOP, shown later with show_existing_frame.
	FwdKF bool
	// IntraOnlyInterval > 0 codes every n-th shown non-key frame as an
	// INTRA_ONLY_FRAME (refreshing one reference slot).
	IntraOnlyInterval int
	// IntegerMV selects cur_frame_force_integer_mv for inter frames using
	// screen content tools: 0 off, 1 on.
	IntegerMV int
	// SeqScreenContent / SeqIntegerMV fix seq_force_screen_content_tools /
	// seq_force_integer_mv in the sequence header: 0 select per frame
	// (default), 1 forced on, 2 forced off.
	SeqScreenContent, SeqIntegerMV int
	// NoOrderHint codes the sequence with enable_order_hint = 0 (no skip
	// mode, distance compound or temporal MV projection).
	NoOrderHint bool
	// SB128 uses 128x128 superblocks.
	SB128         bool
	ResizeMode    int
	ResizeDenom   int
	ResizeKFDenom int
	// Level forces seq_level_idx+1 (0 = pick from Annex A limits);
	// HighTier selects seq_tier 1 when the level has one.
	Level    int
	HighTier bool
	// TimingInfo writes timing_info (FPSNum/FPSDen); DecoderModel also
	// writes decoder_model_info and per operating point buffer delays;
	// DisplayDelay signals initial_display_delay.
	TimingInfo, DecoderModel, DisplayDelay bool
	// Metadata holds metadata OBU payloads repeated in every key frame
	// temporal unit (e.g. HDR mastering display / content light level).
	Metadata [][]byte
}

// encExt is the encoder state of the frame-level tools.
type encExt struct {
	grain  grainState
	sr     superresState
	resize resizeState
}

// setupTools validates ToolConfig and sets the sequence header flags.
func (e *Encoder) setupTools() error {
	c := &e.cfg.ToolConfig
	s := &e.seq
	if c.ReducedStillHeader {
		c.StillPicture = true
	}
	if c.StillPicture {
		s.stillPicture = true
		c.ErrorResilient, c.SwitchFrameInterval, c.ShortRefs = false, 0, false
	}
	if c.ReducedStillHeader {
		s.reducedStill = true
		s.orderHint, s.refFrameMvs, s.jntComp = false, false, false
		s.interIntra, s.masked, s.warped, s.dualFilter = false, false, false, false
		s.orderHintBits = 0
	}
	if c.NoOrderHint {
		s.orderHint, s.refFrameMvs, s.jntComp = false, false, false
		s.orderHintBits = 0
		c.ShortRefs = false
	}
	if c.DenoiseLevel < 0 || c.DenoiseLevel > 50 {
		return fmt.Errorf("%w: denoise level %d", ErrConfig, c.DenoiseLevel)
	}
	if c.SwitchFrameInterval < 0 {
		return fmt.Errorf("%w: switch frame interval %d", ErrConfig, c.SwitchFrameInterval)
	}
	switch c.SuperresMode {
	case 0:
	case 1:
		if c.SuperresDenom == 0 {
			c.SuperresDenom = 16
		}
		if c.SuperresDenom < spec.SUPERRES_DENOM_MIN || c.SuperresDenom > spec.SUPERRES_DENOM_MIN+(1<<spec.SUPERRES_DENOM_BITS)-1 {
			return fmt.Errorf("%w: superres denom %d", ErrConfig, c.SuperresDenom)
		}
		s.superres = true
	case 2:
		if c.SuperresQThresh == 0 {
			c.SuperresQThresh = 128
		}
		s.superres = true
	default:
		return fmt.Errorf("%w: superres mode %d", ErrConfig, c.SuperresMode)
	}
	s.use128 = c.SB128
	switch c.ResizeMode {
	case 0, 2, 3:
	case 1:
		if c.ResizeDenom == 0 {
			c.ResizeDenom = 16
		}
		if c.ResizeKFDenom == 0 {
			c.ResizeKFDenom = c.ResizeDenom
		}
	default:
		return fmt.Errorf("%w: resize mode %d", ErrConfig, c.ResizeMode)
	}
	for _, d := range []int{c.ResizeDenom, c.ResizeKFDenom} {
		if d != 0 && (d < 8 || d > 16) {
			return fmt.Errorf("%w: resize denom %d", ErrConfig, d)
		}
	}
	if c.ResizeMode != 0 && (c.StillPicture || c.ReducedStillHeader) {
		c.ResizeMode = 0
	}
	if c.FilmGrainTable != "" {
		t, err := loadGrainTable(c.FilmGrainTable)
		if err != nil {
			return fmt.Errorf("%w: film grain table: %v", ErrConfig, err)
		}
		e.ext.grain.table = t
	}
	s.filmGrain = c.FilmGrain || c.FilmGrainTable != ""
	return nil
}

// seqExt holds sequence header fields for still pictures and film grain.
type seqExt struct {
	stillPicture bool
	reducedStill bool // reduced_still_picture_header
	filmGrain    bool // film_grain_params_present
}

// frameExt holds the frame header fields of the frame-level tools
// (switch frames, short reference signaling, superres, intrabc, grain).
type frameExt struct {
	sizeOverride  bool // frame_size_override_flag
	refsShort     bool // frame_refs_short_signaling
	lastIdx       int
	goldIdx       int
	superresDenom int                         // SuperresDenom (0 = superres off)
	upW, frameH   int                         // UpscaledWidth, FrameHeight (0: sequence size)
	refSizes      [spec.REFS_PER_FRAME][2]int // UpscaledWidth, FrameHeight of ref_frame_idx[i]
	allowIntrabc  bool
	forceIntMv    bool // cur_frame_force_integer_mv (inter frames)
	frameID       int  // current_frame_id
	refFrameIDs   [spec.REFS_PER_FRAME]int
	removalTime   int        // buffer_removal_time
	tid           int        // temporal_id
	fullPic       *Picture   // superres: full-size source (loop restoration)
	grain         *fg.Params // nil: apply_grain = 0
	updateGrain   bool
	grainRefIdx   int
}

// writeFrameRefs writes frame_refs_short_signaling and ref_frame_idx.
func (f *frameParams) writeFrameRefs(w *bitio.Writer, s *seqParams) {
	if s.orderHint {
		w.Bool(f.refsShort)
		if f.refsShort {
			w.F(f.lastIdx, 3)
			w.F(f.goldIdx, 3)
		}
	}
	for i := 0; i < spec.REFS_PER_FRAME; i++ {
		if !f.refsShort {
			w.F(f.refFrameIdx[i], 3)
		}
		if s.frameIDs {
			w.F(f.refIDDelta[i]-1, frameIDDeltaBits) // delta_frame_id_minus_1
		}
	}
}

// setFrameRefs is the spec set_frame_refs process (7.8): it derives
// ref_frame_idx from last/gold indices and the slot order hints.
func setFrameRefs(lastIdx, goldIdx, orderHint, bits int, slotHints [spec.NUM_REF_FRAMES]int) (refs [spec.REFS_PER_FRAME]int, ok bool) {
	rel := func(a, b int) int {
		diff := a - b
		m := 1 << uint(bits-1)
		return (diff & (m - 1)) - (diff & m)
	}
	for i := range refs {
		refs[i] = -1
	}
	refs[0] = lastIdx
	refs[spec.GOLDEN_FRAME-spec.LAST_FRAME] = goldIdx
	var used [spec.NUM_REF_FRAMES]bool
	used[lastIdx], used[goldIdx] = true, true
	cur := 1 << uint(bits-1)
	var sh [spec.NUM_REF_FRAMES]int
	for i := range sh {
		sh[i] = cur + rel(slotHints[i], orderHint)
	}
	if sh[lastIdx] >= cur || sh[goldIdx] >= cur {
		return refs, false
	}
	latestBackward := func() int {
		ref, best := -1, 0
		for i, h := range sh {
			if !used[i] && h >= cur && (ref < 0 || h >= best) {
				ref, best = i, h
			}
		}
		return ref
	}
	earliestBackward := func() int {
		ref, best := -1, 0
		for i, h := range sh {
			if !used[i] && h >= cur && (ref < 0 || h < best) {
				ref, best = i, h
			}
		}
		return ref
	}
	latestForward := func() int {
		ref, best := -1, 0
		for i, h := range sh {
			if !used[i] && h < cur && (ref < 0 || h >= best) {
				ref, best = i, h
			}
		}
		return ref
	}
	if r := latestBackward(); r >= 0 {
		refs[spec.ALTREF_FRAME-spec.LAST_FRAME] = r
		used[r] = true
	}
	if r := earliestBackward(); r >= 0 {
		refs[spec.BWDREF_FRAME-spec.LAST_FRAME] = r
		used[r] = true
	}
	if r := earliestBackward(); r >= 0 {
		refs[spec.ALTREF2_FRAME-spec.LAST_FRAME] = r
		used[r] = true
	}
	for _, rf := range [...]int{spec.LAST2_FRAME, spec.LAST3_FRAME, spec.BWDREF_FRAME, spec.ALTREF2_FRAME, spec.ALTREF_FRAME} {
		if refs[rf-spec.LAST_FRAME] < 0 {
			if r := latestForward(); r >= 0 {
				refs[rf-spec.LAST_FRAME] = r
				used[r] = true
			}
		}
	}
	ref, best := -1, 0
	for i, h := range sh {
		if ref < 0 || h < best {
			ref, best = i, h
		}
	}
	for i := range refs {
		if refs[i] < 0 {
			refs[i] = ref
		}
	}
	return refs, true
}

// slotHints returns RefOrderHint for every DPB slot.
func (e *Encoder) slotHints() (h [spec.NUM_REF_FRAMES]int) {
	m := (1 << uint(e.seq.orderHintBits)) - 1
	for i, s := range e.gop.dpb {
		h[i] = s.disp & m
	}
	return
}

// applyFrameTools sets the error resilience, switch frame and short
// reference signaling fields of an inter frame planned at display index d.
// It returns true when the frame was turned into a switch frame.
func (e *Encoder) applyFrameTools(fp *frameParams, d int, show bool) bool {
	if fp.frameIsIntra {
		return false
	}
	hints := e.slotHints()
	sframe := e.cfg.SwitchFrameInterval > 0 && show && d > e.gop.lastKey &&
		(d-e.gop.lastKey)%e.cfg.SwitchFrameInterval == 0 && !e.pendingHidden()
	if sframe {
		fp.frameType = spec.SWITCH_FRAME
		fp.refreshFlags = allFrames
		fp.sizeOverride = true
	}
	if sframe || e.cfg.ErrorResilient {
		fp.errorRes = true
		fp.primaryRef = spec.PRIMARY_REF_NONE
		fp.useRefMvs = false
		fp.refOrderHint = hints
		fp.allowWarped = false
	}
	if e.seq.orderHint && e.cfg.ShortRefs {
		last := fp.refFrameIdx[0]
		gold := fp.refFrameIdx[spec.GOLDEN_FRAME-spec.LAST_FRAME]
		if refs, ok := setFrameRefs(last, gold, fp.orderHint, e.seq.orderHintBits, hints); ok {
			if refs != fp.refFrameIdx {
				e.adoptRefs(fp, refs, hints)
			}
			fp.refsShort, fp.lastIdx, fp.goldIdx = true, last, gold
		}
	}
	return sframe
}

// adoptRefs replaces the reference assignment by refs (as derived by
// set_frame_refs) and recomputes the dependent fields.
func (e *Encoder) adoptRefs(fp *frameParams, refs [spec.REFS_PER_FRAME]int, hints [spec.NUM_REF_FRAMES]int) {
	fp.refFrameIdx = refs
	used := map[int]bool{}
	var active []int
	for _, r := range fp.activeRefs {
		s := refs[r-spec.LAST_FRAME]
		if !used[s] {
			used[s] = true
			active = append(active, r)
		}
	}
	if len(active) == 0 {
		active = append(active, spec.LAST_FRAME)
	}
	fp.activeRefs = active
	past, fut := false, false
	for i, sl := range refs {
		fp.refHints[i] = hints[sl]
		dist := e.relHint(hints[sl], fp.orderHint)
		past = past || dist < 0
		fut = fut || dist > 0
	}
	fp.referenceSel = past && fut
	fp.skipModePres = fp.skipModeAllowed(&e.seq)
}

// checkStill rejects a second picture in still picture mode.
func (e *Encoder) checkStill(d int) error {
	if e.seq.stillPicture && d > 0 {
		return fmt.Errorf("%w: still picture streams hold a single frame", ErrConfig)
	}
	return nil
}

func (e *Encoder) relHint(a, b int) int {
	diff := a - b
	m := 1 << uint(e.seq.orderHintBits-1)
	return (diff & (m - 1)) - (diff & m)
}

func (e *Encoder) pendingHidden() bool {
	for _, s := range e.gop.dpb {
		if s.valid && s.pending {
			return true
		}
	}
	return false
}
