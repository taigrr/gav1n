package decoder

import (
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/spec"
)

func (d *Decoder) prepareTileState(t *tileState) {
	t.d = d
	t.fh = &d.fh
	t.seq = d.seq
	t.fmi = &d.cur.MI
	if d.seq.BitDepth == 8 {
		if r, ok := t.recon.(*reconImpl[uint8]); ok {
			r.bind(d.cur)
		} else {
			t.recon = newRecon[uint8](d.cur)
		}
	} else {
		if r, ok := t.recon.(*reconImpl[uint16]); ok {
			r.bind(d.cur)
		} else {
			t.recon = newRecon[uint16](d.cur)
		}
	}
}

// decodeFrameWrapup runs post filters, updates references and emits output.
func (d *Decoder) decodeFrameWrapup() error {
	fh := &d.fh
	if (fh.LoopFilterLevel[0] != 0 || fh.LoopFilterLevel[1] != 0) && d.opts.SkipFilters&1 == 0 {
		d.loopFilterFrame()
	}
	cdef := d.cur
	if d.opts.SkipFilters&2 == 0 {
		cdef = d.cdefFrame()
	}
	lr := cdef
	if d.opts.SkipFilters&4 == 0 || fh.UseSuperres {
		lr = d.upscaleAndRestore(cdef)
	}
	// Frames created outside the pool carry no reference yet.
	if cdef.refs == 0 {
		cdef.refs = 1
	}
	if lr.refs == 0 {
		lr.refs = 1
	}
	d.finishMI()
	lr.RenderW, lr.RenderH = fh.RenderWidth, fh.RenderHeight
	lr.FrameType = fh.FrameType
	lr.ShowableFrame = fh.ShowableFrame
	lr.FilmGrain = fh.FilmGrain
	d.task.frame = lr
	d.task.publishMI()
	if cdef != lr && cdef != d.cur {
		cdef.Unref()
	}
	if d.cur != lr {
		d.cur.Unref()
	}
	d.cur = nil
	d.frameNum++
	return nil
}

// finishMI runs the motion field motion vector storage process (7.19) and
// the segment id carry-over, then stores the data later frames need on the
// task (frame CDFs, motion field, segment ids).
func (d *Decoder) finishMI() {
	fh := &d.fh
	mi := &d.cur.MI
	if fh.SegmentationEnabled && !fh.SegmentationUpdateMap {
		copy(mi.SegmentIDs, d.fs.prevSegmentIDs)
	}
	// Only the motion vectors at odd (row, col) positions are ever read by
	// later frames (one per 8x8), so the motion field is stored at 8x8
	// resolution: MfRefFrames/MfMvs[y8*Stride+x8] with Stride = MiCols>>1.
	h8, w8 := fh.MiRows>>1, fh.MiCols>>1
	ss := getSavedState()
	saved := &ss.mi
	saved.Rows, saved.Cols, saved.Stride = mi.Rows, mi.Cols, w8
	saved.MfRefFrames = resizeNoClear(saved.MfRefFrames, h8*w8)
	saved.MfMvs = resizeNoClear(saved.MfMvs, h8*w8)
	saved.SegmentIDs = saved.SegmentIDs[:0]
	if fh.SegmentationEnabled {
		saved.SegmentIDs = append(saved.SegmentIDs, mi.SegmentIDs[:fh.MiRows*mi.Stride]...)
	}
	var refIsBackward [spec.TOTAL_REFS_PER_FRAME]bool
	for r := spec.LAST_FRAME; r <= spec.ALTREF_FRAME; r++ {
		refIdx := fh.RefFrameIdx[r-spec.LAST_FRAME]
		refIsBackward[r] = !fh.FrameIsIntra && d.getRelativeDist(d.refs[refIdx].orderHint, fh.OrderHint) < 0
	}
	for y8 := 0; y8 < h8; y8++ {
		srow := (2*y8 + 1) * mi.Stride
		refs := saved.MfRefFrames[y8*w8 : (y8+1)*w8]
		mvs := saved.MfMvs[y8*w8 : (y8+1)*w8]
		for x8 := range refs {
			m := mi.AtPos(srow + 2*x8 + 1)
			refs[x8] = spec.NONE
			mvs[x8] = Mv{}
			for list := 0; list < 2; list++ {
				r := int(m.RefFrame[list])
				if r > spec.INTRA_FRAME && refIsBackward[r] {
					mv := m.Mv[list]
					if abs(int(mv[0])) <= spec.REFMVS_LIMIT && abs(int(mv[1])) <= spec.REFMVS_LIMIT {
						refs[x8] = int8(r)
						mvs[x8] = mv
					}
				}
			}
		}
	}
	ss.cdf = *d.cdf
	d.task.saved = ss
	d.task.cdf = &ss.cdf
	d.task.mi = saved
}

// slotFromHeader builds the reference slot metadata for the frame described
// by fh (reference frame update process, 7.20, header-derived parts).
func slotFromHeader(fh *FrameHeader, seq *SequenceHeader, task *frameTask) refSlot {
	return refSlot{
		valid:           true,
		frameID:         fh.CurrentFrameID,
		upscaledWidth:   fh.UpscaledWidth,
		frameWidth:      fh.FrameWidth,
		frameHeight:     fh.FrameHeight,
		renderWidth:     fh.RenderWidth,
		renderHeight:    fh.RenderHeight,
		miCols:          fh.MiCols,
		miRows:          fh.MiRows,
		frameType:       fh.FrameType,
		subX:            seq.SubsamplingX,
		subY:            seq.SubsamplingY,
		bitDepth:        seq.BitDepth,
		orderHint:       fh.OrderHint,
		savedOrderHints: fh.OrderHints,
		gmParams:        fh.GmParams,
		grain:           fh.FilmGrain,
		lfRefDeltas:     fh.LoopFilterRefDeltas,
		lfModeDeltas:    fh.LoopFilterModeDeltas,
		featureEnabled:  fh.FeatureEnabled,
		featureData:     fh.FeatureData,
		showable:        fh.ShowableFrame,
		task:            task,
	}
}

// runTiles runs fn for n tiles using up to d.threads() goroutines, each with
// its own tile state.
func (d *Decoder) runTiles(n int, fn func(t *tileState, i int) error) error {
	workers := min(d.threads(), n)
	for len(d.tiles) < workers {
		d.tiles = append(d.tiles, &tileState{cdf: new(CDFContext)})
	}
	for i := 0; i < workers; i++ {
		d.prepareTileState(d.tiles[i])
	}
	if workers <= 1 {
		t := d.tiles[0]
		for i := 0; i < n; i++ {
			if err := fn(t, i); err != nil {
				return err
			}
		}
		return nil
	}
	var next atomic.Int32
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errs[w] = invalidf("tile decode panic: %v", r)
				}
			}()
			t := d.tiles[w]
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				if err := fn(t, i); err != nil {
					errs[w] = err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func (d *Decoder) threads() int {
	if d.opts.Threads > 0 {
		return d.opts.Threads
	}
	return runtime.GOMAXPROCS(0)
}

// savedState is the per-frame data kept for frames that reference it
// (saved CDFs, motion field, segment ids); recycled when the frame's task
// is released.
type savedState struct {
	mi  FrameMI
	cdf CDFContext
}

var savedPool = sync.Pool{New: func() any { return new(savedState) }}

func getSavedState() *savedState { return savedPool.Get().(*savedState) }

func resizeNoClear[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}
