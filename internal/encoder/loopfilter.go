package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/lf"
	"github.com/taigrr/gav1n/internal/spec"
	"slices"
	"sync"
)

// buildLfTx fills the per-plane transform size maps used by the deblocking
// filter from the coded transform blocks.
func (fe *frameEnc[P]) buildLfTx() {
	for p := 0; p < fe.numPlanes; p++ {
		if len(fe.lfTx[p]) != fe.miRows*fe.miCols {
			fe.lfTx[p] = make([]uint8, fe.miRows*fe.miCols)
		}
	}
	for i := range fe.txbs {
		tb := &fe.txbs[i]
		subX, subY := fe.planeSub(tb.plane)
		rows := (fe.miRows + subY) >> uint(subY)
		cols := (fe.miCols + subX) >> uint(subX)
		w4 := int(spec.Tx_Width[tb.txSz]) >> 2
		h4 := int(spec.Tx_Height[tb.txSz]) >> 2
		m := fe.lfTx[tb.plane]
		for y := tb.y4; y < min(tb.y4+h4, rows); y++ {
			for x := tb.x4; x < min(tb.x4+w4, cols); x++ {
				m[y*fe.miCols+x] = uint8(tb.txSz)
			}
		}
	}
}

func (fe *frameEnc[P]) lfLevel(lvls *[4]int, row, col, i int) int {
	mi := fe.grid.at(row, col)
	ref := max(int(mi.refFrame[0]), spec.INTRA_FRAME)
	modeType := 0
	if mi.isInter {
		mode := int(mi.yMode)
		if mode >= spec.NEARESTMV && mode != spec.GLOBALMV && mode != spec.GLOBAL_GLOBALMV {
			modeType = 1
		}
	}
	fp := fe.fp
	dlf, segOn, segData := fe.aqLfParams(mi, row, col, i)
	return lf.Level(lvls[i], dlf, segOn, segData, fp.lfDeltaEnabled, ref, fp.lfRefDeltas[ref], fp.lfModeDeltas[modeType])
}

func (fe *frameEnc[P]) lfEdge(lvls *[4]int, plane, pass, px, py, subX, subY int) (int, int) {
	x := (px << uint(subX)) * spec.MI_SIZE
	y := (py << uint(subY)) * spec.MI_SIZE
	if x >= fe.visW[0] || y >= fe.visH[0] {
		return 0, 0
	}
	if (pass == 0 && x == 0) || (pass == 1 && y == 0) {
		return 0, 0
	}
	dx, dy := 1, 0
	if pass == 1 {
		dx, dy = 0, 1
	}
	row := min((py<<uint(subY))|subY, fe.miRows-1)
	col := min((px<<uint(subX))|subX, fe.miCols-1)
	xP, yP := px*4, py*4
	prevRow := row - (dy << uint(subY))
	prevCol := col - (dx << uint(subX))
	info := fe.grid.at(row, col)
	m := fe.lfTx[plane]
	txSz := int(m[(row>>uint(subY))*fe.miCols+(col>>uint(subX))])
	prevTxSz := int(m[(prevRow>>uint(subY))*fe.miCols+(prevCol>>uint(subX))])
	planeSize := int(spec.Subsampled_Size[info.miSize][subX][subY])
	isIntra := info.refFrame[0] <= spec.INTRA_FRAME
	var isBlockEdge, isTxEdge bool
	if pass == 0 {
		isBlockEdge = xP%(4*int(spec.Num_4x4_Blocks_Wide[planeSize])) == 0
		isTxEdge = xP%int(spec.Tx_Width[txSz]) == 0
	} else {
		isBlockEdge = yP%(4*int(spec.Num_4x4_Blocks_High[planeSize])) == 0
		isTxEdge = yP%int(spec.Tx_Height[txSz]) == 0
	}
	if !isTxEdge || !(isBlockEdge || !info.skip || isIntra) {
		return 0, 0
	}
	i := plane + 1
	if plane == 0 {
		i = pass
	}
	filterLen := lf.FilterLen(lf.FilterSize(txSz, prevTxSz, pass, plane), plane)
	lvl := fe.lfLevel(lvls, row, col, i)
	if lvl == 0 {
		lvl = fe.lfLevel(lvls, prevRow, prevCol, i)
	}
	return filterLen, lvl
}

