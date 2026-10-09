package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/spec"
)

// srcPlane is an int32 copy of one source plane with stride == w.
type srcPlane struct {
	pix  []int32
	w, h int
}

func (sp *srcPlane) at(x, y int) int32 {
	x = min(max(x, 0), sp.w-1)
	y = min(max(y, 0), sp.h-1)
	return sp.pix[y*sp.w+x]
}

func planeDims(p, w, h, subX, subY int) (int, int) {
	if p == 0 {
		return w, h
	}
	return (w + subX) >> subX, (h + subY) >> subY
}

func loadPlane(pic *Picture, p, pw, ph int) srcPlane {
	sp := srcPlane{pix: make([]int32, pw*ph), w: pw, h: ph}
	st := pic.Stride[p]
	if len(pic.Pix8[p]) > 0 {
		for y := 0; y < ph; y++ {
			row := pic.Pix8[p][y*st:]
			for x := 0; x < pw; x++ {
				sp.pix[y*pw+x] = int32(row[x])
			}
		}
	} else {
		for y := 0; y < ph; y++ {
			row := pic.Pix16[p][y*st:]
			for x := 0; x < pw; x++ {
				sp.pix[y*pw+x] = int32(row[x])
			}
		}
	}
	return sp
}

// estimateNoise follows libaom av1_estimate_noise_from_single_plane:
// Laplacian magnitude averaged over non-edge pixels.
func estimateNoise(sp *srcPlane, bitDepth int) float64 {
	edgeThr := int64(50) << (bitDepth - 8)
	var sum, cnt int64
	for y := 1; y < sp.h-1; y++ {
		for x := 1; x < sp.w-1; x++ {
			i := y*sp.w + x
			a, b, c := int64(sp.pix[i-sp.w-1]), int64(sp.pix[i-sp.w]), int64(sp.pix[i-sp.w+1])
			d, e, f := int64(sp.pix[i-1]), int64(sp.pix[i]), int64(sp.pix[i+1])
			g, hh, k := int64(sp.pix[i+sp.w-1]), int64(sp.pix[i+sp.w]), int64(sp.pix[i+sp.w+1])
			gx := (a - c) + 2*(d-f) + (g - k)
			gy := (a - g) + 2*(b-hh) + (c - k)
			if abs64(gx)+abs64(gy) >= edgeThr {
				continue
			}
			v := (a + c + g + k) - 2*(b+d+f+hh) + 4*e
			sum += abs64(v)
			cnt++
		}
	}
	if cnt < 16 {
		return -1
	}
	return float64(sum) / float64(6*cnt) * math.Sqrt(math.Pi/2) / float64(int(1)<<(bitDepth-8))
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// sample8 returns the bilinear sample at 1/8-pel position (x8, y8).
func (sp *srcPlane) sample8(x8, y8 int) int32 {
	ix, iy := x8>>3, y8>>3
	fx, fy := int32(x8&7), int32(y8&7)
	if fx == 0 && fy == 0 {
		return sp.at(ix, iy)
	}
	a, b := sp.at(ix, iy), sp.at(ix+1, iy)
	c, d := sp.at(ix, iy+1), sp.at(ix+1, iy+1)
	top := a*(8-fx) + b*fx
	bot := c*(8-fx) + d*fx
	return (top*(8-fy) + bot*fy + 32) >> 6
}

func blockSAD(cur, ref *srcPlane, bx, by, bw, bh, mx, my int) int64 {
	var s int64
	for y := 0; y < bh; y++ {
		cy := by + y
		if cy >= cur.h {
			break
		}
		for x := 0; x < bw; x++ {
			cx := bx + x
			if cx >= cur.w {
				break
			}
			d := cur.pix[cy*cur.w+cx] - ref.at(cx+mx, cy+my)
			if d < 0 {
				d = -d
			}
			s += int64(d)
		}
	}
	return s
}

func blockSSE8(cur, ref *srcPlane, bx, by, bw, bh, mx8, my8 int) int64 {
	var s int64
	for y := 0; y < bh; y++ {
		cy := by + y
		if cy >= cur.h {
			break
		}
		for x := 0; x < bw; x++ {
			cx := bx + x
			if cx >= cur.w {
				break
			}
			d := int64(cur.pix[cy*cur.w+cx] - ref.sample8(cx*8+mx8, cy*8+my8))
			s += d * d
		}
	}
	return s
}

// downsample2 halves a plane by 2x2 averaging.
func downsample2(sp *srcPlane) srcPlane {
	w, h := (sp.w+1)>>1, (sp.h+1)>>1
	out := srcPlane{pix: make([]int32, w*h), w: w, h: h}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := sp.at(2*x, 2*y) + sp.at(2*x+1, 2*y) + sp.at(2*x, 2*y+1) + sp.at(2*x+1, 2*y+1)
			out.pix[y*w+x] = (s + 2) >> 2
		}
	}
	return out
}

