package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/spec"
)

// tplFrame describes one frame of a GOP in coding order.
type tplFrame struct {
	disp  int   // display index into frames
	refs  []int // display indices of references
	layer int
}

// tplResult holds per-frame qindex deltas, indexed like order.
type tplResult struct {
	qDelta []int
	r0     []float64
	maps   []*tplMap
}

// tplMap holds per-block TPL intra and propagated costs of one frame in
// full-resolution blocks of bs pixels.
type tplMap struct {
	bs, cols, rows int
	intra, dep     []float64
	inter          []float64
}

const tplBlock = 16

type tplStats struct {
	intra, inter, dep []float64
	mvx, mvy, ref     []int
}

// tplAnalysis is a source-based TPL model (libaom tpl_model.c): per 16x16
// block intra/inter SATD, backward propagation of dependency cost, then
// per-frame q from qstep_ratio = sqrt(r0), r0 = intra / (intra + dep).
// sc may be nil. speed >= 8 runs on 2x-downsampled luma (8x8 blocks).
func tplAnalysis(sc *srcCache, frames []*Picture, order []tplFrame, w, h, bitDepth, baseQ, speed int) tplResult {
	res := tplResult{qDelta: make([]int, len(order)), r0: make([]float64, len(order))}
	if baseQ <= 0 || len(order) == 0 {
		return res
	}
	if sc == nil {
		sc = newSrcCache(w, h, 1, 1)
		defer sc.release()
	}
	fast := speed >= 8
	bs, pw, ph := tplBlock, w, h
	if fast {
		bs, pw, ph = tplBlock/2, (w+1)>>1, (h+1)>>1
	}
	get := func(d int) (*padPlane, *padPlane) {
		if fast {
			return sc.lumaDS(frames[d]), nil
		}
		return sc.plane(frames[d], 0), sc.lumaDS(frames[d])
	}
	cols, rows := (pw+bs-1)/bs, (ph+bs-1)/bs
	nb := cols * rows
	pos := make(map[int]int, len(order))
	stats := make([]tplStats, len(order))
	mid := uint16(1) << (bitDepth - 1)
	var pred [tplBlock * tplBlock]uint16
	for i, f := range order {
		pos[f.disp] = i
		cur, curDS := get(f.disp)
		st := tplStats{
			intra: make([]float64, nb), inter: make([]float64, nb), dep: make([]float64, nb),
			mvx: make([]int, nb), mvy: make([]int, nb), ref: make([]int, nb),
		}
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				b := r*cols + c
				bx, by := c*bs, r*bs
				ic := float64(tplIntraCost(cur, bx, by, bs, mid, pred[:]))
				st.intra[b], st.inter[b], st.ref[b] = ic, ic, -1
				src := cur.row(bx, by)
				for _, rd := range f.refs {
					ref, refDS := get(rd)
					var mx, my int
					if fast {
						mx, my, _ = fullSearch(cur, ref, bx, by, bs, bs, 0, 0, 4)
					} else {
						mx, my = tplFullPel(cur, ref, curDS, refDS, bx, by, bs)
					}
					cost := float64(encdsp.SATD(src, cur.stride, ref.row(bx+mx, by+my), ref.stride, bs, bs))
					if cost < st.inter[b] {
						st.inter[b], st.ref[b], st.mvx[b], st.mvy[b] = cost, rd, mx, my
					}
				}
			}
		}
		stats[i] = st
	}
	// Backward propagation in reverse coding order.
	area := float64(bs * bs)
	for i := len(order) - 1; i >= 0; i-- {
		st := &stats[i]
		for b := 0; b < nb; b++ {
			if st.ref[b] < 0 {
				continue
			}
			ri, ok := pos[st.ref[b]]
			if !ok || ri >= i {
				continue
			}
			ic := max(st.intra[b], 1)
			ratio := 1 - min(st.inter[b], ic)/ic
			amt := (ic + st.dep[b]) * ratio
			if amt <= 0 {
				continue
			}
			rs := &stats[ri]
			px := (b%cols)*bs + st.mvx[b]
			py := (b/cols)*bs + st.mvy[b]
			c0, r0 := floorDiv(px, bs), floorDiv(py, bs)
			for dr := 0; dr < 2; dr++ {
				for dc := 0; dc < 2; dc++ {
					cc, rr := c0+dc, r0+dr
					if cc < 0 || rr < 0 || cc >= cols || rr >= rows {
						continue
					}
					ox := bs - abs(px-cc*bs)
					oy := bs - abs(py-rr*bs)
					if ox <= 0 || oy <= 0 {
						continue
					}
					rs.dep[rr*cols+cc] += amt * float64(ox*oy) / area
				}
			}
		}
	}
	bdIdx := (bitDepth - 8) >> 1
	baseStep := float64(spec.Ac_Qlookup[bdIdx][min(baseQ, 255)])
	for i := range order {
		var ic, dep float64
		for b := 0; b < nb; b++ {
			ic += stats[i].intra[b]
			dep += stats[i].dep[b]
		}
		r0 := 1.0
		if ic+dep > 0 {
			r0 = ic / (ic + dep)
		}
		res.r0[i] = r0
		fb := bs
		if fast {
			fb = 2 * bs
		}
		res.maps = append(res.maps, &tplMap{bs: fb, cols: cols, rows: rows, intra: stats[i].intra, dep: stats[i].dep, inter: stats[i].inter})
		target := baseStep * math.Sqrt(r0)
		q := baseQ
		for q > 1 && float64(spec.Ac_Qlookup[bdIdx][q-1]) >= target {
			q--
		}
		res.qDelta[i] = max(q-baseQ, -baseQ/2)
	}
	return res
}

