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
