package decoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/cdef"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Post-filter pipelining (64-luma-row units, "rows" below):
//
//   - loopFilterRows(r0, r1) deblocks rows [r0, r1). It must be called in
//     increasing row order, each call after the previous one finished. Row r
//     may be deblocked once tile decoding of row r+1 is complete (intra
//     prediction of row r+1 reads undeblocked samples of row r) and row r-1
//     has been deblocked (its top horizontal edge modifies up to 6 rows of
//     row r-1).
//   - cdefRows(r0, r1) applies CDEF to rows [r0, r1), after cdefBegin. Calls
//     must be sequential in increasing row order (CDEF keeps pre-filter line
//     buffers of the previous row). Row r may run once loopFilterRows has
//     completed row r+1 (CDEF reads 2 deblocked rows below, and deblocking
//     row r+1 reads/modifies the bottom of row r). cdefEnd returns
//     CdefFrame.
//   - When loop restoration or superres is used, CDEF writes to a separate
//     pooled frame and d.cur keeps the deblocked samples; otherwise CDEF
//     runs in place on d.cur.

// cdefState is the per-decoder CDEF scratch, reused across frames.
type cdefState struct {
	active  bool
	inPlace bool
	dst     *Frame
	padW    [3]int
	above   [3][]uint16 // pre-CDEF last 2 rows of the previous 64-row unit
	next    [3][]uint16
	lineW   [3]int
	// ws[k] is the scratch of the k-th column chunk of a unit row. Chunks
	// run concurrently; ws[0] is used when a row is processed serially.
	ws []cdefScratch
}

// cdefScratch is the scratch of one sequential run of units along a row.
type cdefScratch struct {
	pad  [3][]uint16
	left [3][]uint16 // pre-CDEF last 2 columns of the previous unit
	// right holds the pre-CDEF first Border columns of the unit after the
	// chunk (in-place mode), which a concurrent chunk may already filter.
	right    [3][]uint16
	hasRight bool
}

// cdefFrame applies the CDEF process (7.15) to the whole frame and returns
// CdefFrame (d.cur itself when CDEF is a no-op or runs in place).
func (d *Decoder) cdefFrame() *Frame {
	if !d.cdefBegin(true) {
		return d.cur
	}
	d.cdefRows(0, (d.fh.MiRows+15)>>4)
	return d.cdefEnd()
}

func cdefHasStrength(d *Decoder) bool {
	fh := &d.fh
	for i := 0; i < 1<<uint(fh.CdefBits); i++ {
		if fh.CdefYPriStrength[i] != 0 || fh.CdefYSecStrength[i] != 0 ||
			(d.seq.NumPlanes > 1 && (fh.CdefUVPriStrength[i] != 0 || fh.CdefUVSecStrength[i] != 0)) {
			return true
		}
	}
	return false
}

// cdefBegin prepares CDEF for the current frame; it reports false when
// CDEF leaves every sample unchanged.
// copyAll copies the whole source frame into a separate destination; the
// pipelined path copies unit rows itself (copyUnitRows) and passes false.
func (d *Decoder) cdefBegin(copyAll bool) bool {
	fh := &d.fh
	cs := &d.cdef
	cs.active = false
	if !d.seq.EnableCdef || fh.CodedLossless || fh.AllowIntrabc || !cdefHasStrength(d) {
		return false
	}
	cs.active = true
	src := d.cur
	cs.inPlace = !fh.UsesLr && !fh.UseSuperres
	if cs.inPlace {
		cs.dst = src
	} else {
		cs.dst = d.allocFrame(src.Width, src.Height, src.BitDepth, src.SubX, src.SubY, src.NumPlanes)
		for p := 0; p < src.NumPlanes && copyAll; p++ {
			if src.BitDepth == 8 {
				copy(cs.dst.Pix8[p], src.Pix8[p])
			} else {
				copy(cs.dst.Pix16[p], src.Pix16[p])
			}
		}
	}
	nw := cdefChunks(d)
	for len(cs.ws) < nw {
		cs.ws = append(cs.ws, cdefScratch{})
	}
	for p := 0; p < src.NumPlanes; p++ {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = src.SubX, src.SubY
		}
		uw, uh := 64>>uint(sx), 64>>uint(sy)
		cs.padW[p] = uw + 2*cdef.Border
		lw := ((((fh.MiCols + 15) &^ 15) * spec.MI_SIZE) >> uint(sx)) + 2*cdef.Border
		cs.lineW[p] = lw
		cs.above[p] = resize(cs.above[p], 2*lw)
		cs.next[p] = resize(cs.next[p], 2*lw)
		for k := range cs.ws[:nw] {
			ws := &cs.ws[k]
			ws.pad[p] = resize(ws.pad[p], cs.padW[p]*(uh+2*cdef.Border))
			ws.left[p] = resize(ws.left[p], 2*uh)
			ws.right[p] = resize(ws.right[p], cdef.Border*uh)
		}
	}
	return true
}

