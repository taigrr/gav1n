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
	}
	return 0, 0, fmt.Errorf("%w: scalability mode %d", ErrConfig, mode)
}

// svcState is the encoder-level scalability structure.
type svcState struct {
	spatial, temporal int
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

// svcRefs sets the references and reference updates of a non-key frame of
// temporal layer tid: layer t refreshes slot t (the top layer refreshes
// nothing) and references the slots of layers <= t, newest first.
func (e *Encoder) svcRefs(fp *frameParams, tid int) {
	g := &e.gop
	s := &e.svc
	type cand struct{ slot, disp int }
	var cs []cand
	for sl := 0; sl <= min(tid, s.temporal-2); sl++ {
		if g.dpb[sl].valid {
			cs = append(cs, cand{sl, g.dpb[sl].disp})
		}
	}
	if len(cs) == 2 && cs[1].disp > cs[0].disp {
		cs[0], cs[1] = cs[1], cs[0]
	}
	for i := range fp.refFrameIdx {
		fp.refFrameIdx[i] = cs[0].slot
	}
	fp.activeRefs = append(fp.activeRefs[:0], spec.LAST_FRAME)
	if len(cs) > 1 {
		fp.refFrameIdx[spec.LAST2_FRAME-spec.LAST_FRAME] = cs[1].slot
		fp.activeRefs = append(fp.activeRefs, spec.LAST2_FRAME)
	}
	for i, sl := range fp.refFrameIdx {
		fp.refHints[i] = g.dpb[sl].disp & ((1 << uint(e.seq.orderHintBits)) - 1)
	}
	fp.referenceSel = false
	fp.skipModePres = false
	fp.primaryRef = 0
	fp.refreshFlags = 0
	if tid < s.temporal-1 {
		fp.refreshFlags = 1 << uint(tid)
	}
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
func (e *Encoder) writeFrameOBU(dst []byte, obuType, tid int, payload []byte) []byte {
	if e.svc.active() {
		return writeOBUExt(dst, obuType, tid, 0, payload)
	}
	return writeOBU(dst, obuType, payload)
}
