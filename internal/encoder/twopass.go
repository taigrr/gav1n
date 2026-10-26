package encoder

import (
	"fmt"
	"os"
	"runtime"
)

// rcState is the encoder-side rate-control glue: first-pass look-ahead
// statistics and scene-cut key frame decisions.
type rcState struct {
	pass1       bool
	out         []fpStats
	prev, prev2 *Picture
	last        *fpStats
	cut         int
}

func (e *Encoder) setupRC() error {
	cfg := &e.cfg
	e.rcs.cut = -1
	switch cfg.Pass {
	case 0, 2:
	case 1:
		e.rcs.pass1 = true
		return nil
	default:
		return fmt.Errorf("%w: pass %d", ErrConfig, cfg.Pass)
	}
	rated := cfg.RateControl == RCVBR || cfg.RateControl == RCCBR || (cfg.RateControl == RCCRF && cfg.BitrateKbps > 0)
	if !rated && cfg.Pass != 2 && os.Getenv("GAV1N_RC") == "" {
		return nil
	}
	if (cfg.RateControl == RCVBR || cfg.RateControl == RCCBR) && cfg.BitrateKbps <= 0 {
		return fmt.Errorf("%w: bitrate required", ErrConfig)
	}
	e.rc = newRateControl(cfg)
	if cfg.Pass == 2 {
		st, err := unmarshalStats(cfg.Stats)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrConfig, err)
		}
		e.rc.setTwoPass(st)
	}
	return nil
}

// FirstPassStats returns the statistics collected by a Pass 1 encoder.
func (e *Encoder) FirstPassStats() []byte { return marshalStats(e.rcs.out) }

func lumaCopy(p *Picture) *Picture {
	c := &Picture{Stride: p.Stride}
	if p.Pix8[0] != nil {
		c.Pix8[0] = append([]uint8(nil), p.Pix8[0]...)
	} else {
		c.Pix16[0] = append([]uint16(nil), p.Pix16[0]...)
	}
	return c
}

// rcArrive runs the first-pass analysis of an input frame (pass 1 and
// one-pass look-ahead) and the scene-cut test.
func (e *Encoder) rcArrive(pic *Picture, d int) {
	r := &e.rcs
	if !r.pass1 && e.rc == nil {
		return
	}
	if e.rc != nil && e.rc.stats != nil {
		if e.rc.forcedKey(d, e.gop.lastKey) {
			r.cut = d
		}
		return
	}
	th := e.cfg.Threads
	if th <= 0 {
		th = runtime.GOMAXPROCS(0)
	}
	s := firstPass(pic, r.prev, r.prev2, e.cfg.Width, e.cfg.Height, e.cfg.BitDepth, th)
	if os.Getenv("GAV1N_FPDBG") != "" {
		fmt.Fprintf(os.Stderr, "fp %d %+v\n", d, s)
	}
	if r.pass1 {
		r.out = append(r.out, s)
	} else {
		e.rc.addLookahead(d, s)
		if d-e.gop.lastKey >= 4 && sceneCut(r.last, &s, nil) {
			r.cut = d
		}
	}
	r.last = &s
	r.prev2, r.prev = r.prev, lumaCopy(pic)
}

// rcFrameFor describes a frame for rate control.
func (e *Encoder) rcFrameFor(key, show bool, layer, d, tplDq int, tpl bool) rcFrame {
	kind, layer, golden := e.classify(key, show, layer, d)
	return rcFrame{kind: kind, layer: layer, disp: d, cplx: e.rc.cplxFor(d, key), tpl: tpl, tplDq: tplDq,
		golden: golden, lowDelay: e.gopSize() <= 1}
}

// codeJobRC plans, encodes (with recodes) and assembles one frame of the
// current rate-control group.
func (e *Encoder) codeJobRC(pic *Picture, pts int64, d int, key, show bool, layer int) (Packet, error) {
	j := e.planFrame(pic, pts, d, key, show, layer)
	orig := *j.fp
	e.runJob(e.core, j)
	for attempt := 0; j.err == nil; attempt++ {
		nq, again := e.rc.observe(len(j.payload), attempt)
		if !again {
			break
		}
		fp := j.fp
		*fp = orig
		fp.baseQIdx = nq
		if !key {
			fp.highPrecMv = nq < 128
		}
		if old := fp.outRef; old != nil {
			fp.outRef = e.core.newRef()
			for i := range e.dpbRefs {
				if e.dpbRefs[i] == old {
					e.dpbRefs[i] = fp.outRef
				}
			}
		}
		j.done = make(chan struct{})
		e.runJob(e.core, j)
	}
	return e.assembleJob(j)
}

// classify returns the rate-control kind, effective layer and golden flag
// of a frame.
func (e *Encoder) classify(key, show bool, layer, d int) (rcFrameKind, int, bool) {
	kind := rcInter
	switch {
	case key:
		kind = rcKey
	case !show && layer == 0:
		kind = rcAltref
	case show && e.gopSize() > 1 && layer >= 2:
		kind = rcLeaf
	}
	golden := !key && e.gopSize() <= 1 && (d-e.gop.lastKey)%16 == 0
	if e.gopSize() <= 1 && !key {
		layer = 1
		if golden {
			kind = rcGolden
		}
	}
	return kind, layer, golden
}

// baseQ is the base qindex used to size TPL and temporal filtering.
func (e *Encoder) baseQ() int {
	if e.rc != nil && e.rc.rated {
		return e.rc.baseLevel()
	}
	return e.cfg.QIndex
}

// codeGroupRC codes a mini-GOP (and the pending key frame) serially under
// rate control.
func (e *Encoder) codeGroupRC(out []Packet, key *queuedPic, keyDelta int, plan []planStep, q []queuedPic, pics []*Picture) ([]Packet, error) {
	var frames []rcFrame
	var shown []int
	if key != nil {
		frames = append(frames, e.rcFrameFor(true, true, 0, key.disp, keyDelta, e.tplActive))
		shown = append(shown, key.disp)
	}
	for _, st := range plan {
		if st.show {
			continue
		}
		frames = append(frames, e.rcFrameFor(false, !st.hidden, st.layer, q[st.idx].disp, st.qDelta, e.tplActive))
	}
	for i := range q {
		shown = append(shown, q[i].disp)
	}
	e.rc.beginGroup(frames, shown, nil)
	if key != nil {
		pk, err := e.codeJobRC(&key.pic, key.pts, key.disp, true, true, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, pk)
	}
	for _, st := range plan {
		it := &q[st.idx]
		var pk Packet
		var err error
		switch {
		case st.show:
			j := e.planShowExisting(it.pts, it.disp)
			e.runJob(e.core, j)
			pk, err = e.assembleJob(j)
		case st.hidden:
			_, err = e.codeJobRC(pics[st.idx], 0, it.disp, false, false, st.layer)
		default:
			pk, err = e.codeJobRC(pics[st.idx], it.pts, it.disp, false, true, st.layer)
		}
		if err != nil {
			return nil, err
		}
		if !st.hidden || st.show {
			out = append(out, pk)
		}
	}
	e.qDelta = 0
	e.tplActive = false
	last := copyPicture(&q[len(q)-1].pic)
	e.gop.prevSrc = &last
	return out, nil
}
