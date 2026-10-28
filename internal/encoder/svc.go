package encoder

import (
	"fmt"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// Scalability modes (AV1 RTC "L<spatial>T<temporal>" structures). Temporal
// layers code a dyadic low-delay pattern where frames of layer t only
// reference frames of layers <= t, so every prefix of layers decodes.
const (
	ScalabilityNone = iota
	ScalabilityL1T2
	ScalabilityL1T3
	ScalabilityL2T1
	ScalabilityL2T2
	ScalabilityL3T3
)

// svcLayers returns the spatial and temporal layer counts of a mode.
func svcLayers(mode int) (spatial, temporal int, err error) {
	switch mode {
	case ScalabilityNone:
		return 1, 1, nil
	case ScalabilityL1T2:
		return 1, 2, nil
	case ScalabilityL1T3:
		return 1, 3, nil
	case ScalabilityL2T1:
		return 2, 1, nil
	case ScalabilityL2T2:
		return 2, 2, nil
	case ScalabilityL3T3:
		return 3, 3, nil
	}
	return 0, 0, fmt.Errorf("%w: scalability mode %d", ErrConfig, mode)
}

// svcState is the encoder-level scalability structure.
type svcState struct {
	spatial, temporal int
	cur               int // spatial layer being planned
}

func (s *svcState) active() bool { return s.spatial*s.temporal > 1 }

// opIdc returns operating_point_idc of every operating point, highest
// quality (all layers) first.
func (s *svcState) opIdc() []int {
	if !s.active() {
		return []int{0}
	}
	var out []int
	for sl := s.spatial; sl >= 1; sl-- {
		for tl := s.temporal; tl >= 1; tl-- {
			out = append(out, ((1<<uint(sl))-1)<<8|((1<<uint(tl))-1))
		}
	}
	return out
}

// tid returns the temporal layer of the frame pos frames after the last
// key frame.
func (s *svcState) tid(pos int) int {
	switch s.temporal {
	case 2:
		return pos & 1
	case 3:
		switch pos & 3 {
		case 0:
			return 0
		case 2:
			return 1
		}
		return 2
	}
	return 0
}

// Reference slots: layer (s, t) with t below the top temporal layer (or
// the only one) keeps its newest frame in inSlot(s, t); every frame of a
// spatial layer below the top also refreshes ilSlot(s), which the next
// spatial layer of the same temporal unit predicts from (inter-layer
// prediction through a scaled reference). L3T3 uses all 8 slots.
func (s *svcState) inSlot(sl, t int) int { return sl*max(s.temporal-1, 1) + t }
func (s *svcState) ilSlot(sl int) int    { return s.spatial*max(s.temporal-1, 1) + sl }

// svcRefs sets the references and reference updates of a non-key frame of
// spatial layer sl and temporal layer tid: in-layer references are the
// slots of temporal layers <= tid of the same spatial layer, newest first
// (LAST, LAST2); the lower spatial layer of the same temporal unit is
// GOLDEN.
func (e *Encoder) svcRefs(fp *frameParams, tid, sl int) {
	g := &e.gop
	s := &e.svc
	type cand struct{ slot, disp int }
	var cs []cand
	maxT := min(tid, s.temporal-2)
	if s.temporal == 1 {
		maxT = 0
	}
	for t := 0; t <= maxT; t++ {
		if sl := s.inSlot(sl, t); g.dpb[sl].valid {
			cs = append(cs, cand{sl, g.dpb[sl].disp})
		}
	}
	if len(cs) == 2 && cs[1].disp > cs[0].disp {
		cs[0], cs[1] = cs[1], cs[0]
	}
	il := -1
	if sl > 0 {
		il = s.ilSlot(sl - 1)
	}
	last := il
	if len(cs) > 0 {
		last = cs[0].slot
	}
	for i := range fp.refFrameIdx {
		fp.refFrameIdx[i] = last
	}
	fp.activeRefs = append(fp.activeRefs[:0], spec.LAST_FRAME)
	if len(cs) > 1 {
		fp.refFrameIdx[spec.LAST2_FRAME-spec.LAST_FRAME] = cs[1].slot
		fp.activeRefs = append(fp.activeRefs, spec.LAST2_FRAME)
	}
	if il >= 0 && il != last {
		fp.refFrameIdx[spec.GOLDEN_FRAME-spec.LAST_FRAME] = il
		fp.activeRefs = append(fp.activeRefs, spec.GOLDEN_FRAME)
	}
	for i, sl := range fp.refFrameIdx {
		fp.refHints[i] = g.dpb[sl].disp & ((1 << uint(e.seq.orderHintBits)) - 1)
	}
	fp.referenceSel = false
	fp.skipModePres = false
	fp.primaryRef = 0
	fp.refreshFlags = 0
	if tid < s.temporal-1 || s.temporal == 1 {
		fp.refreshFlags = 1 << uint(s.inSlot(sl, tid))
	}
	if sl < s.spatial-1 {
		fp.refreshFlags |= 1 << uint(s.ilSlot(sl))
	}
	if s.spatial > 1 {
		// layers of a temporal unit share the order hint
		fp.useRefMvs = false
	}
}

// svcSize sets the coded size of spatial layer sl (each lower layer halves
// both dimensions).
func (e *Encoder) svcSize(fp *frameParams, sl int) {
	k := e.svc.spatial - 1 - sl
	if k == 0 {
		return
	}
	w, h := resizeDim(e.cfg.Width, 8<<uint(k)), resizeDim(e.cfg.Height, 8<<uint(k))
	fp.upW, fp.frameH = w, h
	fp.miCols = 2 * ((w + 7) >> 3)
	fp.miRows = 2 * ((h + 7) >> 3)
	fp.sizeOverride = true
}

// codeSpatialTU codes the spatial layers of one input picture (lowest
// first, each shown) into a single temporal unit.
func (e *Encoder) codeSpatialTU(pic *Picture, pts int64, d int, key bool) (Packet, error) {
	var tu Packet
	for sl := 0; sl < e.svc.spatial; sl++ {
		e.svc.cur = sl
		pk, err := e.codeFrame(pic, pts, d, key && sl == 0, true, b2i(!key || sl > 0))
		e.svc.cur = 0
		if err != nil {
			return Packet{}, err
		}
		data := pk.Data
		if sl > 0 && len(data) >= 2 && data[0] == obuTemporalDelimiter<<3|2 && data[1] == 0 {
			data = data[2:]
		}
		tu.Data = append(tu.Data, data...)
		tu.PTS, tu.Keyframe = pk.PTS, tu.Keyframe || pk.Keyframe
	}
	return tu, nil
}

// svcQ returns the qindex of a frame of temporal layer tid: higher layers
// are not referenced as much and get a coarser quantizer.
func svcQ(q, tid int) int {
	if q == 0 || tid == 0 {
		return q
	}
	return min(max(q+tid*q*svcLayerQPct/100, 1), 255)
}

const svcLayerQPct = 8

// writeOBUExt writes an OBU with an extension header carrying the
// temporal and spatial ids.
func writeOBUExt(dst []byte, obuType, tid, sid int, payload []byte) []byte {
	dst = append(dst, byte(obuType<<3|0x04|0x02), byte(tid<<5|sid<<3))
	dst = bitio.AppendLEB128(dst, uint64(len(payload)), 1)
	return append(dst, payload...)
}

// writeFrameOBU writes a frame (header) OBU, with the layer extension when
// the stream is scalable.
func (e *Encoder) writeFrameOBU(dst []byte, obuType, tid, sid int, payload []byte) []byte {
	if e.svc.active() {
		return writeOBUExt(dst, obuType, tid, sid, payload)
	}
	return writeOBU(dst, obuType, payload)
}