// cdefEnd returns CdefFrame after all rows were processed.
func (d *Decoder) cdefEnd() *Frame {
	if !d.cdef.active {
		return d.cur
	}
	d.cdef.active = false
	return d.cdef.dst
}

// cdefRows applies CDEF to 64-luma-row units [r0, r1). See the pipelining
// rules above.
func (d *Decoder) cdefRows(r0, r1 int) {
	if !d.cdef.active {
		return
	}
	if d.cur.BitDepth == 8 {
		cdefRowsT(d, d.cur.Pix8, d.cdef.dst.Pix8, r0, r1)
	} else {
		cdefRowsT(d, d.cur.Pix16, d.cdef.dst.Pix16, r0, r1)
	}
}

func cdefRowsT[P pixel.Pixel](d *Decoder, src, dst [3][]P, r0, r1 int) {
	fh := &d.fh
	cs := &d.cdef
	f := d.cur
	numPlanes := f.NumPlanes
	sbCols := (fh.MiCols + 15) >> 4
	r1 = min(r1, (fh.MiRows+15)>>4)
	for sbr := r0; sbr < r1; sbr++ {
		if cs.inPlace {
			// Save the pre-CDEF bottom two rows of this unit row.
			for p := range numPlanes {
				sy := 0
				if p > 0 {
					sy = f.SubY
				}
				uh := 64 >> uint(sy)
				h := (fh.MiRows * spec.MI_SIZE) >> uint(sy)
				w := min((fh.MiCols*spec.MI_SIZE)>>uint(f.subXFor(p)), cs.lineW[p]-2*cdef.Border)
				for k := range 2 {
					y := sbr*uh + uh - 2 + k
					ln := cs.next[p][k*cs.lineW[p]+cdef.Border:]
					if y >= h {
						continue
					}
					row := src[p][y*f.Stride[p]:]
					for x := range w {
						ln[x] = uint16(row[x])
					}
				}
			}
		}
		cdefRowChunks(d, src, dst, sbr, sbCols)
		if cs.inPlace {
			cs.above, cs.next = cs.next, cs.above
		}
	}
}

func (f *Frame) subXFor(p int) int {
	if p == 0 {
		return 0
	}
	return f.SubX
}

func (f *Frame) subYFor(p int) int {
	if p == 0 {
		return 0
	}
	return f.SubY
}

// buildPad fills the padded pre-CDEF source of one 64x64 unit for plane p.
func buildPad[P pixel.Pixel](d *Decoder, ws *cdefScratch, useRight bool, src []P, p, sbr, sbc int) {
	fh := &d.fh
	cs := &d.cdef
	f := d.cur
	sx, sy := f.subXFor(p), f.subYFor(p)
	uw, uh := 64>>uint(sx), 64>>uint(sy)
	W := (fh.MiCols * spec.MI_SIZE) >> uint(sx)
	H := (fh.MiRows * spec.MI_SIZE) >> uint(sy)
	X0, Y0 := sbc*uw, sbr*uh
	pw := cs.padW[p]
	pad := ws.pad[p]
	stride := f.Stride[p]
	B := cdef.Border
	// Columns [xa, xb) in pad coordinates are inside the frame region.
	xa := max(0, B-X0)
	xb := min(pw, W-X0+B)
	for y := -B; y < uh+B; y++ {
		pr := pad[(y+B)*pw : (y+B+1)*pw]
		gy := Y0 + y
		if gy < 0 || gy >= H || xa >= xb {
			for i := range pr {
				pr[i] = cdef.VeryLarge
			}
			continue
		}
		for i := 0; i < xa; i++ {
			pr[i] = cdef.VeryLarge
		}
		for i := xb; i < pw; i++ {
			pr[i] = cdef.VeryLarge
		}
		if cs.inPlace && y < 0 {
			ln := cs.above[p][(y+B)*cs.lineW[p]:]
			// line buffer index: gx + Border
			copy(pr[xa:xb], ln[X0-B+xa+B:X0-B+xb+B])
			continue
		}
		row := src[gy*stride:]
		s := X0 - B
		lo := xa
		if cs.inPlace && y < uh && xa < B {
			// Left columns come from the saved pre-CDEF buffer.
			lb := ws.left[p][y*2:]
			for i := xa; i < B; i++ {
				pr[i] = lb[i]
			}
			lo = B
		}
		hi := xb
		if useRight && y < uh && xb > B+uw {
			// Right columns come from the saved pre-CDEF buffer.
			rb := ws.right[p][y*B:]
			for i := B + uw; i < xb; i++ {
				pr[i] = rb[i-B-uw]
			}
			hi = B + uw
		}
		seg := row[s+lo : s+hi]
		dr := pr[lo:hi]
		for i, v := range seg {
			dr[i] = uint16(v)
		}
	}
}