// tplFullPel: +-6 coarse search on the downsampled planes, then +-2
// full-pel refinement.
func tplFullPel(cur, ref, curDS, refDS *padPlane, bx, by, bs int) (int, int) {
	dmx, dmy, _ := fullSearch(curDS, refDS, bx/2, by/2, bs/2, bs/2, 0, 0, 6)
	cx, cy := dmx*2, dmy*2
	best := sadAt(cur, ref, bx, by, bs, bs, cx, cy)
	if z := sadAt(cur, ref, bx, by, bs, bs, 0, 0); z <= best {
		best, cx, cy = z, 0, 0
	}
	mx, my, s := fullSearch(cur, ref, bx, by, bs, bs, cx, cy, 2)
	if s < best {
		return mx, my
	}
	return cx, cy
}

func floorDiv(a, b int) int {
	if a >= 0 {
		return a / b
	}
	return -((-a + b - 1) / b)
}

// tplIntraCost is the best SATD among DC/V/H/average predictors built
// from source neighbours.
func tplIntraCost(cur *padPlane, bx, by, n int, mid uint16, pred []uint16) int64 {
	var top, left [tplBlock]uint16
	haveT, haveL := by > 0, bx > 0
	var sum, cnt uint32
	if haveT {
		copy(top[:n], cur.row(bx, by-1))
	}
	for i := 0; i < n; i++ {
		if !haveT {
			top[i] = mid
		} else {
			sum += uint32(top[i])
			cnt++
		}
		if haveL {
			left[i] = cur.row(bx-1, by+i)[0]
			sum += uint32(left[i])
			cnt++
		} else {
			left[i] = mid
		}
	}
	dc := mid
	if cnt > 0 {
		dc = uint16((sum + cnt/2) / cnt)
	}
	src := cur.row(bx, by)
	best := int64(math.MaxInt64)
	for mode := 0; mode < 4; mode++ {
		if (mode == 1 && !haveT) || (mode == 2 && !haveL) || (mode == 3 && !(haveT && haveL)) {
			continue
		}
		for y := 0; y < n; y++ {
			row := pred[y*n : y*n+n]
			switch mode {
			case 0:
				for x := range row {
					row[x] = dc
				}
			case 1:
				copy(row, top[:n])
			case 2:
				for x := range row {
					row[x] = left[y]
				}
			case 3:
				for x := range row {
					row[x] = (top[x] + left[y]) / 2
				}
			}
		}
		best = min(best, encdsp.SATD(src, cur.stride, pred, n, n, n))
	}
	return best
}
