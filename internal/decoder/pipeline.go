package decoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// canPipeline reports whether the frame can be decoded with row-interleaved
// post filtering (superres frames use the whole-frame path).
func (d *Decoder) canPipeline() bool {
	return !d.fh.UseSuperres && d.opts.SkipFilters == 0
}

// decodeFramePipelined decodes the frame superblock row by superblock row,
// running deblocking, CDEF and loop restoration as soon as their inputs are
// complete and publishing finished rows so that frames referencing this one
// can start before it is fully decoded.
// pipelinePrep holds the output frames of a pipelined frame decode.
type pipelinePrep struct {
	ready                 bool
	cdefActive            bool
	cdefOut, lrOut, final *Frame
}

// preparePipeline allocates the post-filter output frames and the saved
// motion field and publishes them (task.early). All of it depends only on
// the frame header, so runFrame calls it before waiting for the references:
// frames that use this one as a non-primary reference can then start
// parsing as soon as their own primary reference allows.
func (d *Decoder) preparePipeline() {
	fh := &d.fh
	pp := &d.pp
	pp.cdefActive = d.cdefBegin(false)
	pp.cdefOut = d.cur
	if pp.cdefActive {
		pp.cdefOut = d.cdef.dst
	}
	pp.lrOut = nil
	if fh.UsesLr {
		pp.lrOut = d.allocLike(pp.cdefOut, fh.UpscaledWidth, fh.FrameHeight)
	}
	pp.final = pp.cdefOut
	if pp.lrOut != nil {
		pp.final = pp.lrOut
	}
	pp.ready = true
	d.task.frame = pp.final
	d.beginSavedMI()
	d.task.publishEarly()
}

