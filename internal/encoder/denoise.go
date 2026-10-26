package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/fg"
)

// denoisePlane applies a 5x5 local Wiener (Lee) filter with noise
// variance nv to np and stores the result into pic plane p.
func denoisePlane(np *noisePlane, nv float64, pic *Picture, p, bd int, is8 bool) {
	const r = 2
	w, h := np.w, np.h
	iw := w + 1
	s1 := make([]int64, iw*(h+1))
	s2 := make([]int64, iw*(h+1))
	for y := 0; y < h; y++ {
		var a, b int64
		for x := 0; x < w; x++ {
			v := int64(np.pix[y*w+x])
			a += v
			b += v * v
			s1[(y+1)*iw+x+1] = s1[y*iw+x+1] + a
			s2[(y+1)*iw+x+1] = s2[y*iw+x+1] + b
		}
	}
	maxV := (1 << uint(bd)) - 1
	st := pic.Stride[p]
	for y := 0; y < h; y++ {
		y0, y1 := max(y-r, 0), min(y+r+1, h)
		for x := 0; x < w; x++ {
			x0, x1 := max(x-r, 0), min(x+r+1, w)
			n := float64((y1 - y0) * (x1 - x0))
			sum := s1[y1*iw+x1] - s1[y0*iw+x1] - s1[y1*iw+x0] + s1[y0*iw+x0]
			sq := s2[y1*iw+x1] - s2[y0*iw+x1] - s2[y1*iw+x0] + s2[y0*iw+x0]
			mu := float64(sum) / n
			lv := float64(sq)/n - mu*mu
			v := float64(np.pix[y*w+x])
			out := mu
			if lv > nv {
				out = mu + (lv-nv)/lv*(v-mu)
			}
			o := min(max(int(out+0.5), 0), maxV)
			if is8 {
				pic.Pix8[p][y*st+x] = uint8(o)
			} else {
				pic.Pix16[p][y*st+x] = uint16(o)
			}
		}
	}
}

// preprocess runs noise estimation, grain parameter selection and
// denoising for the input picture at display index d.
func (e *Encoder) preprocess(pic *Picture, d int, pts int64) *Picture {
	c := &e.cfg.ToolConfig
	g := &e.ext.grain
	if g.byDisp == nil {
		g.byDisp = map[int]*fg.Params{}
	}
	if g.table != nil {
		num, den := e.cfg.FPSNum, e.cfg.FPSDen
		if num <= 0 || den <= 0 {
			num, den = 30, 1
		}
		g.byDisp[d] = g.lookup(pts * 10000000 * int64(den) / int64(num))
	}
	level := c.DenoiseLevel
	if level == 0 && c.FilmGrain && g.table == nil {
		level = 25
	}
	if level == 0 && !(c.FilmGrain && g.table == nil) {
		return pic
	}
	is8 := e.cfg.BitDepth == 8
	np := e.seq.numPlanes
	planes := make([]noisePlane, np)
	for p := 0; p < np; p++ {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = e.seq.subX, e.seq.subY
		}
		planes[p] = pictureToNoise(pic, p, (e.cfg.Width+sx)>>uint(sx), (e.cfg.Height+sy)>>uint(sy), is8)
	}
	if c.FilmGrain && g.table == nil {
		g.byDisp[d] = estimateGrain(planes, e.seq.subX, e.seq.subY, e.cfg.BitDepth)
	}
	if level == 0 {
		return pic
	}
	out := copyPicture(pic)
	f := float64(level) / 25
	for p := 0; p < np; p++ {
		var nv float64
		if p == 0 {
			_, nv = findFlatBlocks(&planes[0], e.cfg.BitDepth, grainMaxBlks)
		} else {
			nv = chromaNoiseVar(&planes[0], &planes[p], e.seq.subX, e.seq.subY, e.cfg.BitDepth)
		}
		denoisePlane(&planes[p], nv*f*f, &out, p, e.cfg.BitDepth, is8)
	}
	return &out
}

// chromaNoiseVar estimates the noise variance of a chroma plane from the
// blocks co-located with flat luma blocks.
func chromaNoiseVar(luma, ch *noisePlane, subX, subY, bd int) float64 {
	flat, _ := findFlatBlocks(luma, bd, grainMaxBlks)
	cw, chh := noiseBlk>>uint(subX), noiseBlk>>uint(subY)
	res := make([]float64, cw*chh)
	fit := make([]float64, cw*chh)
	var vs []float64
	for _, fb := range flat {
		x, y := fb.x>>uint(subX), fb.y>>uint(subY)
		if x+cw > ch.w || y+chh > ch.h {
			continue
		}
		vs = append(vs, planeResidual(ch, x, y, cw, chh, res, fit))
	}
	if len(vs) == 0 {
		return 0
	}
	var s float64
	for _, v := range vs {
		s += v
	}
	return s / float64(len(vs))
}
