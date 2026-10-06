package decoder

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/dsp/lf"
	"github.com/taigrr/gav1n/internal/spec"
)

type pfCase struct {
	bd, subX, subY, numPlanes int
}

func newPostfilterDecoder(r *rand.Rand, c pfCase) *Decoder {
	d := New(Options{})
	d.seq = &SequenceHeader{}
	d.seq.BitDepth = c.bd
	d.seq.SubsamplingX, d.seq.SubsamplingY = c.subX, c.subY
	d.seq.NumPlanes = c.numPlanes
	d.seq.EnableCdef = true
	fh := &d.fh
	fh.MiRows = 8 + r.IntN(44)
	fh.MiCols = 8 + r.IntN(44)
	fh.FrameWidth = fh.MiCols*4 - r.IntN(4)
	fh.FrameHeight = fh.MiRows*4 - r.IntN(4)
	for i := range 4 {
		fh.LoopFilterLevel[i] = r.IntN(64)
	}
	fh.LoopFilterSharpness = r.IntN(8)
	fh.LoopFilterDeltaEnabled = r.IntN(2) == 0
	for i := range fh.LoopFilterRefDeltas {
		fh.LoopFilterRefDeltas[i] = r.IntN(127) - 63
	}
	fh.LoopFilterModeDeltas = [2]int{r.IntN(127) - 63, r.IntN(127) - 63}
	fh.DeltaLfPresent = r.IntN(2) == 0
	fh.DeltaLfMulti = r.IntN(2) == 0
	fh.SegmentationEnabled = r.IntN(2) == 0
	for s := range spec.MAX_SEGMENTS {
		for f := range spec.SEG_LVL_MAX {
			fh.FeatureEnabled[s][f] = r.IntN(2) == 0
			fh.FeatureData[s][f] = r.IntN(127) - 63
		}
	}
	fh.CdefDamping = 3 + r.IntN(4)
	fh.CdefBits = r.IntN(4)
	for i := range 8 {
		fh.CdefYPriStrength[i] = r.IntN(16)
		fh.CdefYSecStrength[i] = []int{0, 1, 2, 4}[r.IntN(4)]
		fh.CdefUVPriStrength[i] = r.IntN(16)
		fh.CdefUVSecStrength[i] = []int{0, 1, 2, 4}[r.IntN(4)]
	}
	w, h := fh.FrameWidth, fh.FrameHeight
	f := newFrame(w, h, c.bd, c.subX, c.subY, c.numPlanes)
	f.MI.alloc(fh.MiRows, fh.MiCols)
	for i := range f.MI.Blocks {
		f.MI.Idx[i] = int32(i)
		m := &f.MI.Blocks[i]
		for {
			m.MiSize = uint8(r.IntN(spec.BLOCK_SIZES))
			if spec.Subsampled_Size[m.MiSize][c.subX][c.subY] < spec.BLOCK_SIZES {
				break
			}
		}
		m.Skip = r.IntN(2) == 0
		m.RefFrame[0] = int8(r.IntN(8))
		m.YMode = uint8(r.IntN(25))
		m.SegmentID = uint8(r.IntN(8))
		for j := range 4 {
			f.MI.DeltaLF[i][j] = int8(r.IntN(31) - 15)
		}
	}
	mx := (1 << c.bd) - 1
	for p := range c.numPlanes {
		base := r.IntN(mx)
		n := len(f.Pix16[p])
		if c.bd == 8 {
			n = len(f.Pix8[p])
		}
		for i := range n {
			v := base + r.IntN(1+(16<<(c.bd-8))) - (8 << (c.bd - 8))
			if r.IntN(50) == 0 {
				base = r.IntN(mx)
			}
			v = clip3(0, mx, v)
			if c.bd == 8 {
				f.Pix8[p][i] = uint8(v)
			} else {
				f.Pix16[p][i] = uint16(v)
			}
		}
	}
	d.cur = f
	d.fs.cdefStride = (fh.MiCols + 15) >> 4
	d.fs.cdefIdx = make([]int8, d.fs.cdefStride*((fh.MiRows+15)>>4))
	for i := range d.fs.cdefIdx {
		d.fs.cdefIdx[i] = int8(r.IntN(1<<fh.CdefBits+1) - 1)
	}
	for p := range c.numPlanes {
		d.fs.lfStride[p] = fh.MiCols
		d.fs.lfTxSize[p] = make([]uint8, fh.MiRows*fh.MiCols)
		// Uniform tx size per 16x16-sample cell keeps edges consistent.
		var cell [64][64]uint8
		for i := range cell {
			for j := range cell[i] {
				cell[i][j] = uint8(r.IntN(spec.TX_SIZES_ALL))
			}
		}
		for i := range d.fs.lfTxSize[p] {
			d.fs.lfTxSize[p][i] = cell[(i/fh.MiCols)>>2][(i%fh.MiCols)>>2]
		}
	}
	return d
}