// motionSearch finds a 1/8-pel MV (in luma units) for block (bx,by,bs) of
// cur in ref. curDS/refDS are 2x-downsampled versions for a coarse pass.
func motionSearch(cur, ref, curDS, refDS *srcPlane, bx, by, bw, bh, rng int) (int, int, int64) {
	bmx, bmy := 0, 0
	best := blockSAD(curDS, refDS, bx/2, by/2, bw/2, bh/2, 0, 0)
	for my := -rng; my <= rng; my++ {
		for mx := -rng; mx <= rng; mx++ {
			s := blockSAD(curDS, refDS, bx/2, by/2, bw/2, bh/2, mx, my)
			if s < best || (s == best && abs(mx)+abs(my) < abs(bmx)+abs(bmy)) {
				best, bmx, bmy = s, mx, my
			}
		}
	}
	cx, cy := bmx*2, bmy*2
	best = blockSAD(cur, ref, bx, by, bw, bh, cx, cy)
	if z := blockSAD(cur, ref, bx, by, bw, bh, 0, 0); z <= best {
		best, cx, cy = z, 0, 0
	}
	fx, fy := cx, cy
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			s := blockSAD(cur, ref, bx, by, bw, bh, cx+dx, cy+dy)
			if s < best {
				best, fx, fy = s, cx+dx, cy+dy
			}
		}
	}
	mx8, my8 := fx*8, fy*8
	bestSSE := blockSSE8(cur, ref, bx, by, bw, bh, mx8, my8)
	for _, step := range []int{4, 2, 1} {
		cmx, cmy := mx8, my8
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if dx == 0 && dy == 0 {
					continue
				}
				s := blockSSE8(cur, ref, bx, by, bw, bh, cmx+dx*step, cmy+dy*step)
				if s < bestSSE {
					bestSSE, mx8, my8 = s, cmx+dx*step, cmy+dy*step
				}
			}
		}
	}
	return mx8, my8, bestSSE
}

const (
	tfBlock        = 32
	tfWeightScale  = 1000
	tfWindowWeight = 5
	tfQDecayThr    = 20.0
	tfStrengthThr  = 4.0
	tfMaxDiff      = 7.0
	tfErrNorm      = 20.0
	tfQIndexCutoff = 128
)