// deblockPlane applies the loop filter to one plane of pix with the given
// frame levels (pass 0 = vertical edges first, then pass 1).
func (fe *frameEnc[P]) deblockPlane(pix []P, stride, plane int, lvls *[4]int, passes int) {
	subX, subY := fe.planeSub(plane)
	cols := (fe.miCols + subX) >> uint(subX)
	rows := (fe.miRows + subY) >> uint(subY)
	sharp := fe.fp.lfSharpness
	bd := fe.bitDepth
	if passes&1 != 0 {
		for px := 0; px < cols; px++ {
			runStart, runLen, runFL, runLvl := 0, 0, 0, 0
			flush := func() {
				if runLen > 0 && runLvl > 0 {
					lf.FilterEdge(pix, runStart*4*stride+px*4, stride, 1, runLen*4, runFL, runLvl, sharp, bd)
				}
				runLen = 0
			}
			for py := 0; py < rows; py++ {
				fl, lvl := fe.lfEdge(lvls, plane, 0, px, py, subX, subY)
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
	}
	if passes&2 != 0 {
		for py := 0; py < rows; py++ {
			runStart, runLen, runFL, runLvl := 0, 0, 0, 0
			flush := func() {
				if runLen > 0 && runLvl > 0 {
					lf.FilterEdge(pix, py*4*stride+runStart*4, 1, stride, runLen*4, runFL, runLvl, sharp, bd)
				}
				runLen = 0
			}
			for px := 0; px < cols; px++ {
				fl, lvl := fe.lfEdge(lvls, plane, 1, px, py, subX, subY)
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
}

func (fe *frameEnc[P]) planeSSE(plane int, pix []P, stride int) int64 {
	s := &fe.src[plane]
	var sum int64
	for y := 0; y < fe.visH[plane]; y++ {
		a := s.pix[y*s.stride : y*s.stride+fe.visW[plane]]
		b := pix[y*stride : y*stride+fe.visW[plane]]
		for x := range a {
			d := int64(a[x]) - int64(b[x])
			sum += d * d
		}
	}
	return sum
}

// pickLoopFilter searches deblocking levels per plane and applies them to
// the reconstruction.
func (fe *frameEnc[P]) pickLoopFilter() {
	fp := fe.fp
	fp.lfLevel = [4]int{}
	if fe.lossless || fe.sp.noLoopFilter || fp.allowIntrabc {
		return
	}
	if fe.sp.lfFromQ {
		fe.pickLoopFilterFromQ()
		return
	}
	fe.buildLfTx()
	var bufMu sync.Mutex
	var bufs [3][][]P
	getBuf := func(plane int) []P {
		bufMu.Lock()
		defer bufMu.Unlock()
		if n := len(bufs[plane]); n > 0 {
			b := bufs[plane][n-1]
			bufs[plane] = bufs[plane][:n-1]
			return b
		}
		return make([]P, len(fe.rec[plane].pix))
	}
	putBuf := func(plane int, b []P) {
		bufMu.Lock()
		bufs[plane] = append(bufs[plane], b)
		bufMu.Unlock()
	}
	try := func(plane int, lvls *[4]int, passes int) int64 {
		rp := &fe.rec[plane]
		tmp := getBuf(plane)
		copy(tmp, rp.pix)
		fe.deblockPlane(tmp, rp.stride, plane, lvls, passes)
		d := fe.planeSSE(plane, tmp, rp.stride)
		putBuf(plane, tmp)
		return d
	}
	guess := min(max(int(float64(fe.qIdx)*0.3)-4, 0), 63)
	search := func(plane int, idx []int, passes int) int {
		evalSet := func(levels []int) []int64 {
			out := make([]int64, len(levels))
			var wg sync.WaitGroup
			for i, l := range levels {
				wg.Add(1)
				go func(i, l int) {
					defer wg.Done()
					var lv [4]int
					for _, k := range idx {
						lv[k] = l
					}
					out[i] = try(plane, &lv, passes)
				}(i, l)
			}
			wg.Wait()
			return out
		}
		var first []int
		for _, l := range []int{guess, 0, guess - 16, guess - 8, guess + 8, guess + 16} {
			if l >= 0 && l <= 63 && !slices.Contains(first, l) {
				first = append(first, l)
			}
		}
		res := evalSet(first)
		best, bestSSE := first[0], res[0]
		for i := range first {
			if res[i] < bestSSE || (res[i] == bestSSE && first[i] < best) {
				best, bestSSE = first[i], res[i]
			}
		}
		for step := 4; step >= 1; step >>= 1 {
			var cs []int
			for _, l := range []int{best - step, best + step} {
				if l >= 0 && l <= 63 {
					cs = append(cs, l)
				}
			}
			r := evalSet(cs)
			for i := range cs {
				if r[i] < bestSSE {
					best, bestSSE = cs[i], r[i]
				}
			}
		}
		return best
	}
	for p := 0; p < fe.numPlanes; p++ {
		if len(fe.lfScratch[p]) != len(fe.rec[p].pix) {
			fe.lfScratch[p] = make([]P, len(fe.rec[p].pix))
		}
	}
	var lu, lv2 int
	var wg sync.WaitGroup
	if fe.numPlanes > 1 && fe.threads != 1 {
		wg.Add(2)
		go func() { defer wg.Done(); lu = search(1, []int{2}, 3) }()
		go func() { defer wg.Done(); lv2 = search(2, []int{3}, 3) }()
	}
	l0 := search(0, []int{0, 1}, 3)
	wg.Wait()
	fp.lfLevel[0], fp.lfLevel[1] = l0, l0
	if fe.numPlanes > 1 && (fp.lfLevel[0] != 0 || fp.lfLevel[1] != 0) {
		if fe.threads == 1 {
			lu = search(1, []int{2}, 3)
			lv2 = search(2, []int{3}, 3)
		}
		fp.lfLevel[2], fp.lfLevel[3] = lu, lv2
	}
	lv := fp.lfLevel
	if lv[0] == 0 && lv[1] == 0 {
		return
	}
	for p := 0; p < fe.numPlanes; p++ {
		if p > 0 && lv[p+1] == 0 {
			continue
		}
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			rp := &fe.rec[p]
			fe.deblockPlane(rp.pix, rp.stride, p, &lv, 3)
		}(p)
	}
	wg.Wait()
}
