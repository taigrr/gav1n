package encoder

import (
	"fmt"
	"runtime"
)

// rcState is the encoder-side rate-control glue: first-pass look-ahead
// statistics and scene-cut key frame decisions.
type rcState struct {
	pass1       bool
	out         []fpStats
	prev, prev2 *Picture
	last        *fpStats
	cut         int // display index of the next scene-cut key frame
	planQ       int
}

func (e *Encoder) setupRC() error {
	cfg := &e.cfg
	e.rcs.cut, e.rcs.planQ = -1, -1
	switch cfg.Pass {
	case 0, 2:
	case 1:
		e.rcs.pass1 = true
		return nil
	default:
		return fmt.Errorf("%w: pass %d", ErrConfig, cfg.Pass)
	}
	rated := cfg.RateControl == RCVBR || cfg.RateControl == RCCBR || (cfg.RateControl == RCCRF && cfg.BitrateKbps > 0)
	if !rated && cfg.Pass != 2 {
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
		if e.rc.forcedKey(d, e.gop.lastKey, 64) {
			r.cut = d
		}
		return
	}
	th := e.cfg.Threads
	if th <= 0 {
		th = runtime.GOMAXPROCS(0)
	}
	prev2 := r.prev2
	if e.sp.nonrd {
		prev2 = nil // real-time: no second-reference statistics
	}
	s := firstPass(pic, r.prev, prev2, e.cfg.Width, e.cfg.Height, e.cfg.BitDepth, th)
	if r.pass1 {
		r.out = append(r.out, s)
	} else {
		e.rc.addLookahead(d, s)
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
	e.encodeRC(j, nil)
	return e.assembleJob(j)
}

// encodeRC encodes a planned job with its current q, recoding when the
// rate model asks for it; later jobs that captured the old output reference are
// redirected to the recoded one.
func (e *Encoder) encodeRC(j *frameJob, later []*frameJob) {
	orig := *j.fp
	e.runJob(e.core, j)
	for attempt := 0; j.err == nil; attempt++ {
		nq, again := e.rc.observe(len(j.payload), attempt)
		if !again {
			break
		}
		fp := j.fp
		cur := fp.outRef // the previous attempt's reference handle
		*fp = orig
		fp.outRef = cur
		fp.baseQIdx = nq
		if !j.key {
			fp.highPrecMv = nq < 128 && !fp.forceIntMv
		}
		if old := fp.outRef; old != nil {
			fp.outRef = e.core.newRef()
			for i := range e.dpbRefs {
				if e.dpbRefs[i] == old {
					e.dpbRefs[i] = fp.outRef
				}
			}
			for _, l := range later {
				if l.existing && l.existRef == old {
					l.existRef = fp.outRef
				}
				if l.fp == nil {
					continue
				}
				for i := range l.fp.refPics {
					if l.fp.refPics[i] == old {
						l.fp.refPics[i] = fp.outRef
					}
				}
			}
		}
		j.done = make(chan struct{})
		j.recon = [3][]uint16{} // KeepRecon: keep the recoded frame's reconstruction
		e.runJob(e.core, j)
	}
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

// codeGroupRC codes a mini-GOP (and the pending key frame) under rate
// control in coding order with per-frame feedback. Runs of consecutive
// non-reference leaves share one look-ahead q solve and are encoded
// frame-parallel; the decisions never depend on the thread count.
func (e *Encoder) codeGroupRC(out []Packet, key *queuedPic, keyDelta int, plan []planStep, q []queuedPic, pics []*Picture) ([]Packet, error) {
	var frames []rcFrame
	var shown []int
	if key != nil {
		frames = append(frames, e.rcFrameFor(true, true, 0, key.disp, keyDelta, e.tplActive))
		shown = append(shown, key.disp)
	}
	isLeaf := make([]bool, len(plan))
	for i, st := range plan {
		if st.show {
			continue
		}
		f := e.rcFrameFor(false, !st.hidden, st.layer, q[st.idx].disp, st.qDelta, e.tplActive)
		isLeaf[i] = f.kind == rcLeaf && noLeafRefs
		frames = append(frames, f)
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
	emit := func(j *frameJob) error {
		pk, err := e.assembleJob(j)
		if err != nil {
			return err
		}
		if j.show || j.existing {
			out = append(out, pk)
		}
		return nil
	}
	for i := 0; i < len(plan); {
		st := plan[i]
		it := &q[st.idx]
		if st.show {
			j := e.planShowExisting(it.pts, it.disp)
			e.runJob(e.core, j)
			if err := emit(j); err != nil {
				return nil, err
			}
			i++
			continue
		}
		n := 1
		for isLeaf[i] && i+n < len(plan) && isLeaf[i+n] {
			n++
		}
		if n == 1 || !e.rc.allSeen() {
			j := e.planFrame(pics[st.idx], it.pts, it.disp, false, !st.hidden, st.layer)
			if st.hidden {
				j.pts = 0
			}
			e.encodeRC(j, nil)
			if err := emit(j); err != nil {
				return nil, err
			}
			i++
			continue
		}
		qs := e.rc.planAhead()[:n]
		wave := make([]*frameJob, n)
		for k := range wave {
			s := plan[i+k]
			w := &q[s.idx]
			e.rcs.planQ = qs[k]
			wave[k] = e.planFrame(pics[s.idx], w.pts, w.disp, false, true, s.layer)
		}
		e.rcs.planQ = -1
		e.runJobs(wave)
		for _, j := range wave {
			if j.err == nil {
				e.rc.prepare(j.fp.baseQIdx)
				if nq, again := e.rc.observe(len(j.payload), 0); again {
					e.setJobQ(j, nq)
					j.done = make(chan struct{})
					j.recon = [3][]uint16{}
					e.runJob(e.core, j)
				}
			}
			if err := emit(j); err != nil {
				return nil, err
			}
		}
		i += n
	}
	e.qDelta = 0
	e.tplActive = false
	last := copyPicture(&q[len(q)-1].pic)
	e.gop.prevSrc = &last
	return out, nil
}

// setJobQ sets the qindex of a planned (not yet encoded) job.
func (e *Encoder) setJobQ(j *frameJob, q int) {
	j.fp.baseQIdx = q
	if !j.key {
		j.fp.highPrecMv = q < 128 && !j.fp.forceIntMv
	}
}