func (d *Decoder) decodeFramePipelined(jobs []tileJob) error {
	fh := &d.fh
	seq := d.seq
	task := d.task

	numTiles := fh.TileCols * fh.TileRows
	byTile := make([]*tileJob, numTiles)
	for i := range jobs {
		byTile[jobs[i].tileNum] = &jobs[i]
	}
	for _, j := range byTile {
		if j == nil {
			return invalidf("missing tile data")
		}
	}

	doLF := fh.LoopFilterLevel[0] != 0 || fh.LoopFilterLevel[1] != 0
	if !d.pp.ready {
		d.preparePipeline()
	}
	d.pp.ready = false
	cdefActive, cdefOut, lrOut, final := d.pp.cdefActive, d.pp.cdefOut, d.pp.lrOut, d.pp.final

	units := (fh.MiRows + 15) >> 4
	stripes := (fh.FrameHeight + 8 + 63) / 64
	lfDone, cdefDone, lrDone := 0, 0, 0

	advance := func(decodedUnits int, all bool) {
		lfTarget := decodedUnits - 1
		if all {
			lfTarget = units
		}
		for lfDone < lfTarget {
			if doLF {
				t0 := tlStart()
				d.loopFilterRows(lfDone, lfDone+1)
				tlSince(task.num, "lf", t0)
			}
			lfDone++
		}
		cdefTarget := lfDone - 1
		if lfDone == units {
			cdefTarget = units
		}
		for cdefDone < cdefTarget {
			if cdefActive {
				if !d.cdef.inPlace {
					d.copyUnitRows(d.cur, d.cdef.dst, cdefDone)
				}
				t0 := tlStart()
				d.cdefRows(cdefDone, cdefDone+1)
				tlSince(task.num, "cdef", t0)
			}
			cdefDone++
		}
		var rows int
		switch {
		case lrOut != nil:
			lrTarget := cdefDone
			if cdefDone == units {
				lrTarget = stripes
			}
			if lrTarget > lrDone {
				d.restoreStripes(lrOut, cdefOut, lrDone, lrTarget)
				lrDone = lrTarget
			}
			rows = 64*lrDone - 8
			if lrDone == stripes {
				rows = fh.FrameHeight
			}
		case cdefActive:
			rows = 64 * cdefDone
		case doLF:
			rows = 64*lfDone - 8
		default:
			rows = 64 * decodedUnits
		}
		if lfDone == units && cdefDone == units && (lrOut == nil || lrDone == stripes) {
			rows = fh.FrameHeight
		}
		if rows > 0 {
			task.publishRows(rows)
		}
	}

	sb4 := d.sbSize4()
	cols := fh.TileCols
	for len(d.tiles) < cols {
		d.tiles = append(d.tiles, &tileState{cdf: new(CDFContext)})
	}
	for len(d.rtiles) < cols {
		d.rtiles = append(d.rtiles, &tileState{cdf: new(CDFContext)})
	}
	for len(d.recs) < numTiles {
		d.recs = append(d.recs, &tileRecord{})
	}
	for i := 0; i < cols; i++ {
		d.prepareTileState(d.tiles[i])
		d.prepareTileState(d.rtiles[i])
	}
	if fh.DisableFrameEndUpdateCdf {
		// The saved CDFs are the ones the frame started from.
		d.publishFrameCdf(d.cdf)
	}

	// Parse pass: one goroutine per tile column. parsed[tc] counts MI rows of
	// the frame whose superblocks in column tc have been parsed.
	parsed := make([]int, cols)
	pub := make([]tileRecord, numTiles)
	var pmu sync.Mutex
	pcond := sync.NewCond(&pmu)
	var parseErr error
	var pwg sync.WaitGroup
	tlEvent(task.num, "pstart", 0)
	for tc := 0; tc < cols; tc++ {
		pwg.Add(1)
		go func(tc int) {
			defer pwg.Done()
			defer tlEvent(task.num, "pend", tc)
			t := d.tiles[tc]
			fail := func(err error) {
				pmu.Lock()
				if parseErr == nil {
					parseErr = err
				}
				parsed[tc] = 1 << 30
				pcond.Broadcast()
				pmu.Unlock()
			}
			defer func() {
				if p := recover(); p != nil {
					fail(invalidf("tile parse panic: %v", p))
				}
			}()
			for tr := 0; tr < fh.TileRows; tr++ {
				j := byTile[tr*cols+tc]
				rec := d.recs[j.tileNum]
				rec.reset()
				t.rec = rec
				d.beginTile(t, j.data, j.tileNum, j.tileRow, j.tileCol)
				rowStart, rowEnd := fh.MiRowStarts[tr], fh.MiRowStarts[tr+1]
				for r := rowStart; r < rowEnd; r += sb4 {
					if err := d.mfEnsureRows(r, min(r+sb4, rowEnd)); err != nil {
						fail(err)
						return
					}
					if err := t.decodeSBRow(r); err != nil {
						fail(err)
						return
					}
					pmu.Lock()
					parsed[tc] = min(r+sb4, rowEnd)
					pub[j.tileNum] = *rec
					// Publish the saved motion field rows whose MI rows
					// every tile column has parsed.
					m := parsed[0]
					for _, v := range parsed[1:] {
						m = min(m, v)
					}
					d.saveMfRows(d.savedMfRows, min(m>>1, fh.MiRows>>1))
					pcond.Broadcast()
					pmu.Unlock()
				}
				if !t.sd.TrailingOK() {
					fail(errTileTrailing)
					return
				}
				d.endTile(t)
				if !fh.DisableFrameEndUpdateCdf && j.tileNum == fh.ContextUpdateTileID {
					d.publishFrameCdf(t.cdf)
				}
			}
			t.rec = nil
		}(tc)
	}
	finDone := make(chan struct{})
	go func() {
		defer close(finDone)
		pwg.Wait()
		if parseErr != nil {
			return
		}
		if !fh.DisableFrameEndUpdateCdf {
			*d.cdf = *d.saved
		}
		d.finishMI()
		task.publishMI()
	}()
	// Reconstruction pass. With several tile columns, one long-lived
	// goroutine per column reconstructs its tiles as soon as they are parsed
	// (columns are independent); this goroutine runs the post filters once a
	// superblock row is reconstructed in every column.
	parallel := cols > 1 && d.innerThreads() > 1
	var reconErr error
	reconRows := make([]int, cols)
	setupTile := func(tr, tc int) {
		rt := d.rtiles[tc]
		rt.rec = &rt.rsnap
		rt.sbCursor = 0
		rt.miRowStart, rt.miRowEnd = fh.MiRowStarts[tr], fh.MiRowStarts[tr+1]
		rt.miColStart, rt.miColEnd = fh.MiColStarts[tc], fh.MiColStarts[tc+1]
	}
	// waitCol waits until column tc has parsed MI rows [0, row) and snapshots
	// its tile record.
	waitCol := func(tc, tileNum, row int) error {
		pmu.Lock()
		defer pmu.Unlock()
		for parseErr == nil && parsed[tc] < row {
			pcond.Wait()
		}
		if parseErr != nil {
			return parseErr
		}
		d.rtiles[tc].rsnap = pub[tileNum]
		return nil
	}
	reconColumn := func(tc int) error {
		for tr := 0; tr < fh.TileRows; tr++ {
			setupTile(tr, tc)
			tileNum := tr*cols + tc
			rowStart, rowEnd := fh.MiRowStarts[tr], fh.MiRowStarts[tr+1]
			for r := rowStart; r < rowEnd; r += sb4 {
				if err := waitCol(tc, tileNum, min(r+sb4, rowEnd)); err != nil {
					return err
				}
				d.rtiles[tc].reconSBRow(r)
				pmu.Lock()
				reconRows[tc] = min(r+sb4, rowEnd)
				pcond.Broadcast()
				pmu.Unlock()
			}
		}
		return nil
	}
	var rwg sync.WaitGroup
	if parallel && !d.opts.ParseOnly {
		for tc := 0; tc < cols; tc++ {
			rwg.Add(1)
			go func(tc int) {
				defer rwg.Done()
				defer func() {
					if p := recover(); p != nil {
						pmu.Lock()
						if parseErr == nil {
							parseErr = invalidf("tile reconstruction panic: %v", p)
						}
						reconRows[tc] = 1 << 30
						pcond.Broadcast()
						pmu.Unlock()
					}
				}()
				if err := reconColumn(tc); err != nil {
					pmu.Lock()
					reconRows[tc] = 1 << 30
					pcond.Broadcast()
					pmu.Unlock()
				}
			}(tc)
		}
	}
	waitRecon := func(row int) error {
		pmu.Lock()
		defer pmu.Unlock()
		for {
			if parseErr != nil {
				return parseErr
			}
			ok := true
			for _, v := range reconRows {
				if v < row {
					ok = false
					break
				}
			}
			if ok {
				return nil
			}
			pcond.Wait()
		}
	}
	for tr := 0; tr < fh.TileRows && reconErr == nil && !d.opts.ParseOnly; tr++ {
		rowStart, rowEnd := fh.MiRowStarts[tr], fh.MiRowStarts[tr+1]
		if !parallel {
			for tc := 0; tc < cols; tc++ {
				setupTile(tr, tc)
			}
		}
		for r := rowStart; r < rowEnd; r += sb4 {
			if parallel {
				t0 := tlStart()
				err := waitRecon(min(r+sb4, rowEnd))
				tlSince(task.num, "wrec", t0)
				if err != nil {
					reconErr = err
					break
				}
			} else {
				for tc := 0; tc < cols; tc++ {
					if err := waitCol(tc, tr*cols+tc, min(r+sb4, rowEnd)); err != nil {
						reconErr = err
						break
					}
					d.rtiles[tc].reconSBRow(r)
				}
				if reconErr != nil {
					break
				}
			}
			decoded := min(r+sb4, fh.MiRows)
			du := decoded >> 4
			if decoded >= fh.MiRows {
				du = units
			}
			if tr == fh.TileRows-1 && r+sb4 >= rowEnd {
				break
			}
			advance(du, false)
		}
	}
	rwg.Wait()
	<-finDone
	for tc := 0; tc < cols; tc++ {
		d.rtiles[tc].rec = nil
	}
	if reconErr != nil {
		return reconErr
	}
	if parseErr != nil {
		return parseErr
	}
	if !d.opts.ParseOnly {
		advance(units, true)
	} else {
		task.publishRows(fh.FrameHeight)
	}
	d.cdefEnd()

	final.RenderW, final.RenderH = fh.RenderWidth, fh.RenderHeight
	final.FrameType = fh.FrameType
	final.ShowableFrame = fh.ShowableFrame
	final.FilmGrain = fh.FilmGrain
	_ = seq
	if final.refs == 0 {
		final.refs = 1
	}
	if cdefOut != final && cdefOut != d.cur {
		cdefOut.Unref()
	}
	if d.cur != final {
		d.cur.Unref()
	}
	d.cur = nil
	d.frameNum++
	return nil
}