func framePixels(f *Frame, p int) []int {
	if f.BitDepth == 8 {
		out := make([]int, len(f.Pix8[p]))
		for i, v := range f.Pix8[p] {
			out[i] = int(v)
		}
		return out
	}
	out := make([]int, len(f.Pix16[p]))
	for i, v := range f.Pix16[p] {
		out[i] = int(v)
	}
	return out
}

// refLoopFilter is a literal transcription of 7.14.1-7.14.5 that invokes the
// (separately verified) sample filter on each 4-sample edge.
func refLoopFilter(d *Decoder, pix [3][]uint16) {
	fh := &d.fh
	seq := d.seq
	mi := &d.cur.MI
	at := func(row, col int) *MIInfo {
		return mi.At(min(row, fh.MiRows-1), min(col, fh.MiCols-1))
	}
	strength := func(row, col, plane, pass int) int {
		m := at(row, col)
		segment := int(m.SegmentID)
		ref := int(m.RefFrame[0])
		mode := int(m.YMode)
		modeType := 0
		if mode >= spec.NEARESTMV && mode != spec.GLOBALMV && mode != spec.GLOBAL_GLOBALMV {
			modeType = 1
		}
		i := plane + 1
		if plane == 0 {
			i = pass
		}
		deltaLF := 0
		if fh.DeltaLfPresent {
			dl := mi.DeltaLF[min(row, fh.MiRows-1)*mi.Stride+min(col, fh.MiCols-1)]
			if !fh.DeltaLfMulti {
				deltaLF = int(dl[0])
			} else {
				deltaLF = int(dl[i])
			}
		}
		baseFilterLevel := clip3(0, spec.MAX_LOOP_FILTER, deltaLF+fh.LoopFilterLevel[i])
		lvlSeg := baseFilterLevel
		feature := spec.SEG_LVL_ALT_LF_Y_V + i
		if fh.SegmentationEnabled && fh.FeatureEnabled[segment][feature] {
			lvlSeg = clip3(0, spec.MAX_LOOP_FILTER, fh.FeatureData[segment][feature]+lvlSeg)
		}
		if fh.LoopFilterDeltaEnabled {
			nShift := lvlSeg >> 5
			if ref == spec.INTRA_FRAME {
				lvlSeg += fh.LoopFilterRefDeltas[spec.INTRA_FRAME] << nShift
			} else {
				lvlSeg += (fh.LoopFilterRefDeltas[ref] << nShift) + (fh.LoopFilterModeDeltas[modeType] << nShift)
			}
			lvlSeg = clip3(0, spec.MAX_LOOP_FILTER, lvlSeg)
		}
		return lvlSeg
	}
	for plane := 0; plane < seq.NumPlanes; plane++ {
		if !(plane == 0 || fh.LoopFilterLevel[1+plane] != 0) {
			continue
		}
		stride := d.cur.Stride[plane]
		for pass := range 2 {
			rowStep, colStep := 1, 1
			if plane > 0 {
				rowStep, colStep = 1<<seq.SubsamplingY, 1<<seq.SubsamplingX
			}
			for row := 0; row < fh.MiRows; row += rowStep {
				for col := 0; col < fh.MiCols; col += colStep {
					subX, subY := 0, 0
					if plane > 0 {
						subX, subY = seq.SubsamplingX, seq.SubsamplingY
					}
					dx, dy := 1, 0
					if pass == 1 {
						dx, dy = 0, 1
					}
					x, y := col*spec.MI_SIZE, row*spec.MI_SIZE
					r, c := row|subY, col|subX
					onScreen := !(x >= fh.FrameWidth || y >= fh.FrameHeight || (pass == 0 && x == 0) || (pass == 1 && y == 0))
					if !onScreen {
						continue
					}
					xP, yP := x>>subX, y>>subY
					prevRow, prevCol := min(r, fh.MiRows-1)-(dy<<subY), min(c, fh.MiCols-1)-(dx<<subX)
					m := at(r, c)
					lfTx := d.fs.lfTxSize[plane]
					txSz := int(lfTx[(min(r, fh.MiRows-1)>>subY)*fh.MiCols+(min(c, fh.MiCols-1)>>subX)])
					planeSize := int(spec.Subsampled_Size[m.MiSize][subX][subY])
					skip := m.Skip
					isIntra := int(m.RefFrame[0]) <= spec.INTRA_FRAME
					prevTxSz := int(lfTx[(prevRow>>subY)*fh.MiCols+(prevCol>>subX)])
					isBlockEdge := (pass == 0 && xP%(4*int(spec.Num_4x4_Blocks_Wide[planeSize])) == 0) ||
						(pass == 1 && yP%(4*int(spec.Num_4x4_Blocks_High[planeSize])) == 0)
					isTxEdge := (pass == 0 && xP%int(spec.Tx_Width[txSz]) == 0) ||
						(pass == 1 && yP%int(spec.Tx_Height[txSz]) == 0)
					applyFilter := isTxEdge && (isBlockEdge || !skip || isIntra)
					baseSize := 0
					if pass == 0 {
						baseSize = min(int(spec.Tx_Width[prevTxSz]), int(spec.Tx_Width[txSz]))
					} else {
						baseSize = min(int(spec.Tx_Height[prevTxSz]), int(spec.Tx_Height[txSz]))
					}
					filterSize := min(16, baseSize)
					if plane > 0 {
						filterSize = min(8, baseSize)
					}
					lvl := strength(r, c, plane, pass)
					if lvl == 0 {
						lvl = strength(prevRow, prevCol, plane, pass)
					}
					if applyFilter && lvl > 0 {
						step, pitch := stride, 1
						if pass == 1 {
							step, pitch = 1, stride
						}
						lf.FilterEdge(pix[plane], yP*stride+xP, step, pitch, spec.MI_SIZE,
							lf.FilterLen(filterSize, plane), lvl, fh.LoopFilterSharpness, d.seq.BitDepth)
					}
				}
			}
		}
	}
}

