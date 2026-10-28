package encoder

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"sync/atomic"
	"time"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// dpbSlot tracks what the encoder stored in each reference slot.
type dpbSlot struct {
	valid   bool
	disp    int  // display index of the frame
	key     bool // key frame (kept as golden)
	pending bool // hidden frame not yet shown
	golden  bool // low-delay golden frame (kept like a key frame)
	upW, h  int  // UpscaledWidth, FrameHeight of the frame
	frameID int  // current_frame_id of the frame
	layer   int  // pyramid layer
	coded   int  // coding order index
}

type queuedPic struct {
	pic  Picture
	pts  int64
	disp int
}

type gopState struct {
	frameID    int              // last current_frame_id
	coded      int              // frames planned (coding order)
	tuIdx      int              // temporal units since the key frame (decoder model removal times)
	meta       map[int][][]byte // metadata OBUs per display index (metadata.go)
	dpb        [spec.NUM_REF_FRAMES]dpbSlot
	queue      []queuedPic
	nextDisp   int
	lastKey    int
	recon      [][3][]uint16
	prevSrc    *Picture
	pendingKey *queuedPic
	fwdKey     bool // the queue ends with a forward key frame (ToolConfig.FwdKF)
	// TU being assembled (hidden frames precede the next shown frame)
	tu []byte
}

// ReconFrames returns and clears the recorded reconstructions of shown
// frames in display order (Config.KeepRecon).
func (e *Encoder) ReconFrames() [][3][]uint16 {
	r := e.gop.recon
	e.gop.recon = nil
	return r
}

func copyPicture(p *Picture) Picture {
	var c Picture
	c.Stride = p.Stride
	for i := 0; i < 3; i++ {
		if p.Pix8[i] != nil {
			c.Pix8[i] = append([]uint8(nil), p.Pix8[i]...)
		}
		if p.Pix16[i] != nil {
			c.Pix16[i] = append([]uint16(nil), p.Pix16[i]...)
		}
	}
	return c
}

func (e *Encoder) gopSize() int {
	if e.cfg.GopSize > 1 {
		return min(e.cfg.GopSize, 16)
	}
	return 1
}

func (e *Encoder) isKeyDisp(d int) bool {
	if d == 0 {
		return true
	}
	if e.rcs.cut == d {
		return true
	}
	return e.cfg.KeyInt > 0 && (d-e.gop.lastKey) >= e.cfg.KeyInt
}

// Encode encodes pic (presentation timestamp pts) and returns zero or more
// packets. With GopSize > 1 frames are delayed; call Flush at end of stream.
func (e *Encoder) Encode(pic *Picture, pts int64) ([]Packet, error) {
	g := &e.gop
	d := g.nextDisp
	g.nextDisp++
	if err := e.checkStill(d); err != nil {
		return nil, err
	}
	e.noteMetadata(pic, d)
	pic = e.preprocess(pic, d, pts)
	e.rcArrive(pic, d)
	if e.rcs.pass1 {
		return nil, nil
	}
	if e.rc != nil && e.gopSize() <= 1 && !e.isKeyDisp(d) && e.rc.shouldDrop() {
		e.rc.dropped()
		return nil, nil
	}
	var out []Packet
	if e.isKeyDisp(d) && e.cfg.FwdKF && e.rc == nil && e.gopSize() > 1 && len(g.queue) > 0 {
		// forward key frame: coded hidden as the GOP's anchor, shown later
		// with show_existing_frame (which refreshes every slot)
		g.queue = append(g.queue, queuedPic{pic: copyPicture(pic), pts: pts, disp: d})
		g.fwdKey = true
		out, err := e.flushQueue()
		g.lastKey = d
		return out, err
	}
	if e.isKeyDisp(d) {
		// close the pending GOP before the key frame
		p, err := e.flushQueue()
		if err != nil {
			return nil, err
		}
		out = append(out, p...)
		g.lastKey = d
		if e.gopSize() > 1 && e.cfg.QIndex > 0 && os.Getenv("GAV1N_NOKEYTPL") == "" {
			// delay the key frame so that TPL can size its quality
			g.pendingKey = &queuedPic{pic: copyPicture(pic), pts: pts, disp: d}
			return out, nil
		}
		pk, err := e.codeShown(pic, pts, d, true)
		if err != nil {
			return nil, err
		}
		src := copyPicture(pic)
		g.prevSrc = &src
		return append(out, pk), nil
	}
	if e.gopSize() <= 1 {
		pk, err := e.codeShown(pic, pts, d, false)
		if err != nil {
			return nil, err
		}
		return []Packet{pk}, nil
	}
	g.queue = append(g.queue, queuedPic{pic: copyPicture(pic), pts: pts, disp: d})
	if len(g.queue) >= e.gopSize() {
		return e.flushQueue()
	}
	return nil, nil
}

