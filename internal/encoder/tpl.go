package encoder

import (
	"math"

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
}

const tplBlock = 16

type tplStats struct {
	intra, inter, dep []float64
	mvx, mvy, ref     []int
}

// tplAnalysis is a source-based TPL model (libaom tpl_model.c): per 16x16
// block intra/inter SATD, backward propagation of dependency cost, then
// per-frame q from qstep_ratio = sqrt(r0), r0 = intra / (intra + dep).
func tplAnalysis(frames []*Picture, order []tplFrame, w, h, bitDepth int, baseQ int) tplResult {
	res := tplResult{qDelta: make([]int, len(order)), r0: make([]float64, len(order))}
	if baseQ <= 0 || len(order) == 0 {
		return res
	}
	luma := make(map[int]*srcPlane)
	lumaDS := make(map[int]*srcPlane)
	get := func(d int) (*srcPlane, *srcPlane) {
		if sp, ok := luma[d]; ok {
			return sp, lumaDS[d]
		}
		sp := loadPlane(frames[d], 0, w, h)
		ds := downsample2(&sp)
		luma[d], lumaDS[d] = &sp, &ds
		return &sp, &ds
	}
	cols, rows := (w+tplBlock-1)/tplBlock, (h+tplBlock-1)/tplBlock
	nb := cols * rows
	pos := make(map[int]int, len(order))
	stats := make([]tplStats, len(order))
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
				bx, by := c*tplBlock, r*tplBlock
				ic := float64(tplIntraCost(cur, bx, by, int32(1)<<(bitDepth-1)))
				st.intra[b], st.inter[b], st.ref[b] = ic, ic, -1
				for _, rd := range f.refs {
					ref, refDS := get(rd)
					mx8, my8, _ := motionSearch(cur, ref, curDS, refDS, bx, by, tplBlock, tplBlock, 6)
					mx, my := (mx8+4)>>3, (my8+4)>>3
					cost := float64(tplSATD(cur, ref, bx, by, mx, my))
					if cost < st.inter[b] {
						st.inter[b], st.ref[b], st.mvx[b], st.mvy[b] = cost, rd, mx, my
					}
				}
			}
		}
		stats[i] = st
	}
	// Backward propagation in reverse coding order.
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
			px := (b%cols)*tplBlock + st.mvx[b]
			py := (b/cols)*tplBlock + st.mvy[b]
			c0, r0 := floorDiv(px, tplBlock), floorDiv(py, tplBlock)
			for dr := 0; dr < 2; dr++ {
				for dc := 0; dc < 2; dc++ {
					cc, rr := c0+dc, r0+dr
					if cc < 0 || rr < 0 || cc >= cols || rr >= rows {
						continue
					}
					ox := tplBlock - abs(px-cc*tplBlock)
					oy := tplBlock - abs(py-rr*tplBlock)
					if ox <= 0 || oy <= 0 {
						continue
					}
					rs.dep[rr*cols+cc] += amt * float64(ox*oy) / (tplBlock * tplBlock)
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
		target := baseStep * math.Sqrt(r0)
		q := baseQ
		for q > 1 && float64(spec.Ac_Qlookup[bdIdx][q-1]) >= target {
			q--
		}
		res.qDelta[i] = max(q-baseQ, -baseQ/2)
	}
	return res
}

func floorDiv(a, b int) int {
	if a >= 0 {
		return a / b
	}
	return -((-a + b - 1) / b)
}

func hadamardBlock(diff []int32, n int) int64 {
	var s int64
	var d [16]int32
	for y := 0; y < n; y += 4 {
		for x := 0; x < n; x += 4 {
			for j := 0; j < 4; j++ {
				for k := 0; k < 4; k++ {
					d[j*4+k] = diff[(y+j)*n+x+k]
				}
			}
			s += satd4(&d)
		}
	}
	return s
}

func tplSATD(cur, ref *srcPlane, bx, by, mx, my int) int64 {
	var diff [tplBlock * tplBlock]int32
	for y := 0; y < tplBlock; y++ {
		for x := 0; x < tplBlock; x++ {
			diff[y*tplBlock+x] = cur.at(bx+x, by+y) - ref.at(bx+x+mx, by+y+my)
		}
	}
	return hadamardBlock(diff[:], tplBlock)
}

// tplIntraCost is the best SATD among DC/V/H/average predictors built
// from source neighbours.
func tplIntraCost(cur *srcPlane, bx, by int, mid int32) int64 {
	const n = tplBlock
	var top, left [n]int32
	haveT, haveL := by > 0, bx > 0
	var sum int32
	cnt := int32(0)
	for i := 0; i < n; i++ {
		top[i], left[i] = mid, mid
		if haveT {
			top[i] = cur.at(bx+i, by-1)
			sum += top[i]
			cnt++
		}
		if haveL {
			left[i] = cur.at(bx-1, by+i)
			sum += left[i]
			cnt++
		}
	}
	dc := mid
	if cnt > 0 {
		dc = (sum + cnt/2) / cnt
	}
	var diff [n * n]int32
	best := int64(math.MaxInt64)
	for mode := 0; mode < 4; mode++ {
		if (mode == 1 && !haveT) || (mode == 2 && !haveL) || (mode == 3 && !(haveT && haveL)) {
			continue
		}
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				var p int32
				switch mode {
				case 0:
					p = dc
				case 1:
					p = top[x]
				case 2:
					p = left[y]
				case 3:
					p = (top[x] + left[y]) / 2
				}
				diff[y*n+x] = cur.at(bx+x, by+y) - p
			}
		}
		best = min(best, hadamardBlock(diff[:], n))
	}
	return best
}
