package encoder

import (
	"math"
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/spec"
)

// Padding (in samples) around cached source planes. It covers the largest
// motion search reach plus a full block hanging off the right/bottom edge,
// so inner loops can index rows directly without clamping.
const (
	srcPad   = 64
	srcPadDS = 40
)

// padPlane is an edge-replicated uint16 copy of one source plane.
type padPlane struct {
	buf          []uint16
	stride, w, h int
	off          int // index of sample (0,0)
}

// row returns the slice starting at sample (x, y); x, y may be negative
// down to -pad.
func (p *padPlane) row(x, y int) []uint16 {
	return p.buf[p.off+y*p.stride+x:]
}

var u16Pool sync.Pool

func getU16(n int) []uint16 {
	if v, ok := u16Pool.Get().(*[]uint16); ok && cap(*v) >= n {
		return (*v)[:n]
	}
	return make([]uint16, n)
}

func putU16(b []uint16) {
	if b != nil {
		u16Pool.Put(&b)
	}
}

func newPadPlane(w, h, pad int) padPlane {
	stride := w + 2*pad
	return padPlane{buf: getU16(stride * (h + 2*pad)), stride: stride, w: w, h: h, off: pad*stride + pad}
}

func (p *padPlane) extend() {
	pad := (p.stride - p.w) / 2
	for y := 0; y < p.h; y++ {
		r := p.buf[p.off+y*p.stride-pad : p.off+y*p.stride+p.w+pad]
		l, rv := r[pad], r[pad+p.w-1]
		for i := 0; i < pad; i++ {
			r[i] = l
			r[pad+p.w+i] = rv
		}
	}
	top := p.buf[p.off-pad : p.off-pad+p.stride]
	bot := p.buf[p.off+(p.h-1)*p.stride-pad : p.off+(p.h-1)*p.stride-pad+p.stride]
	for i := 1; i <= pad; i++ {
		copy(p.buf[p.off-pad-i*p.stride:], top)
		copy(p.buf[p.off+(p.h-1+i)*p.stride-pad:], bot)
	}
}

func loadPadPlane(pic *Picture, p, pw, ph int) padPlane {
	pp := newPadPlane(pw, ph, srcPad)
	st := pic.Stride[p]
	for y := 0; y < ph; y++ {
		dst := pp.buf[pp.off+y*pp.stride : pp.off+y*pp.stride+pw]
		if len(pic.Pix8[p]) > 0 {
			src := pic.Pix8[p][y*st : y*st+pw]
			for x, v := range src {
				dst[x] = uint16(v)
			}
		} else {
			copy(dst, pic.Pix16[p][y*st:y*st+pw])
		}
	}
	pp.extend()
	return pp
}

// downsample2 halves a padded plane by 2x2 averaging.
func downsample2(sp *padPlane) padPlane {
	w, h := (sp.w+1)>>1, (sp.h+1)>>1
	out := newPadPlane(w, h, srcPadDS)
	for y := 0; y < h; y++ {
		r0, r1 := sp.row(0, 2*y), sp.row(0, 2*y+1)
		dst := out.buf[out.off+y*out.stride : out.off+y*out.stride+w]
		for x := range dst {
			s := uint32(r0[2*x]) + uint32(r0[2*x+1]) + uint32(r1[2*x]) + uint32(r1[2*x+1])
			dst[x] = uint16((s + 2) >> 2)
		}
	}
	out.extend()
	return out
}

type padPic struct {
	pl     [3]padPlane
	loaded [3]bool
	ds     padPlane
	hasDS  bool
}

// srcCache holds padded/downsampled copies of source pictures so the
// temporal filter and TPL can share them across a GOP. Not safe for
// concurrent use. Call release when done.
type srcCache struct {
	w, h, subX, subY int
	m                map[*Picture]*padPic
	acc, cnt         []uint32
}

func newSrcCache(w, h, subX, subY int) *srcCache {
	return &srcCache{w: w, h: h, subX: subX, subY: subY, m: make(map[*Picture]*padPic)}
}

func (c *srcCache) pic(p *Picture) *padPic {
	pp := c.m[p]
	if pp == nil {
		pp = &padPic{}
		c.m[p] = pp
	}
	return pp
}