func cdefUnit[P pixel.Pixel](d *Decoder, ws *cdefScratch, useRight bool, src, dst [3][]P, sbr, sbc int) {
	fh := &d.fh
	cs := &d.cdef
	f := d.cur
	mi := &f.MI
	numPlanes := f.NumPlanes
	r0, c0 := sbr*16, sbc*16
	r1, c1 := min(r0+16, fh.MiRows), min(c0+16, fh.MiCols)
	idx := int(d.fs.cdefIdx[sbr*d.fs.cdefStride+sbc])
	skipAt := func(r, c int) bool {
		return mi.At(min(r, fh.MiRows-1), min(c, fh.MiCols-1)).Skip
	}
	hasWork := false
	if idx != -1 {
	scan:
		for r := r0; r < r1; r += 2 {
			for c := c0; c < c1; c += 2 {
				if !(skipAt(r, c) && skipAt(r+1, c) && skipAt(r, c+1) && skipAt(r+1, c+1)) {
					hasWork = true
					break scan
				}
			}
		}
	}
	if !hasWork {
		if cs.inPlace {
			cdefSaveLeft(d, ws, src, sbr, sbc)
		}
		return
	}
	// planes whose strengths are both zero are left as they are (dst
	// already holds the pre-CDEF samples), so they need no padded copy
	yActive := fh.CdefYPriStrength[idx]|fh.CdefYSecStrength[idx] != 0
	uvActive := numPlanes > 1 && fh.CdefUVPriStrength[idx]|fh.CdefUVSecStrength[idx] != 0
	for p := range numPlanes {
		if p == 0 && yActive || p > 0 && uvActive {
			buildPad(d, ws, useRight, src[p], p, sbr, sbc)
		}
	}
	needDir := fh.CdefYPriStrength[idx] != 0 || uvActive && fh.CdefUVPriStrength[idx] != 0
	if cs.inPlace {
		cdefSaveLeft(d, ws, src, sbr, sbc)
	}
	bd := f.BitDepth
	csh := bd - 8
	subX, subY := f.SubX, f.SubY
	B := cdef.Border
	for r := r0; r < r1; r += 2 {
		for c := c0; c < c1; c += 2 {
			if skipAt(r, c) && skipAt(r+1, c) && skipAt(r, c+1) && skipAt(r+1, c+1) {
				continue
			}
			lx, ly := (c-c0)*spec.MI_SIZE, (r-r0)*spec.MI_SIZE
			pw := cs.padW[0]
			po := (ly+B)*pw + lx + B
			x0, y0 := c*spec.MI_SIZE, r*spec.MI_SIZE
			// Direction reads the block itself (not yet filtered even in
			// place), including samples past the region edge.
			yDir, variance := 0, 0
			if needDir {
				yDir, variance = cdef.Direction(src[0], y0*f.Stride[0]+x0, f.Stride[0], bd)
			}
			priStr := fh.CdefYPriStrength[idx] << uint(csh)
			secStr := fh.CdefYSecStrength[idx] << uint(csh)
			dir := 0
			if priStr != 0 {
				dir = yDir
				priStr = cdef.PriStrength(priStr, variance)
			}
			if priStr|secStr != 0 {
				cdef.Filter(dst[0], y0*f.Stride[0]+x0, f.Stride[0], ws.pad[0], po, pw,
					8, 8, priStr, secStr, fh.CdefDamping+csh, dir, bd)
			}
			if !uvActive {
				continue
			}
			priStr = fh.CdefUVPriStrength[idx] << uint(csh)
			secStr = fh.CdefUVSecStrength[idx] << uint(csh)
			dir = 0
			if priStr != 0 {
				dir = cdef.UVDir(subX, subY, yDir)
			}
			xc, yc := x0>>uint(subX), y0>>uint(subY)
			w, h := 8>>uint(subX), 8>>uint(subY)
			pwc := cs.padW[1]
			pc := ((ly>>uint(subY))+B)*pwc + (lx >> uint(subX)) + B
			for p := 1; p < 3; p++ {
				cdef.Filter(dst[p], yc*f.Stride[p]+xc, f.Stride[p], ws.pad[p], pc, pwc,
					w, h, priStr, secStr, fh.CdefDamping+csh-1, dir, bd)
			}
		}
	}
}

