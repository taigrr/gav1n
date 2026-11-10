package decoder

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/bitio"
	"github.com/taigrr/gav1n/internal/spec"
)

// frameTask tracks the asynchronous decode of one frame. Reference slots,
// pending outputs and dependent frames hold references to it.
type frameTask struct {
	num    int
	done   chan struct{}
	miDone chan struct{} // frame, cdf and mi are valid once closed
	// early is closed once frame and mi are set, with mi's motion field
	// filled progressively (mfRows 8x8 rows final); dependent frames that
	// do not need this frame's CDFs or segment ids can start then.
	early     chan struct{}
	earlyOnce sync.Once
	// cdfReady is closed once cdf (the frame's final CDFs) is set. With
	// frame-end CDF update that is when the context_update_tile_id tile is
	// parsed, possibly well before the whole frame.
	cdfReady chan struct{}
	cdfOnce  sync.Once
	mfRows   atomic.Int32
	frame    *Frame
	cdf      *CDFContext
	mi       *FrameMI
	saved    *savedState
	err      error
	refs     atomic.Int32

	// rows is the number of luma rows of frame that are final.
	rows   atomic.Int32
	mu     sync.Mutex
	cond   *sync.Cond
	miOnce sync.Once
}

func newTask() *frameTask {
	t := &frameTask{done: make(chan struct{}), miDone: make(chan struct{}), early: make(chan struct{}), cdfReady: make(chan struct{})}
	t.cond = sync.NewCond(&t.mu)
	t.refs.Store(1)
	return t
}

// publishMI marks frame/cdf/mi as available to dependent frames.
// publishEarly marks frame and the progressively filled mi as available.
func (t *frameTask) publishEarly() { t.earlyOnce.Do(func() { close(t.early) }) }

// publishMf records that 8x8 rows [0, n) of mi's motion field are final.
func (t *frameTask) publishMf(n int) {
	if int32(n) <= t.mfRows.Load() {
		return
	}
	t.mu.Lock()
	t.mfRows.Store(int32(n))
	t.cond.Broadcast()
	t.mu.Unlock()
}