// Flush drains delayed packets.
func (e *Encoder) Flush() ([]Packet, error) {
	if e.rcs.pass1 {
		return nil, nil
	}
	out, err := e.flushQueue()
	if err != nil || e.pipe == nil {
		return out, err
	}
	return e.drainPipe(out, true)
}

// EncodeFrame encodes pic as the next frame in low-delay order and returns
// its temporal unit (convenience wrapper used by tests).
func (e *Encoder) EncodeFrame(pic *Picture) ([]byte, error) {
	d := e.gop.nextDisp
	e.gop.nextDisp++
	if err := e.checkStill(d); err != nil {
		return nil, err
	}
	e.noteMetadata(pic, d)
	pic = e.preprocess(pic, d, int64(d))
	key := e.isKeyDisp(d)
	if key {
		e.gop.lastKey = d
	}
	pk, err := e.codeShown(pic, int64(d), d, key)
	if err != nil {
		return nil, err
	}
	return pk.Data, nil
}

type planStep struct {
	idx    int // index into the queue
	layer  int
	hidden bool
	show   bool // show_existing of a hidden frame
	qDelta int
	tpl    *tplMap
}

// gopPlan returns the coding order of a mini-GOP of n frames.
func gopPlan(n int) []planStep {
	var plan []planStep
	if n == 1 {
		return []planStep{{idx: 0, layer: 1}}
	}
	var rec func(lo, hi, layer int)
	rec = func(lo, hi, layer int) {
		if lo > hi {
			return
		}
		if hi-lo+1 <= 2 || layer >= 4 {
			for i := lo; i <= hi; i++ {
				plan = append(plan, planStep{idx: i, layer: layer + 1})
			}
			return
		}
		mid := (lo + hi) / 2
		plan = append(plan, planStep{idx: mid, layer: layer, hidden: true})
		rec(lo, mid-1, layer+1)
		plan = append(plan, planStep{idx: mid, layer: layer, show: true})
		rec(mid+1, hi, layer+1)
	}
	plan = append(plan, planStep{idx: n - 1, layer: 0, hidden: true})
	rec(0, n-2, 1)
	plan = append(plan, planStep{idx: n - 1, layer: 0, show: true})
	return plan
}

func (e *Encoder) flushQueue() ([]Packet, error) {
	g := &e.gop
	q := g.queue
	g.queue = nil
	var out []Packet
	key := g.pendingKey
	g.pendingKey = nil
	if key != nil {
		src := key.pic
		g.prevSrc = &src
	}
	if len(q) == 0 {
		if key != nil && e.pipe != nil {
			e.dispatch(e.planFrame(&key.pic, key.pts, key.disp, true, true, 0))
			return e.drainPipe(out, false)
		}
		if key != nil {
			pk, err := e.codeShown(&key.pic, key.pts, key.disp, true)
			if err != nil {
				return nil, err
			}
			out = append(out, pk)
		}
		return out, nil
	}
	plan := gopPlan(len(q))
	pics := make([]*Picture, len(q))
	for i := range q {
		pics[i] = &q[i].pic
	}
	sc := newSrcCache(e.cfg.Width, e.cfg.Height, e.seq.subX, e.seq.subY)
	defer sc.release()
	tt := time.Now()
	keyDelta := 0
	if len(q) > 1 && g.prevSrc != nil && e.cfg.QIndex > 0 {
		keyDelta = e.applyTPL(sc, plan, q, pics, key != nil)
	}
	if e.rc != nil {
		e.applyTF(sc, plan, pics)
		stageTimes[4] += time.Since(tt)
		return e.codeGroupRC(out, key, keyDelta, plan, q, pics)
	}
	pipe := e.pipelineOn()
	if key != nil {
		e.qDelta, e.keyTPL = keyDelta, e.tplActive
		e.tplMapCur, e.tplKeyMap = e.tplKeyMap, nil
		if pipe {
			e.dispatch(e.planFrame(&key.pic, key.pts, key.disp, true, true, 0))
		} else {
			pk, err := e.codeShown(&key.pic, key.pts, key.disp, true)
			if err != nil {
				e.keyTPL = false
				return nil, err
			}
			out = append(out, pk)
		}
		e.keyTPL = false
	}
	e.applyTF(sc, plan, pics)
	stageTimes[4] += time.Since(tt)
	jobs := make([]*frameJob, 0, len(plan))
	fwdKey := g.fwdKey
	g.fwdKey = false
	for _, st := range plan {
		it := &q[st.idx]
		e.qDelta = st.qDelta
		e.tplMapCur = st.tpl
		fk := fwdKey && st.idx == len(q)-1
		switch {
		case st.show:
			jobs = append(jobs, e.planShowExisting(it.pts, it.disp))
		case st.hidden:
			if fk {
				e.qDelta, e.tplMapCur = 0, nil
			}
			jobs = append(jobs, e.planFrame(pics[st.idx], 0, it.disp, fk, false, st.layer))
		default:
			jobs = append(jobs, e.planFrame(pics[st.idx], it.pts, it.disp, false, true, st.layer))
		}
	}
	if pipe {
		for _, j := range jobs {
			e.dispatch(j)
		}
		e.qDelta = 0
		e.tplMapCur = nil
		e.tplActive = false
		last := copyPicture(&q[len(q)-1].pic)
		g.prevSrc = &last
		return e.drainPipe(out, false)
	}
	return e.finishJobs(out, jobs, q)
}