// cdefSaveLeft stores the pre-CDEF rightmost two columns of a unit for use
// as the left border of the next unit (in-place mode only). It must run
// before the unit is filtered.
func cdefSaveLeft[P pixel.Pixel](d *Decoder, ws *cdefScratch, src [3][]P, sbr, sbc int) {
	fh := &d.fh
	f := d.cur
	for p := range f.NumPlanes {
		sx, sy := f.subXFor(p), f.subYFor(p)
		uw, uh := 64>>uint(sx), 64>>uint(sy)
		W := (fh.MiCols * spec.MI_SIZE) >> uint(sx)
		H := (fh.MiRows * spec.MI_SIZE) >> uint(sy)
		x := sbc*uw + uw - 2
		if x+2 > W {
			continue // the next unit does not exist
		}
		lb := ws.left[p]
		st := f.Stride[p]
		for y := range min(uh, H-sbr*uh) {
			o := (sbr*uh+y)*st + x
			lb[2*y] = uint16(src[p][o])
			lb[2*y+1] = uint16(src[p][o+1])
		}
	}
}

// cdefChunks is the number of column chunks a unit row is split into.
func cdefChunks(d *Decoder) int {
	sbCols := (d.fh.MiCols + 15) >> 4
	return max(1, min(d.innerThreads(), sbCols/4))
}

// cdefRowChunks filters the units of one row, splitting the row into
// column chunks that run concurrently. In place, a chunk's first unit needs
// the pre-CDEF right columns of the unit before it and its last unit the
// pre-CDEF left columns of the unit after it; both are saved before the
// chunks start, so every chunk reads exactly what the serial order reads.
func cdefRowChunks[P pixel.Pixel](d *Decoder, src, dst [3][]P, sbr, sbCols int) {
	cs := &d.cdef
	nw := min(cdefChunks(d), len(cs.ws))
	if nw <= 1 {
		ws := &cs.ws[0]
		ws.hasRight = false
		for sbc := range sbCols {
			cdefUnit(d, ws, false, src, dst, sbr, sbc)
		}
		return
	}
	start := func(k int) int { return k * sbCols / nw }
	for k := range nw {
		ws := &cs.ws[k]
		ws.hasRight = false
		if !cs.inPlace {
			continue
		}
		if k > 0 {
			cdefSaveLeft(d, ws, src, sbr, start(k)-1)
		}
		if k < nw-1 {
			cdefSaveRight(d, ws, src, sbr, start(k+1))
			ws.hasRight = true
		}
	}
	var wg sync.WaitGroup
	run := func(k int) {
		ws := &cs.ws[k]
		s, e := start(k), start(k+1)
		for sbc := s; sbc < e; sbc++ {
			cdefUnit(d, ws, ws.hasRight && sbc == e-1, src, dst, sbr, sbc)
		}
	}
	for k := 1; k < nw; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(k)
		}()
	}
	run(0)
	wg.Wait()
}

// cdefSaveRight stores the pre-CDEF first Border columns of unit sbc.
func cdefSaveRight[P pixel.Pixel](d *Decoder, ws *cdefScratch, src [3][]P, sbr, sbc int) {
	fh := &d.fh
	f := d.cur
	B := cdef.Border
	for p := range f.NumPlanes {
		sx, sy := f.subXFor(p), f.subYFor(p)
		uw, uh := 64>>uint(sx), 64>>uint(sy)
		W := (fh.MiCols * spec.MI_SIZE) >> uint(sx)
		H := (fh.MiRows * spec.MI_SIZE) >> uint(sy)
		x := sbc * uw
		n := min(B, W-x)
		rb := ws.right[p]
		st := f.Stride[p]
		for y := range min(uh, H-sbr*uh) {
			o := (sbr*uh+y)*st + x
			for i := range n {
				rb[y*B+i] = uint16(src[p][o+i])
			}
		}
	}
}