// waitMf blocks until 8x8 rows [0, n) of mi's motion field are final.
func (t *frameTask) waitMf(n int) {
	if int32(n) <= t.mfRows.Load() {
		return
	}
	t.mu.Lock()
	for t.mfRows.Load() < int32(n) {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

// publishCdf marks cdf as final.
func (t *frameTask) publishCdf() { t.cdfOnce.Do(func() { close(t.cdfReady) }) }

func (t *frameTask) publishMI() {
	t.publishMf(math.MaxInt32)
	t.publishEarly()
	t.publishCdf()
	t.miOnce.Do(func() { tlEvent(t.num, "mi", 0); close(t.miDone) })
}

// publishRows records that luma rows [0, n) of frame are final.
func (t *frameTask) publishRows(n int) {
	if int32(n) <= t.rows.Load() {
		return
	}
	tlEvent(t.num, "rows", n)
	t.mu.Lock()
	t.rows.Store(int32(n))
	t.cond.Broadcast()
	t.mu.Unlock()
}

// waitRows blocks until luma rows [0, n) of frame are final.
func (t *frameTask) waitRows(n int) {
	if t == nil || int32(n) <= t.rows.Load() {
		return
	}
	t.mu.Lock()
	for t.rows.Load() < int32(n) {
		t.cond.Wait()
	}
	t.mu.Unlock()
}

func (t *frameTask) acquire() {
	if t != nil {
		t.refs.Add(1)
	}
}

func (t *frameTask) release() {
	if t == nil {
		return
	}
	if t.refs.Add(-1) == 0 {
		t.frame.Unref()
		t.frame = nil
		t.mi, t.cdf = nil, nil
		if t.saved != nil {
			savedPool.Put(t.saved)
			t.saved = nil
		}
	}
}

func (t *frameTask) wait() error {
	<-t.done
	return t.err
}

func (t *frameTask) isDone() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

type pendingOut struct {
	task       *frameTask
	grain      FilmGrainParams
	applyGrain bool
	seq        *SequenceHeader
	meta       [][]byte
	pts        int64
}

func (d *Decoder) getWorker() *Decoder {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if n := len(d.free); n > 0 {
		w := d.free[n-1]
		d.free = d.free[:n-1]
		return w
	}
	return &Decoder{cdf: new(CDFContext), saved: new(CDFContext)}
}

func (d *Decoder) putWorker(w *Decoder) {
	w.tileData = w.tileData[:0]
	for i := range w.refs {
		w.refs[i] = refSlot{}
	}
	w.task = nil
	w.curAllocated = false
	d.wmu.Lock()
	d.free = append(d.free, w)
	d.wmu.Unlock()
}

// frameHeaderOBU decodes a frame header; trailing selects the
// frame_header_obu trailing_bits check (OBU_FRAME_HEADER) instead of the
// zero byte_alignment of OBU_FRAME.
func (d *Decoder) frameHeaderOBU(r *bitio.Reader, trailing bool) error {
	d.abandonFrame(invalidf("frame header before the previous frame's last tile group"))
	w := d.getWorker()
	w.opts, w.seq, w.pool, w.refs = d.opts, d.seq, d.pool, d.refs
	w.frameNum = d.frameNum
	w.inflightMax = max(1, min(d.threads(), d.frameThreads()))
	w.temporalID, w.spatialID = d.temporalID, d.spatialID
	w.fh = FrameHeader{TemporalID: d.temporalID, SpatialID: d.spatialID}
	w.prevFrameID, w.havePrevFrameID = d.prevFrameID, d.havePrevFrameID
	w.needResync, w.seqChanged = d.needResync, d.seqChanged
	err := w.parseUncompressedHeader(r, &w.fh)
	if err == nil {
		if trailing {
			err = checkTrailingBits(r, "frame header")
		} else if !w.fh.ShowExistingFrame {
			err = checkAlignmentZero(r)
		}
	}
	d.prevFrameID, d.havePrevFrameID = w.prevFrameID, w.havePrevFrameID
	d.needResync, d.seqChanged = w.needResync, w.seqChanged
	for i := range d.refs {
		d.refs[i].valid = w.refs[i].valid
		d.refs[i].orderHint = w.refs[i].orderHint
	}
	if err != nil {
		d.putWorker(w)
		return err
	}
	if traceHeader != nil {
		traceHeader(w)
	}
	fh := &w.fh
	if fh.ShowExistingFrame {
		slot := d.refs[fh.FrameToShowMapIdx]
		slot.task.acquire()
		d.pending = append(d.pending, pendingOut{task: slot.task, grain: fh.FilmGrain, applyGrain: fh.FilmGrain.ApplyGrain, seq: d.seq})
		if fh.FrameType == spec.KEY_FRAME {
			for i := range d.refs {
				slot.task.acquire()
				d.refs[i].task.release()
				d.refs[i] = slot
			}
		}
		d.putWorker(w)
		return nil
	}
	d.seenFrameHeader = true
	w.nextTile = 0
	task := newTask()
	task.num = d.frameNum
	w.task = task
	for i := range w.refs {
		w.refs[i].task.acquire()
	}
	for i := 0; i < spec.NUM_REF_FRAMES; i++ {
		if (fh.RefreshFrameFlags>>uint(i))&1 == 0 {
			continue
		}
		task.acquire()
		d.refs[i].task.release()
		d.refs[i] = slotFromHeader(fh, d.seq, task)
	}
	if fh.ShowFrame {
		task.acquire()
		d.pending = append(d.pending, pendingOut{task: task, grain: fh.FilmGrain, applyGrain: fh.FilmGrain.ApplyGrain, seq: d.seq})
	}
	d.lstNoteFrame(task)
	d.w, d.task = w, task
	d.tileJobs = nil
	d.frameNum++
	return nil
}

// launchFrame starts decoding the frame in progress on its worker.
func (d *Decoder) launchFrame() {
	w, task, jobs := d.w, d.task, d.tileJobs
	d.w, d.task, d.tileJobs = nil, nil, nil
	maxInflight := max(1, min(d.threads(), d.frameThreads()))
	for len(d.inflight) >= maxInflight {
		d.retire(d.inflight[0])
		d.inflight = d.inflight[1:]
	}
	d.inflight = append(d.inflight, task)
	if maxInflight == 1 {
		d.runFrame(w, task, jobs)
		return
	}
	go d.runFrame(w, task, jobs)
}

func (d *Decoder) runFrame(w *Decoder, task *frameTask, jobs []tileJob) {
	defer func() {
		if r := recover(); r != nil {
			task.err = invalidf("frame decode panic: %v", r)
		}
		for i := range w.refs {
			w.refs[i].task.release()
		}
		task.publishMI()
		task.publishRows(math.MaxInt32)
		close(task.done)
		select {
		case d.finished <- struct{}{}:
		default:
		}
		task.release()
		d.putWorker(w)
	}()
	fh := &w.fh
	tlEvent(task.num, "start", 0)
	defer tlEvent(task.num, "end", 0)
	// waitSlot waits for reference slot s. full waits for the frame's CDFs
	// and segment ids (primary_ref_frame); otherwise only the frame and the
	// progressively published motion field are needed.
	waitSlot := func(s int, full bool) error {
		t := w.refs[s].task
		if t == nil {
			return nil
		}
		t0 := tlStart()
		switch {
		case full && fh.SegmentationEnabled:
			// load_previous_segment_ids reads the final segment map.
			<-t.miDone
		case full:
			<-t.cdfReady
		default:
			<-t.early
		}
		tlSince(w.task.num, "waitslot-"+strconv.Itoa(t.num), t0)
		if t.frame == nil || t.mi == nil || (full && t.cdf == nil) {
			if err := t.wait(); err != nil {
				return err
			}
			if t.frame == nil {
				return invalidf("reference frame failed to decode")
			}
		}
		w.refs[s].frame, w.refs[s].mi = t.frame, t.mi
		if full {
			w.refs[s].cdf = t.cdf
		}
		return nil
	}
	// The frame buffers and per-frame state depend only on the header, so
	// allocate them before waiting for the references.
	if err := w.allocCur(); err != nil {
		task.err = err
		return
	}
	pipelined := w.canPipeline()
	if pipelined {
		w.preparePipeline()
	}
	fail := func(err error) {
		task.err = err
		w.pp.ready = false
		if w.cur != nil {
			w.cur.Unref()
			w.cur = nil
		}
		w.curAllocated = false
	}
	if !fh.FrameIsIntra {
		for _, s := range fh.RefFrameIdx {
			if err := waitSlot(s, false); err != nil {
				fail(err)
				return
			}
		}
	}
	if fh.PrimaryRefFrame != spec.PRIMARY_REF_NONE {
		s := fh.RefFrameIdx[fh.PrimaryRefFrame]
		if t := w.refs[s].task; t != nil {
			tlEvent(task.num, "primary", t.num)
		}
		if err := waitSlot(s, true); err != nil {
			fail(err)
			return
		}
		if w.refs[s].cdf == nil {
			fail(invalidf("primary_ref_frame without saved CDFs"))
			return
		}
		*w.cdf = *w.refs[s].cdf
		w.cdf.ResetCounts()
	} else {
		w.cdf.InitNonCoeff()
		w.cdf.InitCoeff(fh.BaseQIdx)
	}
	tlEvent(task.num, "refsok", 0)
	w.mfLazy = pipelined
	if err := w.startFrame(); err != nil {
		task.err = err
		return
	}
	tlEvent(task.num, "sf", 0)
	decode := w.decodeFrameTiles
	if pipelined {
		decode = w.decodeFramePipelined
	}
	if err := decode(jobs); err != nil {
		task.err = err
		// task.frame may already alias w.cur (published to dependent
		// frames); the task owns that reference and drops it on release
		if w.cur != nil && w.cur != task.frame {
			w.cur.Unref()
		}
		w.cur = nil
	}
}

// Outputs returns the frames whose decoding has completed, in output order.
func (d *Decoder) Outputs() []Output {
	var out []Output
	for len(d.pending) > 0 && d.pending[0].task.isDone() {
		p := d.pending[0]
		d.pending = d.pending[1:]
		if p.task.err != nil {
			if d.err == nil {
				d.err = p.task.err
			}
			p.task.release()
			continue
		}
		p.task.frame.Ref()
		out = append(out, Output{Frame: p.task.frame, FilmGrain: p.grain, ApplyGrain: p.applyGrain, Seq: p.seq, Metadata: p.meta, PTS: p.pts})
		p.task.release()
	}
	return out
}

// Drain waits for all frames in flight; their outputs become available via
// Outputs. It returns the first decode error encountered, if any.
func (d *Decoder) Drain() error {
	d.abandonFrame(invalidf("incomplete frame at end of stream"))
	for _, t := range d.inflight {
		d.retire(t)
	}
	d.inflight = nil
	for _, p := range d.pending {
		if p.task.err != nil && d.err == nil {
			d.err = p.task.err
		}
	}
	return d.err
}

// retire waits for a frame in flight and records its error: frames that
// are never shown would otherwise fail silently.
func (d *Decoder) retire(t *frameTask) {
	t.wait()
	if t.err != nil && d.err == nil {
		d.err = t.err
	}
}

// Err returns the first asynchronous decode error.
func (d *Decoder) Err() error {
	if d.err != nil && !errors.Is(d.err, ErrInvalid) && !errors.Is(d.err, ErrUnsupported) {
		return fmt.Errorf("%w: %w", ErrInvalid, d.err)
	}
	return d.err
}

// innerThreads is the goroutine fan-out used inside one frame (loop
// restoration stripes, reconstruction of tile columns).
func (d *Decoder) innerThreads() int {
	return d.threads()
}

// frameThreads is the maximum number of frames decoded concurrently.
func (d *Decoder) frameThreads() int {
	if d.opts.FrameThreads > 0 {
		return d.opts.FrameThreads
	}
	return 8
}

// tileBuf returns a buffer for the tile data of the frame in progress. Tile
// data must outlive Decode (the frame decodes asynchronously), so buffers are
// owned by the worker decoding the frame and reused once it is free again.
func (d *Decoder) tileBuf(n int) []byte {
	w := d.w
	if w.tileData == nil || cap(w.tileData)-len(w.tileData) < n {
		// grow: keep previous groups' slices valid by allocating fresh
		c := max(2*cap(w.tileData), n, 64<<10)
		w.tileData = make([]byte, 0, c)
	}
	off := len(w.tileData)
	w.tileData = w.tileData[:off+n]
	return w.tileData[off : off+n : off+n]
}

// abandonFrame finishes the frame in progress (header parsed, tile groups
// incomplete) as failed with err, so that frames referencing it fail
// instead of waiting forever.
func (d *Decoder) abandonFrame(err error) {
	w, task := d.w, d.task
	if task == nil {
		return
	}
	d.w, d.task, d.tileJobs = nil, nil, nil
	task.err = err
	for i := range w.refs {
		w.refs[i].task.release()
	}
	task.publishMI()
	task.publishRows(math.MaxInt32)
	close(task.done)
	task.release()
	d.putWorker(w)
}