func TestLoopFilterFrame(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for _, c := range []pfCase{{8, 1, 1, 3}, {10, 1, 0, 3}, {12, 0, 0, 3}, {8, 0, 0, 1}, {10, 1, 1, 3}} {
		for iter := range 30 {
			d := newPostfilterDecoder(r, c)
			var want [3][]uint16
			for p := range c.numPlanes {
				for _, v := range framePixels(d.cur, p) {
					want[p] = append(want[p], uint16(v))
				}
			}
			refLoopFilter(d, want)
			d.loopFilterFrame()
			for p := range c.numPlanes {
				got := framePixels(d.cur, p)
				for i := range got {
					if got[i] != int(want[p][i]) {
						t.Fatalf("case %+v iter %d plane %d idx %d: got %d want %d", c, iter, p, i, got[i], want[p][i])
					}
				}
			}
		}
	}
}

// refCdef is a literal transcription of 7.15, 7.15.1 and 7.15.3 (the
// direction process uses the verified cdef.Direction kernel via the
// decoder path, so it is re-derived here from the spec as well).
func refCdef(d *Decoder, cur [3][]int) [3][]int {
	fh := &d.fh
	seq := d.seq
	mi := &d.cur.MI
	var out [3][]int
	for p := range seq.NumPlanes {
		out[p] = append([]int(nil), cur[p]...)
	}
	skips := func(r, c int) bool { return mi.At(min(r, fh.MiRows-1), min(c, fh.MiCols-1)).Skip }
	coeffShift := seq.BitDepth - 8
	floorLog2 := func(x int) int {
		s := 0
		for x > 1 {
			x >>= 1
			s++
		}
		return s
	}
	constrain := func(diff, threshold, damping int) int {
		if threshold == 0 {
			return 0
		}
		dampingAdj := max(0, damping-floorLog2(threshold))
		a := abs(diff)
		v := clip3(0, a, threshold-(a>>dampingAdj))
		if diff < 0 {
			return -v
		}
		return v
	}
	direction := func(r, c int) (yDir, vr int) {
		var cost [8]int
		var partial [8][15]int
		st := d.cur.Stride[0]
		x0, y0 := c<<2, r<<2
		for i := range 8 {
			for j := range 8 {
				x := (cur[0][(y0+i)*st+x0+j] >> coeffShift) - 128
				partial[0][i+j] += x
				partial[1][i+j/2] += x
				partial[2][i] += x
				partial[3][3+i-j/2] += x
				partial[4][7+i-j] += x
				partial[5][3-i/2+j] += x
				partial[6][j] += x
				partial[7][i/2+j] += x
			}
		}
		dt := spec.Div_Table
		for i := range 8 {
			cost[2] += partial[2][i] * partial[2][i]
			cost[6] += partial[6][i] * partial[6][i]
		}
		cost[2] *= int(dt[8])
		cost[6] *= int(dt[8])
		for i := range 7 {
			cost[0] += (partial[0][i]*partial[0][i] + partial[0][14-i]*partial[0][14-i]) * int(dt[i+1])
			cost[4] += (partial[4][i]*partial[4][i] + partial[4][14-i]*partial[4][14-i]) * int(dt[i+1])
		}
		cost[0] += partial[0][7] * partial[0][7] * int(dt[8])
		cost[4] += partial[4][7] * partial[4][7] * int(dt[8])
		for i := 1; i < 8; i += 2 {
			for j := range 5 {
				cost[i] += partial[i][3+j] * partial[i][3+j]
			}
			cost[i] *= int(dt[8])
			for j := range 3 {
				cost[i] += (partial[i][j]*partial[i][j] + partial[i][10-j]*partial[i][10-j]) * int(dt[2*j+2])
			}
		}
		best := 0
		for i := range 8 {
			if cost[i] > best {
				best = cost[i]
				yDir = i
			}
		}
		return yDir, (best - cost[(yDir+4)&7]) >> 10
	}
	filter := func(plane, r, c, priStr, secStr, damping, dir int) {
		subX, subY := 0, 0
		if plane > 0 {
			subX, subY = seq.SubsamplingX, seq.SubsamplingY
		}
		st := d.cur.Stride[plane]
		x0, y0 := (c*spec.MI_SIZE)>>subX, (r*spec.MI_SIZE)>>subY
		w, h := 8>>subX, 8>>subY
		getAt := func(i, j, dir, k, sign int) (int, bool) {
			y := y0 + i + sign*int(spec.Cdef_Directions[dir][k][0])
			x := x0 + j + sign*int(spec.Cdef_Directions[dir][k][1])
			candR, candC := (y<<subY)>>2, (x<<subX)>>2
			if candC >= 0 && candC < fh.MiCols && candR >= 0 && candR < fh.MiRows {
				return cur[plane][y*st+x], true
			}
			return 0, false
		}
		for i := range h {
			for j := range w {
				// Samples whose own position is outside the region are not
				// meaningful output; skip comparing them by copying.
				if ((y0+i)<<subY)>>2 >= fh.MiRows || ((x0+j)<<subX)>>2 >= fh.MiCols {
					continue
				}
				sum := 0
				x := cur[plane][(y0+i)*st+x0+j]
				mx, mn := x, x
				for k := range 2 {
					for sign := -1; sign <= 1; sign += 2 {
						if p, ok := getAt(i, j, dir, k, sign); ok {
							sum += int(spec.Cdef_Pri_Taps[(priStr>>coeffShift)&1][k]) * constrain(p-x, priStr, damping)
							mx, mn = max(p, mx), min(p, mn)
						}
						for dirOff := -2; dirOff <= 2; dirOff += 4 {
							if s, ok := getAt(i, j, (dir+dirOff)&7, k, sign); ok {
								sum += int(spec.Cdef_Sec_Taps[(priStr>>coeffShift)&1][k]) * constrain(s-x, secStr, damping)
								mx, mn = max(s, mx), min(s, mn)
							}
						}
					}
				}
				neg := 0
				if sum < 0 {
					neg = 1
				}
				out[plane][(y0+i)*st+x0+j] = clip3(mn, mx, x+((8+sum-neg)>>4))
			}
		}
	}
	for r := 0; r < fh.MiRows; r += 2 {
		for c := 0; c < fh.MiCols; c += 2 {
			idx := int(d.fs.cdefIdx[(r>>4)*d.fs.cdefStride+(c>>4)])
			if idx == -1 {
				continue
			}
			skip := skips(r, c) && skips(r+1, c) && skips(r, c+1) && skips(r+1, c+1)
			if skip {
				continue
			}
			yDir, vr := direction(r, c)
			priStr := fh.CdefYPriStrength[idx] << coeffShift
			secStr := fh.CdefYSecStrength[idx] << coeffShift
			dir := 0
			if priStr != 0 {
				dir = yDir
			}
			varStr := 0
			if (vr >> 6) != 0 {
				varStr = min(floorLog2(vr>>6), 12)
			}
			if vr != 0 {
				priStr = (priStr*(4+varStr) + 8) >> 4
			} else {
				priStr = 0
			}
			damping := fh.CdefDamping + coeffShift
			filter(0, r, c, priStr, secStr, damping, dir)
			if seq.NumPlanes == 1 {
				continue
			}
			priStr = fh.CdefUVPriStrength[idx] << coeffShift
			secStr = fh.CdefUVSecStrength[idx] << coeffShift
			dir = 0
			if priStr != 0 {
				dir = int(spec.Cdef_Uv_Dir[seq.SubsamplingX][seq.SubsamplingY][yDir])
			}
			damping = fh.CdefDamping + coeffShift - 1
			filter(1, r, c, priStr, secStr, damping, dir)
			filter(2, r, c, priStr, secStr, damping, dir)
		}
	}
	return out
}