// temporalFilter is a libaom-style ARNR filter: each neighbour frame is
// motion compensated onto frames[center] per 32x32 block, then averaged
// per pixel with weights exp(-err/decay) derived from 5x5 window error,
// block error, MV length, estimated noise, qindex and strength.
func temporalFilter(frames []*Picture, center int, w, h, subX, subY, numPlanes, bitDepth int, strength int, qIndex int) *Picture {
	planes := make([][]srcPlane, len(frames))
	for i, f := range frames {
		planes[i] = make([]srcPlane, numPlanes)
		for p := 0; p < numPlanes; p++ {
			pw, ph := planeDims(p, w, h, subX, subY)
			planes[i][p] = loadPlane(f, p, pw, ph)
		}
	}
	out := &Picture{}
	high := len(frames[center].Pix8[0]) == 0
	for p := 0; p < numPlanes; p++ {
		pw, ph := planeDims(p, w, h, subX, subY)
		out.Stride[p] = pw
		if high {
			out.Pix16[p] = make([]uint16, pw*ph)
		} else {
			out.Pix8[p] = make([]uint8, pw*ph)
		}
	}
	store := func(p int, accum []float64, cnt []float64) {
		maxV := float64(int(1)<<bitDepth - 1)
		for i := range accum {
			v := math.Floor(accum[i]/cnt[i] + 0.5)
			v = min(max(v, 0), maxV)
			if high {
				out.Pix16[p][i] = uint16(v)
			} else {
				out.Pix8[p][i] = uint8(v)
			}
		}
	}
	if strength <= 0 || len(frames) < 2 {
		for p := 0; p < numPlanes; p++ {
			sp := planes[center][p]
			acc := make([]float64, len(sp.pix))
			cnt := make([]float64, len(sp.pix))
			for i, v := range sp.pix {
				acc[i], cnt[i] = float64(v), 1
			}
			store(p, acc, cnt)
		}
		return out
	}

	bdScale := float64(int64(1) << (2 * (bitDepth - 8)))
	noise := estimateNoise(&planes[center][0], bitDepth)
	if noise < 0 {
		noise = 0
	}
	nDecay := 0.5 + math.Log(2*noise+5.0)
	q := float64(int(spec.Ac_Qlookup[0][min(max(qIndex, 0), 255)]) / 4)
	qDecay := min(max(math.Pow(q/tfQDecayThr, 2), 1e-5), 1)
	if q >= tfQIndexCutoff {
		qDecay = 0.5 * math.Pow(q/64, 2)
	}
	sDecay := min(max(math.Pow(float64(strength)/tfStrengthThr, 2), 1e-5), 1)
	decay := nDecay * qDecay * sDecay
	minDim := float64(min(w, h))
	distThr := max(minDim*0.1, 1)

	cur := &planes[center][0]
	curDS := downsample2(cur)
	refDS := make([]srcPlane, len(frames))
	for i := range frames {
		if i != center {
			refDS[i] = downsample2(&planes[i][0])
		}
	}

	accum := make([][]float64, numPlanes)
	count := make([][]float64, numPlanes)
	for p := 0; p < numPlanes; p++ {
		n := len(planes[center][p].pix)
		accum[p] = make([]float64, n)
		count[p] = make([]float64, n)
	}

	maxBw := tfBlock
	var pred [3][]int32
	var diff2 [3][]int64
	for p := 0; p < 3; p++ {
		pred[p] = make([]int32, maxBw*maxBw)
		diff2[p] = make([]int64, maxBw*maxBw)
	}

	for by := 0; by < h; by += tfBlock {
		for bx := 0; bx < w; bx += tfBlock {
			bw, bh := min(tfBlock, w-bx), min(tfBlock, h-by)
			for fi := range frames {
				var mx8, my8 int
				var sse int64
				if fi != center {
					mx8, my8, sse = motionSearch(cur, &planes[fi][0], &curDS, &refDS[fi], bx, by, bw, bh, 8)
				}
				blockErr := float64(sse) / float64(bw*bh) / bdScale
				mvLen := math.Hypot(float64(mx8), float64(my8))
				dFactor := max(mvLen/distThr, 1)
				// Build prediction and squared diffs for each plane.
				var pbx, pby, pbw, pbh [3]int
				for p := 0; p < numPlanes; p++ {
					sx, sy := 0, 0
					if p > 0 {
						sx, sy = subX, subY
					}
					pbx[p], pby[p] = bx>>sx, by>>sy
					pw, ph := planes[center][p].w, planes[center][p].h
					pbw[p] = min((bw+sx)>>sx, pw-pbx[p])
					pbh[p] = min((bh+sy)>>sy, ph-pby[p])
					src := &planes[center][p]
					ref := &planes[fi][p]
					// chroma mv in 1/8 of chroma pel: luma 1/8 >> sub, keep 1/8 precision
					cmx, cmy := mx8>>sx, my8>>sy
					for y := 0; y < pbh[p]; y++ {
						for x := 0; x < pbw[p]; x++ {
							X, Y := pbx[p]+x, pby[p]+y
							var v int32
							if fi == center {
								v = src.pix[Y*src.w+X]
							} else {
								v = ref.sample8(X*8+cmx, Y*8+cmy)
							}
							pred[p][y*maxBw+x] = v
							d := int64(src.pix[Y*src.w+X] - v)
							diff2[p][y*maxBw+x] = d * d
						}
					}
				}
				for p := 0; p < numPlanes; p++ {
					sx, sy := 0, 0
					if p > 0 {
						sx, sy = subX, subY
					}
					pw := planes[center][p].w
					for y := 0; y < pbh[p]; y++ {
						for x := 0; x < pbw[p]; x++ {
							var sum int64
							n := 0
							for dy := -2; dy <= 2; dy++ {
								yy := min(max(y+dy, 0), pbh[p]-1)
								for dx := -2; dx <= 2; dx++ {
									xx := min(max(x+dx, 0), pbw[p]-1)
									sum += diff2[p][yy*maxBw+xx]
									n++
								}
							}
							// cross-plane: luma adds co-located chroma, chroma adds luma.
							if p == 0 {
								for q := 1; q < numPlanes; q++ {
									cy, cx := min(y>>subY, pbh[q]-1), min(x>>subX, pbw[q]-1)
									sum += diff2[q][cy*maxBw+cx]
									n++
								}
							} else {
								for yy := 0; yy <= subY; yy++ {
									for xx := 0; xx <= subX; xx++ {
										ly := min((y<<sy)+yy, pbh[0]-1)
										lx := min((x<<sx)+xx, pbw[0]-1)
										sum += diff2[0][ly*maxBw+lx]
										n++
									}
								}
							}
							winErr := float64(sum) / float64(n) / bdScale
							comb := (tfWindowWeight*winErr + blockErr) / ((tfWindowWeight + 1) * tfErrNorm)
							scaled := min(comb*dFactor/decay, tfMaxDiff)
							wgt := math.Floor(math.Exp(-scaled) * tfWeightScale)
							if fi == center {
								wgt = tfWeightScale
							}
							i := (pby[p]+y)*pw + pbx[p] + x
							accum[p][i] += wgt * float64(pred[p][y*maxBw+x])
							count[p][i] += wgt
						}
					}
				}
			}
		}
	}
	for p := 0; p < numPlanes; p++ {
		store(p, accum[p], count[p])
	}
	return out
}