func (c *srcCache) plane(p *Picture, pl int) *padPlane {
	pp := c.pic(p)
	if !pp.loaded[pl] {
		pw, ph := planeDims(pl, c.w, c.h, c.subX, c.subY)
		pp.pl[pl] = loadPadPlane(p, pl, pw, ph)
		pp.loaded[pl] = true
	}
	return &pp.pl[pl]
}

func (c *srcCache) lumaDS(p *Picture) *padPlane {
	pp := c.pic(p)
	if !pp.hasDS {
		pp.ds = downsample2(c.plane(p, 0))
		pp.hasDS = true
	}
	return &pp.ds
}

func (c *srcCache) release() {
	for _, pp := range c.m {
		for i := range pp.pl {
			putU16(pp.pl[i].buf)
		}
		putU16(pp.ds.buf)
	}
	c.m = make(map[*Picture]*padPic)
}

func planeDims(p, w, h, subX, subY int) (int, int) {
	if p == 0 {
		return w, h
	}
	return (w + subX) >> subX, (h + subY) >> subY
}

// estimateNoise follows libaom av1_estimate_noise_from_single_plane:
// Laplacian magnitude averaged over non-edge pixels.
func estimateNoise(sp *padPlane, bitDepth int) float64 {
	edgeThr := int64(50) << (bitDepth - 8)
	var sum, cnt int64
	for y := 1; y < sp.h-1; y++ {
		ra, rb, rc := sp.row(0, y-1), sp.row(0, y), sp.row(0, y+1)
		for x := 1; x < sp.w-1; x++ {
			a, b, c := int64(ra[x-1]), int64(ra[x]), int64(ra[x+1])
			d, e, f := int64(rb[x-1]), int64(rb[x]), int64(rb[x+1])
			g, hh, k := int64(rc[x-1]), int64(rc[x]), int64(rc[x+1])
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

// predBilinear writes the bw x bh block of ref at 1/8-pel position
// (x8, y8) into dst (stride bw).
func predBilinear(dst []uint16, ref *padPlane, x8, y8, bw, bh int) {
	ix, iy := x8>>3, y8>>3
	fx, fy := uint32(x8&7), uint32(y8&7)
	for y := 0; y < bh; y++ {
		r0 := ref.row(ix, iy+y)[:bw+1]
		d := dst[y*bw : y*bw+bw]
		switch {
		case fx == 0 && fy == 0:
			copy(d, r0)
		case fy == 0:
			for x := range d {
				d[x] = uint16(((uint32(r0[x])*(8-fx)+uint32(r0[x+1])*fx)*8 + 32) >> 6)
			}
		default:
			r1 := ref.row(ix, iy+y+1)[:bw+1]
			for x := range d {
				top := uint32(r0[x])*(8-fx) + uint32(r0[x+1])*fx
				bot := uint32(r1[x])*(8-fx) + uint32(r1[x+1])*fx
				d[x] = uint16((top*(8-fy) + bot*fy + 32) >> 6)
			}
		}
	}
}

func sadAt(cur, ref *padPlane, bx, by, bw, bh, mx, my int) int64 {
	return encdsp.SAD(cur.row(bx, by), cur.stride, ref.row(bx+mx, by+my), ref.stride, bw, bh)
}

// fullSearch does an exhaustive +-rng full-pel search around (cx, cy),
// preferring smaller |mv| on ties (row-major scan order).
func fullSearch(cur, ref *padPlane, bx, by, bw, bh, cx, cy, rng int) (int, int, int64) {
	src := cur.row(bx, by)
	bmx, bmy := cx, cy
	best := int64(math.MaxInt64)
	for my := cy - rng; my <= cy+rng; my++ {
		for mx := cx - rng; mx <= cx+rng; mx += 4 {
			var refs [4][]uint16
			n := min(4, cx+rng-mx+1)
			for k := 0; k < 4; k++ {
				refs[k] = ref.row(bx+mx+min(k, n-1), by+my)
			}
			s := encdsp.SADx4(src, cur.stride, refs, ref.stride, bw, bh)
			for k := 0; k < n; k++ {
				m := mx + k
				if s[k] < best || (s[k] == best && abs(m)+abs(my) < abs(bmx)+abs(bmy)) {
					best, bmx, bmy = s[k], m, my
				}
			}
		}
	}
	return bmx, bmy, best
}

// motionSearch finds a 1/8-pel MV (luma units) for block (bx,by,bw,bh):
// coarse +-rng on the 2x-downsampled planes, +-2 full-pel refine, then
// subpel refinement with the given step sizes (in 1/8 pel). Returns the
// SSE at the chosen MV.
func motionSearch(cur, ref, curDS, refDS *padPlane, bx, by, bw, bh, rng int, steps []int, scratch []uint16) (int, int, int64) {
	dbw, dbh := max(bw/2, 1), max(bh/2, 1)
	bmx, bmy, _ := fullSearch(curDS, refDS, bx/2, by/2, dbw, dbh, 0, 0, rng)
	cx, cy := bmx*2, bmy*2
	best := sadAt(cur, ref, bx, by, bw, bh, cx, cy)
	if z := sadAt(cur, ref, bx, by, bw, bh, 0, 0); z <= best {
		best, cx, cy = z, 0, 0
	}
	fx, fy := cx, cy
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			s := sadAt(cur, ref, bx, by, bw, bh, cx+dx, cy+dy)
			if s < best {
				best, fx, fy = s, cx+dx, cy+dy
			}
		}
	}
	src := cur.row(bx, by)
	mx8, my8 := fx*8, fy*8
	bestSSE := encdsp.SSE(src, cur.stride, ref.row(bx+fx, by+fy), ref.stride, bw, bh)
	for _, step := range steps {
		cmx, cmy := mx8, my8
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if dx == 0 && dy == 0 {
					continue
				}
				x8, y8 := bx*8+cmx+dx*step, by*8+cmy+dy*step
				predBilinear(scratch, ref, x8, y8, bw, bh)
				s := encdsp.SSE(src, cur.stride, scratch, bw, bw, bh)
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

const tfExpRes = 256

// tfExpLUT[i] = floor(exp(-i/tfExpRes) * tfWeightScale), the fast-speed
// weight approximation (cf. libaom approx_exp).
var tfExpLUT = func() (t [int(tfMaxDiff*tfExpRes) + 1]uint32) {
	for i := range t {
		t[i] = uint32(math.Exp(-float64(i)/tfExpRes) * tfWeightScale)
	}
	return
}()

var (
	tfStepsFull = []int{4, 2, 1}
	tfStepsFast = []int{4, 2}
)

// temporalFilter is a libaom-style ARNR filter: each neighbour frame is
// motion compensated onto frames[center] per 32x32 block, then averaged
// per pixel with weights exp(-err/decay) derived from 5x5 window error,
// block error, MV length, estimated noise, qindex and strength.
// sc may be nil. speed >= 8 uses a smaller search range and 1/4-pel MVs.
func temporalFilter(sc *srcCache, frames []*Picture, center, w, h, subX, subY, numPlanes, bitDepth, strength, qIndex, speed int) *Picture {
	return temporalFilterN(sc, frames, center, w, h, subX, subY, numPlanes, bitDepth, strength, qIndex, speed, 1)
}

// temporalFilterN is temporalFilter on up to workers goroutines.
func temporalFilterN(sc *srcCache, frames []*Picture, center, w, h, subX, subY, numPlanes, bitDepth, strength, qIndex, speed, workers int) *Picture {
	if sc == nil {
		sc = newSrcCache(w, h, subX, subY)
		defer sc.release()
	}
	high := len(frames[center].Pix8[0]) == 0
	out := &Picture{}
	for p := 0; p < numPlanes; p++ {
		pw, ph := planeDims(p, w, h, subX, subY)
		out.Stride[p] = pw
		if high {
			out.Pix16[p] = make([]uint16, pw*ph)
		} else {
			out.Pix8[p] = make([]uint8, pw*ph)
		}
	}
	if strength <= 0 || len(frames) < 2 {
		for p := 0; p < numPlanes; p++ {
			pw, ph := planeDims(p, w, h, subX, subY)
			st := frames[center].Stride[p]
			for y := 0; y < ph; y++ {
				if high {
					copy(out.Pix16[p][y*pw:(y+1)*pw], frames[center].Pix16[p][y*st:])
				} else {
					copy(out.Pix8[p][y*pw:(y+1)*pw], frames[center].Pix8[p][y*st:])
				}
			}
		}
		return out
	}
	rng, steps, approx := 8, tfStepsFull, false
	if speed >= 8 {
		rng, steps, approx = 4, tfStepsFast, true
	}

	cur := make([]*padPlane, numPlanes)
	var offs [4]int
	for p := 0; p < numPlanes; p++ {
		cur[p] = sc.plane(frames[center], p)
		offs[p+1] = offs[p] + cur[p].w*cur[p].h
	}
	total := offs[numPlanes]
	if cap(sc.acc) < total {
		sc.acc, sc.cnt = make([]uint32, total), make([]uint32, total)
	}
	accAll, cntAll := sc.acc[:total], sc.cnt[:total]
	for p := 0; p < numPlanes; p++ {
		pw := cur[p].w
		for y := 0; y < cur[p].h; y++ {
			r := cur[p].row(0, y)[:pw]
			a := accAll[offs[p]+y*pw : offs[p]+(y+1)*pw]
			c := cntAll[offs[p]+y*pw : offs[p]+(y+1)*pw]
			for x, v := range r {
				a[x] = tfWeightScale * uint32(v)
				c[x] = tfWeightScale
			}
		}
	}

	bdShift := uint(2 * (bitDepth - 8))
	bdScale := float64(int64(1) << bdShift)
	noise := max(estimateNoise(cur[0], bitDepth), 0)
	nDecay := 0.5 + math.Log(2*noise+5.0)
	q := float64(int(spec.Ac_Qlookup[0][min(max(qIndex, 0), 255)]) / 4)
	qDecay := min(max(math.Pow(q/tfQDecayThr, 2), 1e-5), 1)
	if q >= tfQIndexCutoff {
		qDecay = 0.5 * math.Pow(q/64, 2)
	}
	sDecay := min(max(math.Pow(float64(strength)/tfStrengthThr, 2), 1e-5), 1)
	invDecay := 1 / (nDecay * qDecay * sDecay)
	distThr := max(float64(min(w, h))*0.1, 1)
	invNorm := 1 / ((tfWindowWeight + 1) * tfErrNorm)

	curDS := sc.lumaDS(frames[center])

	const bsz = tfBlock
	const wb = bsz + 4
	refs := make([][3]*padPlane, len(frames))
	refsDS := make([]*padPlane, len(frames))
	for fi := range frames {
		if fi == center {
			continue
		}
		for p := 0; p < numPlanes; p++ {
			refs[fi][p] = sc.plane(frames[fi], p)
		}
		refsDS[fi] = sc.lumaDS(frames[fi])
	}
	// Block rows own disjoint accumulator rows and the accumulation is
	// integer, so rows run in parallel with results identical to serial.
	parFor((h+bsz-1)/bsz, workers, func(bri int) {
		var scratch [bsz * bsz]uint16
		var pred [3][bsz * bsz]uint16
		var diff2 [3][wb * wb]uint32
		var hsum [wb * bsz]uint32
		by := bri * bsz
		for fi := range frames {
			if fi == center {
				continue
			}
			ref, refDS := refs[fi], refsDS[fi]
			for bx := 0; bx < w; bx += bsz {
				bw, bh := min(bsz, w-bx), min(bsz, h-by)
				mx8, my8, sse := motionSearch(cur[0], ref[0], curDS, refDS, bx, by, bw, bh, rng, steps, scratch[:])
				blockErr := float64(sse) / float64(bw*bh) / bdScale
				dFactor := max(math.Hypot(float64(mx8), float64(my8))/distThr, 1)
				scale := dFactor * invDecay
				var pbx, pby, pbw, pbh [3]int
				for p := 0; p < numPlanes; p++ {
					sx, sy := 0, 0
					if p > 0 {
						sx, sy = subX, subY
					}
					pbx[p], pby[p] = bx>>sx, by>>sy
					pbw[p] = min((bw+sx)>>sx, cur[p].w-pbx[p])
					pbh[p] = min((bh+sy)>>sy, cur[p].h-pby[p])
					bw2, bh2 := pbw[p], pbh[p]
					predBilinear(pred[p][:], ref[p], pbx[p]*8+(mx8>>sx), pby[p]*8+(my8>>sy), bw2, bh2)
					// squared diffs with a 2-sample replicated border
					d2 := &diff2[p]
					for y := 0; y < bh2; y++ {
						s := cur[p].row(pbx[p], pby[p]+y)[:bw2]
						pr := pred[p][y*bw2 : y*bw2+bw2]
						dr := d2[(y+2)*wb+2 : (y+2)*wb+2+bw2]
						for x := range dr {
							d := int32(s[x]) - int32(pr[x])
							dr[x] = uint32(d * d)
						}
						dr = d2[(y+2)*wb : (y+2)*wb+bw2+4]
						dr[0], dr[1] = dr[2], dr[2]
						dr[bw2+2], dr[bw2+3] = dr[bw2+1], dr[bw2+1]
					}
					first := 2 * wb
					copy(d2[0:bw2+4], d2[first:first+bw2+4])
					copy(d2[wb:wb+bw2+4], d2[first:first+bw2+4])
					last := (bh2 + 1) * wb
					copy(d2[(bh2+2)*wb:(bh2+2)*wb+bw2+4], d2[last:last+bw2+4])
					copy(d2[(bh2+3)*wb:(bh2+3)*wb+bw2+4], d2[last:last+bw2+4])
				}
				for p := 0; p < numPlanes; p++ {
					sx, sy := 0, 0
					if p > 0 {
						sx, sy = subX, subY
					}
					bw2, bh2 := pbw[p], pbh[p]
					d2 := &diff2[p]
					for y := 0; y < bh2+4; y++ {
						r := d2[y*wb : y*wb+bw2+4]
						hr := hsum[y*bsz : y*bsz+bw2]
						s := r[0] + r[1] + r[2] + r[3]
						for x := range hr {
							s += r[x+4]
							hr[x] = s
							s -= r[x]
						}
					}
					nref := 25
					if p == 0 {
						nref += numPlanes - 1
					} else {
						nref += (1 + subX) * (1 + subY)
					}
					invN := 1 / float64(nref)
					pw := cur[p].w
					base := offs[p] + pby[p]*pw + pbx[p]
					for y := 0; y < bh2; y++ {
						a := accAll[base+y*pw : base+y*pw+bw2]
						c := cntAll[base+y*pw : base+y*pw+bw2]
						pr := pred[p][y*bw2 : y*bw2+bw2]
						h0 := hsum[y*bsz : y*bsz+bw2]
						h1 := hsum[(y+1)*bsz : (y+1)*bsz+bw2]
						h2 := hsum[(y+2)*bsz : (y+2)*bsz+bw2]
						h3 := hsum[(y+3)*bsz : (y+3)*bsz+bw2]
						h4 := hsum[(y+4)*bsz : (y+4)*bsz+bw2]
						for x := range a {
							sum := h0[x] + h1[x] + h2[x] + h3[x] + h4[x]
							if p == 0 {
								for q := 1; q < numPlanes; q++ {
									cy, cx := min(y>>subY, pbh[q]-1), min(x>>subX, pbw[q]-1)
									sum += diff2[q][(cy+2)*wb+cx+2]
								}
							} else {
								for yy := 0; yy <= subY; yy++ {
									ly := min((y<<sy)+yy, pbh[0]-1)
									for xx := 0; xx <= subX; xx++ {
										lx := min((x<<sx)+xx, pbw[0]-1)
										sum += diff2[0][(ly+2)*wb+lx+2]
									}
								}
							}
							winErr := float64(sum) * invN / bdScale
							comb := (tfWindowWeight*winErr + blockErr) * invNorm
							scaled := min(comb*scale, tfMaxDiff)
							var wgt uint32
							if approx {
								wgt = tfExpLUT[int(scaled*tfExpRes+0.5)]
							} else {
								wgt = uint32(math.Exp(-scaled) * tfWeightScale)
							}
							a[x] += wgt * uint32(pr[x])
							c[x] += wgt
						}
					}
				}
			}
		}
	})
	maxV := uint32(1)<<bitDepth - 1
	for p := 0; p < numPlanes; p++ {
		a := accAll[offs[p]:offs[p+1]]
		c := cntAll[offs[p]:offs[p+1]]
		if high {
			o := out.Pix16[p]
			for i := range o {
				o[i] = uint16(min((a[i]+c[i]/2)/c[i], maxV))
			}
		} else {
			o := out.Pix8[p]
			for i := range o {
				o[i] = uint8(min((a[i]+c[i]/2)/c[i], maxV))
			}
		}
	}
	return out
}
