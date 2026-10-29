package decoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/lf"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// loopFilterFrame applies the loop filter process (7.14) in place on d.cur.
func (d *Decoder) loopFilterFrame() {
	d.loopFilterRows(0, (d.fh.MiRows+15)>>4)
}

// lfLevels caches lvl per (i, segment, ref, modeType) when delta LF is not
// present, so lfStrength reduces to a table lookup.
type lfLevels struct {
	valid bool
	lvl   [4][spec.MAX_SEGMENTS][spec.TOTAL_REFS_PER_FRAME][2]uint8
}

func (d *Decoder) lfLevelTable(t *lfLevels) {
	fh := &d.fh
	t.valid = false
	if fh.DeltaLfPresent {
		return
	}
	t.valid = true
	for i := range 4 {
		feature := spec.SEG_LVL_ALT_LF_Y_V + i
		for seg := range spec.MAX_SEGMENTS {
			segActive := fh.SegmentationEnabled && fh.FeatureEnabled[seg][feature]
			for ref := range spec.TOTAL_REFS_PER_FRAME {
				for mt := range 2 {
					t.lvl[i][seg][ref][mt] = uint8(lf.Level(fh.LoopFilterLevel[i], 0, segActive, fh.FeatureData[seg][feature],
						fh.LoopFilterDeltaEnabled, ref, fh.LoopFilterRefDeltas[ref], fh.LoopFilterModeDeltas[mt]))
				}
			}
		}
	}
}

// loopFilterRows deblocks 64-luma-row units [r0, r1) in place on d.cur.
// Within each unit all vertical edges are filtered before the horizontal
// ones, which is equivalent to the spec's frame-wide pass order because
// vertical edges only touch their own unit and horizontal edges of a unit
// only reach up to 7 rows into the unit above. See postfilter_cdef.go for
// the pipelining rules.
func (d *Decoder) loopFilterRows(r0, r1 int) {
	f := d.cur
	fh := &d.fh
	r1 = min(r1, (fh.MiRows+15)>>4)
	if r0 >= r1 {
		return
	}
	var tabv lfLevels
	tab := &tabv
	d.lfLevelTable(tab)
	for plane := 0; plane < d.seq.NumPlanes; plane++ {
		if plane != 0 && fh.LoopFilterLevel[1+plane] == 0 {
			continue
		}
		subY := f.subYFor(plane)
		py0 := (r0 * 16) >> uint(subY)
		py1 := min((r1*16)>>uint(subY), (fh.MiRows+subY)>>uint(subY))
		for u := r0; u < r1; u++ {
			a := max(py0, (u*16)>>uint(subY))
			b := min(py1, ((u+1)*16)>>uint(subY))
			if f.BitDepth == 8 {
				lfPlane(d, tab, f.Pix8[plane], f.Stride[plane], plane, a, b)
			} else {
				lfPlane(d, tab, f.Pix16[plane], f.Stride[plane], plane, a, b)
			}
		}
	}
}

// lfEdgeParams returns the filterLen and level for the edge at plane 4x4
// position (px, py), or lvl 0 if the edge is not filtered (7.14.2).
func lfEdgeParams(d *Decoder, tab *lfLevels, plane, pass, px, py, subX, subY int) (filterLen, lvl int) {
	fh := &d.fh
	mi := &d.cur.MI
	x := (px << uint(subX)) * spec.MI_SIZE
	y := (py << uint(subY)) * spec.MI_SIZE
	if x >= fh.FrameWidth || y >= fh.FrameHeight {
		return 0, 0
	}
	if (pass == 0 && x == 0) || (pass == 1 && y == 0) {
		return 0, 0
	}
	dx, dy := 1, 0
	if pass == 1 {
		dx, dy = 0, 1
	}
	row := min((py<<uint(subY))|subY, fh.MiRows-1)
	col := min((px<<uint(subX))|subX, fh.MiCols-1)
	xP, yP := px*4, py*4
	prevRow := row - (dy << uint(subY))
	prevCol := col - (dx << uint(subX))
	info := mi.At(row, col)
	lfTx := d.fs.lfTxSize[plane]
	lst := d.fs.lfStride[plane]
	txSz := int(lfTx[(row>>uint(subY))*lst+(col>>uint(subX))])
	prevTxSz := int(lfTx[(prevRow>>uint(subY))*lst+(prevCol>>uint(subX))])
	planeSize := int(spec.Subsampled_Size[info.MiSize][subX][subY])
	isIntra := info.RefFrame[0] <= spec.INTRA_FRAME
	var isBlockEdge, isTxEdge bool
	// block and transform dimensions are powers of two
	if pass == 0 {
		isBlockEdge = xP&(4*int(spec.Num_4x4_Blocks_Wide[planeSize])-1) == 0
		isTxEdge = xP&(int(spec.Tx_Width[txSz])-1) == 0
	} else {
		isBlockEdge = yP&(4*int(spec.Num_4x4_Blocks_High[planeSize])-1) == 0
		isTxEdge = yP&(int(spec.Tx_Height[txSz])-1) == 0
	}
	if !isTxEdge || !(isBlockEdge || !info.Skip || isIntra) {
		return 0, 0
	}
	filterLen = lf.FilterLen(lf.FilterSize(txSz, prevTxSz, pass, plane), plane)
	lvl = lfStrength(d, tab, row, col, plane, pass)
	if lvl == 0 {
		lvl = lfStrength(d, tab, prevRow, prevCol, plane, pass)
	}
	return filterLen, lvl
}

