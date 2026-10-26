package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/spec"
)

// lrSgrSets returns the self-guided parameter sets searched at speed.
func lrSgrSets(speed int) []int {
	switch {
	case speed <= 2:
		return []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	case speed <= 4:
		return []int{0, 2, 4, 6, 8, 10, 12, 14}
	default:
		return []int{0, 4, 8, 10, 12, 14}
	}
}

func sgrClampXqd(w0, w2 int, has0, has1 bool) [2]int8 {
	mn0, mx0 := int(spec.Sgrproj_Xqd_Min[0]), int(spec.Sgrproj_Xqd_Max[0])
	mn1, mx1 := int(spec.Sgrproj_Xqd_Min[1]), int(spec.Sgrproj_Xqd_Max[1])
	if !has0 {
		w0 = 0
	}
	w0 = min(max(w0, mn0), mx0)
	var w1 int
	if has1 {
		w1 = min(max(128-w0-w2, mn1), mx1)
	} else {
		w1 = min(max(128-w0, mn1), mx1)
	}
	return [2]int8{int8(w0), int8(w1)}
}

func (fe *frameEnc[P]) lrSearchSgr(ws *lrSearchWork[P], g *lrUnitGeom, st *lrStats) {
	ss := g.w + 2*lr.Pad
	total := 0
	for _, sg := range g.segs {
		total += g.w * (sg.y1 - sg.y0)
	}
	if cap(ws.f0) < total {
		ws.f0 = make([]int32, total)
		ws.f1 = make([]int32, total)
	}
	f0, f1 := ws.f0[:total], ws.f1[:total]
	src, sst := fe.lr.frame[g.p].src, fe.lr.frame[g.p].srcStride
	pmax := int32(1)<<uint(fe.bitDepth) - 1
	mid := [2]int{int(spec.Sgrproj_Xqd_Mid[0]), int(spec.Sgrproj_Xqd_Mid[1])}
	bestJ := int64(-1)
	for _, set := range lrSgrSets(fe.sp.cdefSpeed) {
		var has0, has1 bool
		o := 0
		for i, sg := range g.segs {
			h := sg.y1 - sg.y0
			has0, has1 = lr.SelfGuidedFilters(f0[o:o+g.w*h], f1[o:o+g.w*h], ws.src[ws.off[i]:], ss, g.w, h, set, fe.bitDepth, &ws.s)
			o += g.w * h
		}
		// least squares: (Y<<4 - u<<4) ~ a*(f0-u<<4) + b*(f1-u<<4)
		var h00, h01, h11, c0, c1 int64
		o = 0
		for i, sg := range g.segs {
			x := ws.src[ws.off[i]+lr.Pad*ss+lr.Pad:]
			for r := range sg.y1 - sg.y0 {
				sr := src[(sg.y0+r)*sst+g.x0:]
				for c := range g.w {
					uu := int64(x[r*ss+c]) << spec.SGRPROJ_RST_BITS
					t := int64(sr[c])<<spec.SGRPROJ_RST_BITS - uu
					var a, b int64
					if has0 {
						a = int64(f0[o]) - uu
					}
					if has1 {
						b = int64(f1[o]) - uu
					}
					h00 += a * a
					h01 += a * b
					h11 += b * b
					c0 += a * t
					c1 += b * t
					o++
				}
			}
		}
		var wa, wb float64
		switch {
		case has0 && has1:
			det := float64(h00)*float64(h11) - float64(h01)*float64(h01)
			if det > 0 {
				wa = (float64(c0)*float64(h11) - float64(c1)*float64(h01)) / det
				wb = (float64(c1)*float64(h00) - float64(c0)*float64(h01)) / det
			}
		case has0:
			if h00 > 0 {
				wa = float64(c0) / float64(h00)
			}
		case has1:
			if h11 > 0 {
				wb = float64(c1) / float64(h11)
			}
		}
		xqd := sgrClampXqd(int(math.Round(wa*128)), int(math.Round(wb*128)), has0, has1)
		w0, w1 := int32(xqd[0]), int32(xqd[1])
		w2 := int32(1<<spec.SGRPROJ_PRJ_BITS) - w0 - w1
		const sh = spec.SGRPROJ_RST_BITS + spec.SGRPROJ_PRJ_BITS
		var e int64
		o = 0
		for i, sg := range g.segs {
			x := ws.src[ws.off[i]+lr.Pad*ss+lr.Pad:]
			for r := range sg.y1 - sg.y0 {
				sr := src[(sg.y0+r)*sst+g.x0:]
				for c := range g.w {
					uu := int32(x[r*ss+c]) << spec.SGRPROJ_RST_BITS
					v := w1 * uu
					if has0 {
						v += w0 * f0[o]
					} else {
						v += w0 * uu
					}
					if has1 {
						v += w2 * f1[o]
					} else {
						v += w2 * uu
					}
					out := min(max((v+(1<<(sh-1)))>>sh, 0), pmax)
					d := int64(out) - int64(sr[c])
					e += d * d
					o++
				}
			}
		}
		j := e<<13 + fe.lambda*int64(sgrCoefBits(&mid, set, xqd))
		if bestJ < 0 || j < bestJ {
			bestJ = j
			st.sseSgr, st.sgrSet, st.xqd = e, set, xqd
		}
	}
}