// applyTF temporally filters hidden (altref) sources using neighbours.
func (e *Encoder) applyTF(sc *srcCache, plan []planStep, pics []*Picture) {
	if len(pics) > 1 && e.tfStrength() > 0 {
		n := len(pics)
		k := e.tfFrames()
		orig := append([]*Picture(nil), pics...)
		for _, st := range plan {
			if !st.hidden || st.layer > e.tfMaxLayer() {
				continue
			}
			lo := max(0, st.idx-k)
			hi := min(n, st.idx+k+1)
			frames := orig[lo:hi]
			if f := temporalFilterN(sc, frames, st.idx-lo, e.cfg.Width, e.cfg.Height, e.seq.subX, e.seq.subY,
				e.seq.numPlanes, e.cfg.BitDepth, e.tfStrength(), e.baseQ(), e.cfg.Speed, e.auxWorkers(2)); f != nil {
				pics[st.idx] = f
			}
		}
	}
}

func (e *Encoder) finishJobs(out []Packet, jobs []*frameJob, q []queuedPic) ([]Packet, error) {
	g := &e.gop
	e.runJobs(jobs)
	for _, j := range jobs {
		pk, err := e.assembleJob(j)
		if err != nil {
			return nil, err
		}
		if j.show || j.existing {
			out = append(out, pk)
		}
	}
	e.qDelta = 0
	e.tplMapCur = nil
	e.tplActive = false
	last := copyPicture(&q[len(q)-1].pic)
	g.prevSrc = &last
	return out, nil
}