// lfStrength implements the adaptive filter strength process (7.14.4),
// returning lvl only (limits are derived inside lf.FilterEdge).
func lfStrength(d *Decoder, tab *lfLevels, row, col, plane, pass int) int {
	fh := &d.fh
	mi := &d.cur.MI
	pos := row*mi.Stride + col
	info := mi.AtPos(pos)
	segment := int(info.SegmentID)
	ref := max(int(info.RefFrame[0]), spec.INTRA_FRAME)
	mode := int(info.YMode)
	modeType := 0
	if mode >= spec.NEARESTMV && mode != spec.GLOBALMV && mode != spec.GLOBAL_GLOBALMV {
		modeType = 1
	}
	i := plane + 1
	if plane == 0 {
		i = pass
	}
	if tab.valid {
		return int(tab.lvl[i][segment][ref][modeType])
	}
	deltaLF := 0
	if fh.DeltaLfPresent {
		if fh.DeltaLfMulti {
			deltaLF = int(mi.DeltaLF[pos][i])
		} else {
			deltaLF = int(mi.DeltaLF[pos][0])
		}
	}
	feature := spec.SEG_LVL_ALT_LF_Y_V + i
	segActive := fh.SegmentationEnabled && fh.FeatureEnabled[segment][feature]
	return lf.Level(fh.LoopFilterLevel[i], deltaLF, segActive, fh.FeatureData[segment][feature],
		fh.LoopFilterDeltaEnabled, ref, fh.LoopFilterRefDeltas[ref], fh.LoopFilterModeDeltas[modeType])
}

func lfPlane[P pixel.Pixel](d *Decoder, tab *lfLevels, pix []P, stride, plane, py0, py1 int) {
	fh := &d.fh
	subX := 0
	if plane > 0 {
		subX = d.seq.SubsamplingX
	}
	cols := (fh.MiCols + subX) >> uint(subX)
	// Edges of one pass never touch each other's samples (the filter length
	// is bounded by the transform sizes on both sides, hence by the edge
	// spacing), so each pass splits into concurrent column chunks; the
	// horizontal pass starts after the whole vertical pass.
	nw := max(1, min(d.innerThreads(), cols/32))
	if nw == 1 {
		lfPlaneCols(d, tab, pix, stride, plane, py0, py1, 0, 0, cols)
		lfPlaneCols(d, tab, pix, stride, plane, py0, py1, 1, 0, cols)
		return
	}
	for pass := range 2 {
		var wg sync.WaitGroup
		for k := 1; k < nw; k++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lfPlaneCols(d, tab, pix, stride, plane, py0, py1, pass, k*cols/nw, (k+1)*cols/nw)
			}()
		}
		lfPlaneCols(d, tab, pix, stride, plane, py0, py1, pass, 0, cols/nw)
		wg.Wait()
	}
}

// lfPlaneCols filters the edges of one pass in plane 4x4 columns [c0, c1).
func lfPlaneCols[P pixel.Pixel](d *Decoder, tab *lfLevels, pix []P, stride, plane, py0, py1, pass, c0, c1 int) {
	fh := &d.fh
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = d.seq.SubsamplingX, d.seq.SubsamplingY
	}
	sharp := fh.LoopFilterSharpness
	bd := d.cur.BitDepth
	if pass == 0 {
		// Vertical edges; runs of equal parameters merge down a column.
		for px := c0; px < c1; px++ {
			runStart, runLen, runFL, runLvl := 0, 0, 0, 0
			flush := func() {
				if runLen > 0 && runLvl > 0 {
					lf.FilterEdge(pix, runStart*4*stride+px*4, stride, 1, runLen*4, runFL, runLvl, sharp, bd)
				}
				runLen = 0
			}
			for py := py0; py < py1; py++ {
				fl, lvl := lfEdgeParams(d, tab, plane, 0, px, py, subX, subY)
				if runLen > 0 && (fl != runFL || lvl != runLvl) {
					flush()
				}
				if runLen == 0 {
					runStart, runFL, runLvl = py, fl, lvl
				}
				runLen++
			}
			flush()
		}
		return
	}
	// Horizontal edges; runs merge along a row.
	for py := py0; py < py1; py++ {
		runStart, runLen, runFL, runLvl := 0, 0, 0, 0
		flush := func() {
			if runLen > 0 && runLvl > 0 {
				lf.FilterEdge(pix, py*4*stride+runStart*4, 1, stride, runLen*4, runFL, runLvl, sharp, bd)
			}
			runLen = 0
		}
		for px := c0; px < c1; px++ {
			fl, lvl := lfEdgeParams(d, tab, plane, 1, px, py, subX, subY)
			if runLen > 0 && (fl != runFL || lvl != runLvl) {
				flush()
			}
			if runLen == 0 {
				runStart, runFL, runLvl = px, fl, lvl
			}
			runLen++
		}
		flush()
	}
}