func TestCdefFrame(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	for _, c := range []pfCase{{8, 1, 1, 3}, {10, 1, 0, 3}, {12, 0, 0, 3}, {8, 0, 0, 1}, {10, 1, 1, 3}} {
		for iter := range 30 {
			d := newPostfilterDecoder(r, c)
			var cur [3][]int
			for p := range c.numPlanes {
				cur[p] = framePixels(d.cur, p)
			}
			d.fh.UsesLr = r.IntN(2) == 0
			want := refCdef(d, cur)
			out := d.cdefFrame()
			for p := range c.numPlanes {
				if got := framePixels(d.cur, p); d.fh.UsesLr && !equalInts(got, cur[p]) {
					t.Fatalf("CurrFrame modified")
				}
				subX, subY := 0, 0
				if p > 0 {
					subX, subY = c.subX, c.subY
				}
				got := framePixels(out, p)
				st := out.Stride[p]
				w := (d.fh.MiCols * 4) >> subX
				h := (d.fh.MiRows * 4) >> subY
				for y := range h {
					for x := range w {
						if got[y*st+x] != want[p][y*st+x] {
							t.Fatalf("case %+v iter %d plane %d (%d,%d): got %d want %d", c, iter, p, x, y, got[y*st+x], want[p][y*st+x])
						}
					}
				}
			}
		}
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
