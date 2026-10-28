package encoder

// Frame id numbers (frame_id_numbers_present_flag): 16-bit ids with a 15
// bit delta window, so references up to 32767 frames back stay valid.
const (
	frameIDBits      = 16
	frameIDDeltaBits = 15
)

// assignFrameID numbers the next coded frame and the frame id deltas of
// its references.
func (e *Encoder) assignFrameID(fp *frameParams) {
	if !e.seq.frameIDs {
		return
	}
	g := &e.gop
	g.frameID = (g.frameID + 1) & (1<<frameIDBits - 1)
	fp.frameID = g.frameID
	if fp.frameIsIntra {
		return
	}
	for i, sl := range fp.refFrameIdx {
		d := (fp.frameID - g.dpb[sl].frameID) & (1<<frameIDBits - 1)
		fp.refIDDelta[i] = min(max(d, 1), 1<<frameIDDeltaBits)
	}
}

// primaryRefMode selects how inter frames pick primary_ref_frame: 0 always
// LAST, 1 the most recently coded reference of the same pyramid layer
// (libaom choose_primary_ref_frame), else LAST.
var primaryRefMode = envPct("GAV1N_PRIMARYREF", 1)

// pickPrimaryRef returns the reference whose CDFs (and other saved state)
// the frame loads: the newest reference coded at the same pyramid layer,
// which has the most similar statistics, else LAST.
func (e *Encoder) pickPrimaryRef(fp *frameParams, layer int) int {
	g := &e.gop
	best, bestCoded := 0, -1
	for i, sl := range fp.refFrameIdx {
		s := &g.dpb[sl]
		if s.valid && !s.key && s.layer == layer && s.coded > bestCoded {
			best, bestCoded = i, s.coded
		}
	}
	return best
}