func (e *Encoder) tfStrength() int {
	if e.cfg.QIndex == 0 || os.Getenv("GAV1N_NOTF") != "" {
		return 0
	}
	if v := os.Getenv("GAV1N_TFSTR"); v != "" {
		n := 5
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return 5
}

func (e *Encoder) tfFrames() int {
	if v := os.Getenv("GAV1N_TFFRAMES"); v != "" {
		n := 2
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	if e.cfg.Speed >= 9 {
		return 3
	}
	return 6
}

// applyTPL runs the TPL model over the GOP (index 0 = previous anchor) and
// stores per-step q deltas.
func (e *Encoder) applyTPL(sc *srcCache, plan []planStep, q []queuedPic, pics []*Picture, withKey bool) int {
	if os.Getenv("GAV1N_NOTPL") != "" {
		return 0
	}
	g := &e.gop
	frames := append([]*Picture{g.prevSrc}, pics...)
	coded := []int{0}
	var order []tplFrame
	var steps []int
	if withKey {
		order = append(order, tplFrame{disp: 0, layer: 0, q: e.layerQ(true, 0)})
		steps = append(steps, -1)
	}
	for si, st := range plan {
		if st.show {
			continue
		}
		d := st.idx + 1
		var past, fut []int
		for _, c := range coded {
			if c < d {
				past = append(past, c)
			} else if c > d {
				fut = append(fut, c)
			}
		}
		sort.Sort(sort.Reverse(sort.IntSlice(past)))
		sort.Ints(fut)
		var refs []int
		add := func(v int) {
			for _, r := range refs {
				if r == v {
					return
				}
			}
			refs = append(refs, v)
		}
		for i := 0; i < len(past) && i < tplPastRefs; i++ {
			add(past[i])
		}
		if len(past) > 0 {
			add(past[len(past)-1])
		}
		for i := 0; i < len(fut) && i < 2; i++ {
			add(fut[i])
		}
		if len(fut) > 0 {
			add(fut[len(fut)-1])
		}
		order = append(order, tplFrame{disp: d, refs: refs, layer: st.layer, q: e.layerQ(false, st.layer)})
		steps = append(steps, si)
		if !(noLeafRefs && !st.hidden && st.layer >= 2 && e.gopSize() > 1) {
			coded = append(coded, d)
		}
	}
	res := tplAnalysis(sc, frames, order, e.cfg.Width, e.cfg.Height, e.cfg.BitDepth, e.baseQ(), e.cfg.Speed, e.auxWorkers(4))
	e.tplActive = true
	keyDelta := 0
	for i, si := range steps {
		if si < 0 {
			keyDelta = res.qDelta[i] * keyTPLScale / 100
			if i < len(res.maps) {
				e.tplKeyMap = res.maps[i]
			}
			continue
		}
		plan[si].qDelta = res.qDelta[i] * tplScale / 100
		if i < len(res.maps) {
			plan[si].tpl = res.maps[i]
		}
		if os.Getenv("GAV1N_TPLDBG") != "" {
			fmt.Fprintf(os.Stderr, "tpl idx %d layer %d hidden %v dq %d r0 %.3f\n", plan[si].idx, plan[si].layer, plan[si].hidden, res.qDelta[i], res.r0[i])
		}
	}
	_ = q
	return keyDelta
}

func (e *Encoder) codeShown(pic *Picture, pts int64, d int, key bool) (Packet, error) {
	if e.svc.spatial > 1 {
		return e.codeSpatialTU(pic, pts, d, key)
	}
	if key {
		return e.codeFrame(pic, pts, d, true, true, 0)
	}
	return e.codeFrame(pic, pts, d, false, true, 1)
}

func (e *Encoder) codeShownLayer(pic *Picture, pts int64, d, layer int) (Packet, error) {
	return e.codeFrame(pic, pts, d, false, true, layer)
}

func (e *Encoder) codeHidden(pic *Picture, d, layer int) error {
	_, err := e.codeFrame(pic, 0, d, false, false, layer)
	return err
}

// layerQ derives the frame qindex for a pyramid layer.
func (e *Encoder) layerQ(key bool, layer int) int {
	q := e.cfg.QIndex
	if q == 0 {
		return 0
	}
	if e.rcQ != nil {
		return e.rcQ(key, layer)
	}
	var d int
	switch {
	case key:
		d = -q * keyQPercent / 100
	case e.gopSize() <= 1:
		d = 0
	default:
		d = layerOffsets[min(layer, 4)] * q / 100
	}
	return min(max(q+d, 1), 255)
}

// selectRefs fills ref_frame_idx for a frame at display index d and returns
// the distinct references worth searching.
func (e *Encoder) selectRefs(fp *frameParams, d int) {
	g := &e.gop
	type cand struct{ slot, disp int }
	var past, fut []cand
	golden := -1
	for i, s := range g.dpb {
		if !s.valid {
			continue
		}
		if s.disp < d {
			past = append(past, cand{i, s.disp})
			if (s.key || s.golden) && (golden < 0 || s.disp > g.dpb[golden].disp) {
				golden = i
			}
		} else if s.disp > d {
			fut = append(fut, cand{i, s.disp})
		}
	}
	sort.Slice(past, func(a, b int) bool { return past[a].disp > past[b].disp })
	sort.Slice(fut, func(a, b int) bool { return fut[a].disp < fut[b].disp })
	any := past[0].slot
	pick := func(list []cand, i int) int {
		if i < len(list) {
			return list[i].slot
		}
		return -1
	}
	refs := [spec.REFS_PER_FRAME]int{
		pick(past, 0), pick(past, 1), pick(past, 2), golden,
		pick(fut, 0), pick(fut, 1), -1,
	}
	if len(fut) > 0 {
		refs[spec.ALTREF_FRAME-spec.LAST_FRAME] = fut[len(fut)-1].slot
	}
	if refs[spec.GOLDEN_FRAME-spec.LAST_FRAME] < 0 && len(past) > 1 {
		refs[spec.GOLDEN_FRAME-spec.LAST_FRAME] = past[len(past)-1].slot
	}
	fp.activeRefs = fp.activeRefs[:0]
	used := map[int]bool{}
	wanted := []int{spec.LAST_FRAME, spec.BWDREF_FRAME, spec.ALTREF_FRAME, spec.GOLDEN_FRAME, spec.LAST2_FRAME}
	if len(fut) == 0 {
		wanted = []int{spec.LAST_FRAME, spec.GOLDEN_FRAME, spec.LAST2_FRAME, spec.LAST3_FRAME}
	}
	switch {
	case nRefsOverride > 0:
		wanted = wanted[:min(nRefsOverride, len(wanted))]
	case e.cfg.Speed >= 10:
		wanted = wanted[:2]
	case e.cfg.Speed >= 9:
		wanted = wanted[:3]
	case e.cfg.Speed >= 8:
		wanted = wanted[:4]
	}
	for _, r := range wanted {
		s := refs[r-spec.LAST_FRAME]
		if s >= 0 && !used[s] {
			used[s] = true
			fp.activeRefs = append(fp.activeRefs, r)
		}
	}
	for i := range refs {
		if refs[i] < 0 {
			refs[i] = any
		}
	}
	fp.refFrameIdx = refs
	for i, sl := range refs {
		fp.refHints[i] = g.dpb[sl].disp & ((1 << uint(e.seq.orderHintBits)) - 1)
	}
	fp.referenceSel = len(past) > 0 && len(fut) > 0
}

// pickRefreshSlot chooses the DPB slot a new reference frame overwrites.
func (e *Encoder) pickRefreshSlot(d int) int {
	g := &e.gop
	best := -1
	for i, s := range g.dpb {
		if !s.valid {
			return i
		}
	}
	// keep pending frames, the newest key frame and the two newest past
	// frames; evict the oldest remaining.
	newestKey := -1
	for i, s := range g.dpb {
		if (s.key || s.golden) && (newestKey < 0 || s.disp > g.dpb[newestKey].disp) {
			newestKey = i
		}
	}
	type c struct{ slot, disp int }
	var cs []c
	for i, s := range g.dpb {
		if s.pending || i == newestKey {
			continue
		}
		cs = append(cs, c{i, s.disp})
	}
	sort.Slice(cs, func(a, b int) bool { return cs[a].disp < cs[b].disp })
	if len(cs) > 0 {
		best = cs[0].slot
	}
	if best < 0 {
		best = 0
	}
	return best
}

func (e *Encoder) baseFrameParams(d int) *frameParams {
	fp := &frameParams{
		showFrame:     true,
		txModeSelect:  true,
		tileColsLog2:  e.cfg.TileColsLog2,
		tileRowsLog2:  e.cfg.TileRowsLog2,
		tileWidthsSB:  e.cfg.TileWidthsSB,
		tileHeightsSB: e.cfg.TileHeightsSB,
		tileGroups:    e.cfg.TileGroups,
		tileSizeBytes: 4,
		orderHint:     d & ((1 << uint(e.seq.orderHintBits)) - 1),
		interpFilter:  e.interpFor(),
	}
	fp.miCols = 2 * ((e.cfg.Width + 7) >> 3)
	fp.miRows = 2 * ((e.cfg.Height + 7) >> 3)
	return fp
}

// frameJob is one planned frame (coded or show_existing).
type frameJob struct {
	pic       *Picture
	pts       int64
	d         int
	key, show bool
	existing  bool // show_existing_frame
	slot      int  // show_existing slot
	layer     int
	kind      rcFrameKind
	fp        *frameParams
	existRef  any // ref shown by show_existing (KeepRecon)
	payload   []byte
	recon     [3][]uint16
	err       error
	done      chan struct{}
	rcDone    bool // rate control already accounted the frame
	tid       int  // temporal layer (scalable streams)
	sid       int  // spatial layer
}

func (e *Encoder) codeFrame(pic *Picture, pts int64, d int, key, show bool, layer int) (Packet, error) {
	if e.rc != nil {
		f := e.rcFrameFor(key, show, layer, d, 0, false)
		var ext []rcFrame
		if e.gopSize() <= 1 {
			ext = e.rc.lowDelayExt(d)
		}
		e.rc.beginGroup([]rcFrame{f}, []int{d}, ext)
		return e.codeJobRC(pic, pts, d, key, show, layer)
	}
	j := e.planFrame(pic, pts, d, key, show, layer)
	e.runJob(e.core, j)
	return e.assembleJob(j)
}

// planFrame decides all frame parameters (q, references, DPB updates) of
// the next frame in coding order without encoding it.
func (e *Encoder) planFrame(pic *Picture, pts int64, d int, key, show bool, layer int) *frameJob {
	g := &e.gop
	fp := e.baseFrameParams(d)
	fp.showFrame = show
	fp.allowSC = e.decideScreen(pic, key)
	kind, layer, golden := e.classify(key, show, layer, d)
	if e.rc != nil {
		if e.rcs.planQ >= 0 {
			fp.baseQIdx = e.rcs.planQ
		} else {
			fp.baseQIdx = e.rc.nextQ()
		}
	} else {
		fp.baseQIdx = e.layerQ(key, layer)
	}
	if golden && e.rc == nil && fp.baseQIdx > 0 {
		fp.baseQIdx = max(fp.baseQIdx-fp.baseQIdx*goldenQPercent/100, 1)
	}
	if fp.baseQIdx > 0 && key && e.keyTPL && e.rc == nil {
		fp.baseQIdx = min(max(e.cfg.QIndex+e.qDelta, 1), 255)
	}
	if fp.baseQIdx > 0 && e.tplActive && !key && e.rc == nil {
		fp.baseQIdx = min(max(e.cfg.QIndex+e.qDelta, 1), 255)
	}
	tid := 0
	if e.svc.active() && d != g.lastKey {
		tid = e.svc.tid(d - g.lastKey)
		fp.baseQIdx = svcQ(fp.baseQIdx, tid)
	}
	fp.codedLossless = fp.baseQIdx == 0 && e.cfg.QIndex == 0
	if fp.baseQIdx == 0 && !fp.codedLossless {
		fp.baseQIdx = 1
	}
	if key {
		fp.frameType = spec.KEY_FRAME
		fp.frameIsIntra = true
		fp.errorRes = true
		fp.primaryRef = spec.PRIMARY_REF_NONE
		fp.refreshFlags = allFrames
		if !show {
			// forward key frame: keep the references of the frames before
			// it; showing it later refreshes every slot
			fp.errorRes = false
			fp.showable = true
			fp.refreshFlags = 1 << uint(e.pickRefreshSlot(d))
		}
	} else if e.intraOnlyAt(d, show) {
		fp.frameType = spec.INTRA_ONLY_FRAME
		intraOnlyCoded.Add(1)
		fp.frameIsIntra = true
		fp.errorRes = false
		fp.primaryRef = spec.PRIMARY_REF_NONE
		fp.refreshFlags = 1 << uint(e.pickRefreshSlot(d))
	} else {
		fp.frameType = spec.INTER_FRAME
		fp.errorRes = false
		fp.primaryRef = 0
		fp.highPrecMv = fp.baseQIdx < 128
		fp.useRefMvs = e.seq.refFrameMvs
		fp.motionSwitch, fp.allowWarped = motionFlags(e.cfg.Speed)
		if !e.svc.active() {
			e.selectRefs(fp, d)
		}
		if !show {
			fp.showable = true
		}
		fp.skipModePres = fp.skipModeAllowed(&e.seq) && e.cfg.Speed >= 0
		slot := e.pickRefreshSlot(d)
		fp.refreshFlags = 1 << uint(slot)
		if kind == rcLeaf && noLeafRefs {
			fp.refreshFlags = 0
		}
		if e.svc.active() {
			e.svcRefs(fp, tid, e.svc.cur)
		}
	}
	if e.applyFrameTools(fp, d, show) {
		golden = true
	}
	if sp := e.planSpeed(); !fp.frameIsIntra {
		fp.txModeSelect = !(sp.txModeLargest && sp.txDepth == 0 && sp.interTxSplit == 0)
		fp.reducedTxSet = sp.reducedTxSet
	}
	e.planResize(fp, key, d)
	if e.svc.spatial > 1 {
		e.svcSize(fp, e.svc.cur)
	}
	e.planSuperres(fp)
	if !key {
		for i := range fp.refSizes {
			sl := g.dpb[fp.refFrameIdx[i]]
			fp.refSizes[i] = [2]int{sl.upW, sl.h}
		}
	}
	switch kind {
	case rcLeaf:
		fp.lambdaPct = lambdaLeafPct
	case rcKey, rcAltref:
		fp.lambdaPct = lambdaAnchorPct
	}
	e.planAQ(fp, kind)
	e.assignFrameID(fp)
	if !key && !e.svc.active() && fp.primaryRef == 0 && primaryRefMode != 0 {
		fp.primaryRef = e.pickPrimaryRef(fp, layer)
	}
	g.coded++
	fp.tid, fp.sid = tid, e.svc.cur
	if key {
		g.tuIdx = 0
	}
	fp.removalTime = g.tuIdx
	if show && e.svc.cur == e.svc.spatial-1 {
		g.tuIdx++
	}
	// reference handles seen by this frame, and the handle it produces
	fp.refPics = e.dpbRefs
	if fp.refreshFlags != 0 {
		fp.outRef = e.core.newRef()
	}
	for i := 0; i < spec.NUM_REF_FRAMES; i++ {
		if fp.refreshFlags&(1<<uint(i)) != 0 {
			g.dpb[i] = dpbSlot{valid: true, disp: d, key: key, pending: !show, golden: golden,
				upW: fp.codedUpW(&e.seq), h: fp.codedH(&e.seq), frameID: fp.frameID,
				layer: layer, coded: g.coded}
			e.dpbRefs[i] = fp.outRef
		}
	}
	if fp.superresDenom != 0 && fp.outRef == nil {
		fp.outRef = e.core.newRef() // upscaled recon for KeepRecon
	}
	e.setFrameGrain(fp, d)
	fp.allowIntrabc = fp.frameIsIntra && fp.allowSC && fp.superresDenom == 0 && !e.cfg.NoIntraBC
	if fp.allowSC && !fp.frameIsIntra && e.cfg.IntegerMV == 1 {
		fp.forceIntMv = true
		fp.highPrecMv = false
	}
	return &frameJob{pic: pic, pts: pts, d: d, key: key, show: show, layer: layer, kind: kind, fp: fp, tid: tid, sid: e.svc.cur,
		done: make(chan struct{})}
}

// runJob encodes a planned frame on core.
func (e *Encoder) runJob(core frameCore, j *frameJob) {
	defer close(j.done)
	if j.existing {
		if e.cfg.KeepRecon {
			for p := 0; p < e.seq.numPlanes; p++ {
				j.recon[p] = core.refReconPlane(j.existRef, p)
			}
		}
		return
	}
	j.payload, j.err = e.encodeJob(core, j)
	if j.err == nil && j.show && e.cfg.KeepRecon && j.recon[0] == nil {
		for p := 0; p < e.seq.numPlanes; p++ {
			j.recon[p], _, _ = core.reconPlane(p)
		}
	}
}

// assembleJob appends a finished job to the temporal unit in coding order
// and returns the packet when the TU is complete.
func (e *Encoder) assembleJob(j *frameJob) (Packet, error) {
	<-j.done
	if j.err != nil {
		return Packet{}, j.err
	}
	g := &e.gop
	if j.existing {
		return e.emitShowExisting(j), nil
	}
	payload := j.payload
	if e.rc != nil && !j.rcDone {
		e.rc.finish(len(payload), j.show)
	}
	if os.Getenv("GAV1N_FRAMEDBG") != "" {
		fmt.Fprintf(os.Stderr, "frame disp %d layer %d show %v q %d bytes %d lf %v cdef %d %d %v %v refs %v\n", j.d, j.layer, j.show, j.fp.baseQIdx, len(payload), j.fp.lfLevel, j.fp.cdefDamping, j.fp.cdefBits, j.fp.cdefY, j.fp.cdefUV, j.fp.refFrameIdx)
	}
	if j.key {
		g.tu = writeOBU(g.tu[:0], obuTemporalDelimiter, nil)
		g.tu = append(g.tu, e.SequenceHeader()...)
	} else if len(g.tu) == 0 {
		g.tu = writeOBU(g.tu, obuTemporalDelimiter, nil)
	}
	if len(j.fp.tgs) > 0 {
		g.tu = e.writeFrameOBU(g.tu, obuFrameHeader, j.tid, j.sid, payload)
		for _, tg := range j.fp.tgs {
			g.tu = e.writeFrameOBU(g.tu, obuTileGroup, j.tid, j.sid, tg)
		}
	} else {
		g.tu = e.writeFrameOBU(g.tu, obuFrame, j.tid, j.sid, payload)
	}
	e.frameNum++
	if !j.show {
		return Packet{}, nil
	}
	if e.cfg.KeepRecon {
		g.recon = append(g.recon, j.recon)
	}
	pk := Packet{Data: e.finishTU(g.tu, j.d, j.key), PTS: j.pts, Keyframe: j.key}
	g.tu = nil
	return pk, nil
}

// showExisting emits a show_existing_frame for the hidden frame at disp.
func (e *Encoder) showExisting(pts int64, d int) Packet {
	j := e.planShowExisting(pts, d)
	e.runJob(e.core, j)
	pk, _ := e.assembleJob(j)
	return pk
}

func (e *Encoder) planShowExisting(pts int64, d int) *frameJob {
	g := &e.gop
	slot := -1
	for i, s := range g.dpb {
		if s.valid && s.disp == d {
			slot = i
		}
	}
	g.dpb[slot].pending = false
	g.tuIdx++
	j := &frameJob{existing: true, slot: slot, pts: pts, d: d, existRef: e.dpbRefs[slot], done: make(chan struct{})}
	if g.dpb[slot].key {
		// showing a key frame runs the reference frame loading and frame
		// refresh processes with refresh_frame_flags = allFrames
		for i := range g.dpb {
			g.dpb[i] = g.dpb[slot]
			e.dpbRefs[i] = e.dpbRefs[slot]
		}
		j.key = true
		fwdKFShown.Add(1)
	}
	return j
}

func (e *Encoder) emitShowExisting(j *frameJob) Packet {
	g := &e.gop
	w := bitio.NewWriter()
	w.Bit(1) // show_existing_frame
	w.F(j.slot, 3)
	if e.seq.frameIDs {
		w.F(g.dpb[j.slot].frameID, frameIDBits) // display_frame_id
	}
	w.TrailingBits()
	if len(g.tu) == 0 {
		g.tu = writeOBU(g.tu, obuTemporalDelimiter, nil)
	}
	g.tu = e.writeFrameOBU(g.tu, obuFrameHeader, 0, 0, w.Bytes())
	if e.rc != nil {
		e.rc.showExisting(len(w.Bytes()) + 2)
	}
	if e.cfg.KeepRecon {
		g.recon = append(g.recon, j.recon)
	}
	pk := Packet{Data: e.finishTU(g.tu, j.d, false), PTS: j.pts}
	g.tu = nil
	return pk
}

var layerOffsets = func() [5]int {
	o := [5]int{-30, -15, -5, 5, 10}
	if v := os.Getenv("GAV1N_LAYERQ"); v != "" {
		fmt.Sscanf(v, "%d,%d,%d,%d,%d", &o[0], &o[1], &o[2], &o[3], &o[4])
	}
	return o
}()

var interpDefault = func() int {
	if v := os.Getenv("GAV1N_INTERP"); v != "" {
		n := 0
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return spec.SWITCHABLE
}()

func (e *Encoder) interpFor() int {
	if interpDefault != spec.SWITCHABLE {
		return interpDefault
	}
	if e.cfg.Speed >= 8 {
		return spec.EIGHTTAP
	}
	return spec.SWITCHABLE
}

var tplScale = func() int {
	if v := os.Getenv("GAV1N_TPLSCALE"); v != "" {
		n := 100
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return 40
}()

var keyQPercent = func() int {
	if v := os.Getenv("GAV1N_KEYQ"); v != "" {
		n := 16
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return 16
}()

var keyTPLScale = func() int {
	if v := os.Getenv("GAV1N_KEYTPLSCALE"); v != "" {
		n := 100
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return 100
}()

var goldenQPercent = func() int {
	if v := os.Getenv("GAV1N_GOLDENQ"); v != "" {
		n := 12
		fmt.Sscanf(v, "%d", &n)
		return n
	}
	return 12
}()

var nRefsOverride = func() int {
	n := 0
	fmt.Sscanf(os.Getenv("GAV1N_NREFS"), "%d", &n)
	return n
}()

var noLeafRefs = os.Getenv("GAV1N_LEAFREF") == ""

// frameThreads is the number of frames encoded concurrently.
func (e *Encoder) frameThreads() int {
	if e.gopSize() <= 1 {
		return 1
	}
	th := e.cfg.Threads
	if th <= 0 {
		th = runtime.GOMAXPROCS(0)
	}
	if v := os.Getenv("GAV1N_FRAMETHREADS"); v != "" {
		n := 1
		fmt.Sscanf(v, "%d", &n)
		return max(n, 1)
	}
	return min(max(th/2, 1), 4)
}

// runJobs encodes planned jobs, concurrently when frame threading is on.
// Jobs are dispatched in coding order, so every job's references are
// either finished or held by a running job (no deadlock).
func (e *Encoder) runJobs(jobs []*frameJob) {
	nf := e.frameThreads()
	if nf <= 1 {
		for _, j := range jobs {
			e.runJob(e.core, j)
		}
		return
	}
	for len(e.cores) < nf {
		if len(e.cores) == 0 {
			e.cores = append(e.cores, e.core)
			continue
		}
		e.cores = append(e.cores, e.newCoreSameType())
	}
	th := e.cfg.Threads
	if th <= 0 {
		th = runtime.GOMAXPROCS(0)
	}
	tokens := make(chan struct{}, th)
	for range th {
		tokens <- struct{}{}
	}
	for _, c := range e.cores[:nf] {
		c.setThreads(th)
		c.setTokens(tokens)
	}
	free := make(chan frameCore, nf)
	for _, c := range e.cores[:nf] {
		free <- c
	}
	for _, j := range jobs {
		c := <-free
		go func(c frameCore, j *frameJob) {
			e.runJob(c, j)
			free <- c
		}(c, j)
	}
	for range nf {
		<-free
	}
	for _, c := range e.cores[:nf] {
		c.setThreads(th)
		c.setTokens(nil)
	}
}

var lambdaLeafPct, lambdaAnchorPct = func() (int, int) {
	l, a := 130, 80
	fmt.Sscanf(os.Getenv("GAV1N_LAMLEAF"), "%d", &l)
	fmt.Sscanf(os.Getenv("GAV1N_LAMANCHOR"), "%d", &a)
	return l, a
}()

func (e *Encoder) tfMaxLayer() int {
	n := 0
	if v := os.Getenv("GAV1N_TFLAYER"); v != "" {
		fmt.Sscanf(v, "%d", &n)
	}
	return n
}

var tplPastRefs = envPct("GAV1N_TPLPAST", 3)

// workerThreads is the configured thread count (GOMAXPROCS when unset).
func (e *Encoder) workerThreads() int {
	if e.cfg.Threads > 0 {
		return e.cfg.Threads
	}
	return runtime.GOMAXPROCS(0)
}

// serialStages (bitmask: 1 CDEF, 2 temporal filter, 4 TPL) forces stages
// back to one goroutine; tests use it to check the parallel paths.
var serialStages int

func (e *Encoder) auxWorkers(stage int) int {
	if serialStages&stage != 0 {
		return 1
	}
	return e.workerThreads()
}

// planSpeed is the inter-frame speed config seen by frame planning.
func (e *Encoder) planSpeed() *speedCfg {
	if e.spPlan == nil {
		e.spPlan = speedPreset(e.cfg.Speed)
	}
	return e.spPlan
}

// intraOnlyAt reports whether the frame at display index d is coded as an
// INTRA_ONLY_FRAME (ToolConfig.IntraOnlyInterval); hidden frames are shown
// later with show_existing_frame.
func (e *Encoder) intraOnlyAt(d int, show bool) bool {
	n := e.cfg.IntraOnlyInterval
	return n > 0 && d > e.gop.lastKey && (d-e.gop.lastKey)%n == 0
}

// fwdKFShown / intraOnlyCoded count forward key frames and intra-only
// frames (tests).
var fwdKFShown, intraOnlyCoded atomic.Int64