// copyUnitRows copies the luma rows of 64-row unit u (and matching chroma
// rows) from src to dst.
func (d *Decoder) copyUnitRows(src, dst *Frame, u int) {
	if src.BitDepth == 8 {
		copyUnitRowsT[uint8](d, src, dst, u)
	} else {
		copyUnitRowsT[uint16](d, src, dst, u)
	}
}

func copyUnitRowsT[P pixel.Pixel](d *Decoder, src, dst *Frame, u int) {
	fh := &d.fh
	for p := 0; p < src.NumPlanes; p++ {
		subX, subY := 0, 0
		if p > 0 {
			subX, subY = src.SubX, src.SubY
		}
		w := ((fh.MiCols * spec.MI_SIZE) >> uint(subX))
		y0 := (u * 64) >> uint(subY)
		y1 := min(((u+1)*64)>>uint(subY), (fh.MiRows*spec.MI_SIZE)>>uint(subY))
		sp := planePix[P](src, p)
		dp := planePix[P](dst, p)
		ss, ds := src.Stride[p], dst.Stride[p]
		for y := y0; y < y1; y++ {
			copy(dp[y*ds:y*ds+w], sp[y*ss:y*ss+w])
		}
	}
}

// restoreStripes runs loop restoration for stripes [s0, s1) of all planes.
func (d *Decoder) restoreStripes(out, cdefOut *Frame, s0, s1 int) {
	np := out.NumPlanes
	n := (s1 - s0) * np
	if out.BitDepth == 8 {
		d.lrParallel(n, func(sc *lrScratch, i int) {
			RestoreStripe[uint8](d, sc, out, cdefOut, d.cur, i%np, s0+i/np)
		})
	} else {
		d.lrParallel(n, func(sc *lrScratch, i int) {
			RestoreStripe[uint16](d, sc, out, cdefOut, d.cur, i%np, s0+i/np)
		})
	}
}
