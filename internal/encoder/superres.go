package encoder

import (
	"sync"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/spec"
)

// superresState holds the cores that encode downscaled frames.
type superresState struct {
	mu    sync.Mutex
	cores map[int]frameCore
}

// superresDownW returns FrameWidth for the upscaled width w and denom.
func superresDownW(w, denom int) int {
	d := (w*spec.SUPERRES_NUM + denom/2) / denom
	return max(d, min(16, w))
}

// planSuperres chooses superres for intra frames.
func (e *Encoder) planSuperres(fp *frameParams) {
	c := &e.cfg.ToolConfig
	if c.SuperresMode == 0 || !fp.frameIsIntra || fp.codedLossless {
		return
	}
	denom := 0
	switch c.SuperresMode {
	case 1:
		denom = c.SuperresDenom
	case 2:
		if q := fp.baseQIdx; q > c.SuperresQThresh {
			denom = 9 + 7*(q-c.SuperresQThresh)/(256-c.SuperresQThresh)
		}
	}
	if denom <= spec.SUPERRES_NUM {
		return
	}
	dw := superresDownW(e.cfg.Width, denom)
	if dw == e.cfg.Width {
		return
	}
	fp.superresDenom = denom
	fp.allowIntrabc = false
	fp.miCols = 2 * ((dw + 7) >> 3)
}

// encodeJob encodes a planned frame, routing superres frames to a core of
// the downscaled size.
func (e *Encoder) encodeJob(core frameCore, j *frameJob) ([]byte, error) {
	fp := j.fp
	if fp.superresDenom == 0 {
		return core.encode(j.pic, fp)
	}
	st := &e.ext.sr
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.cores == nil {
		st.cores = map[int]frameCore{}
	}
	dw := superresDownW(e.cfg.Width, fp.superresDenom)
	sc := st.cores[fp.superresDenom]
	if sc == nil {
		saved := e.cfg.Width
		e.cfg.Width = dw
		sc = e.newCoreSameType()
		e.cfg.Width = saved
		sc.setThreads(e.cfg.Threads)
		st.cores[fp.superresDenom] = sc
	}
	pic := downscalePicture(j.pic, e.cfg.Width, dw, e.cfg.Height, e.seq.subX, e.seq.subY, e.seq.numPlanes, e.cfg.BitDepth == 8)
	fp.fullPic = j.pic
	out, err := sc.encode(pic, fp)
	if err == nil && j.show && e.cfg.KeepRecon {
		for p := 0; p < e.seq.numPlanes; p++ {
			j.recon[p] = e.core.refReconPlane(fp.outRef, p)
		}
	}
	return out, err
}

// downscalePicture resamples pic horizontally from width w to dw with an
// area filter.
func downscalePicture(pic *Picture, w, dw, h, subX, subY, planes int, is8 bool) *Picture {
	out := &Picture{}
	for p := 0; p < planes; p++ {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = subX, subY
		}
		ow, ph := (w+sx)>>uint(sx), (h+sy)>>uint(sy)
		nw := (dw + sx) >> uint(sx)
		st := pic.Stride[p]
		out.Stride[p] = nw
		if is8 {
			out.Pix8[p] = make([]uint8, nw*ph)
		} else {
			out.Pix16[p] = make([]uint16, nw*ph)
		}
		for y := 0; y < ph; y++ {
			for x := 0; x < nw; x++ {
				s0, s1 := x*ow, (x+1)*ow
				var sum int64
				for k := s0 / nw; k*nw < s1 && k < ow; k++ {
					lo, hi := max(k*nw, s0), min((k+1)*nw, s1)
					var v int64
					if is8 {
						v = int64(pic.Pix8[p][y*st+k])
					} else {
						v = int64(pic.Pix16[p][y*st+k])
					}
					sum += v * int64(hi-lo)
				}
				r := (sum + int64(ow)/2) / int64(ow)
				if is8 {
					out.Pix8[p][y*nw+x] = uint8(r)
				} else {
					out.Pix16[p][y*nw+x] = uint16(r)
				}
			}
		}
	}
	return out
}

// makeRefUpscaled stores the superres upscaling (spec 7.16) of the
// current reconstruction as a full-size reference.
func (fe *frameEnc[P]) makeRefUpscaled(dst *refPic[P]) {
	fullW := fe.seq.width
	miColsFull := 2 * ((fullW + 7) >> 3)
	aw := alignUp(miColsFull*4, 128)
	ah := alignUp(fe.miRows*4, 128)
	var sc lr.Scratch
	var upW0, visH0 int
	for p := 0; p < fe.numPlanes; p++ {
		sx, sy := fe.planeSub(p)
		pw, ph := aw>>uint(sx), ah>>uint(sy)
		if dst.planes[p].w != pw || dst.planes[p].h != ph {
			dst.planes[p] = newPlane[P](pw, ph)
		}
		d := &dst.planes[p]
		src := &fe.rec[p]
		downW := fe.visW[p]
		upW := (fullW + sx) >> uint(sx)
		visH := fe.visH[p]
		if p == 0 {
			upW0, visH0 = upW, visH
		}
		stepX, initX := lr.UpscaleParams(downW, upW)
		maxX := (fe.miCols>>uint(sx))*spec.MI_SIZE - 1
		for y := 0; y < ph; y++ {
			row := d.pix[y*d.stride : y*d.stride+d.w]
			if y >= visH {
				copy(row, d.pix[(visH-1)*d.stride:(visH-1)*d.stride+d.w])
				continue
			}
			if lrs := fe.lr; lrs != nil && lrs.active && lrs.superres {
				copy(row[:upW], lrs.out[p][y*upW:(y+1)*upW])
			} else {
				lr.UpscaleRow(row[:upW], src.pix[y*src.stride:y*src.stride+maxX+1], maxX, stepX, initX, fe.bitDepth, &sc)
			}
			for x := upW; x < len(row); x++ {
				row[x] = row[upW-1]
			}
		}
	}
	w, h := upW0, visH0
	pw, ph := w+2*meBorder, h+2*meBorder
	if dst.padY.w != pw || dst.padY.h != ph {
		dst.padY = newPlane[P](pw, ph)
	}
	s := &dst.planes[0]
	for y := 0; y < ph; y++ {
		sy := min(max(y-meBorder, 0), h-1)
		row := dst.padY.pix[y*pw : (y+1)*pw]
		srow := s.pix[sy*s.stride : sy*s.stride+w]
		for x := 0; x < meBorder; x++ {
			row[x] = srow[0]
			row[meBorder+w+x] = srow[w-1]
		}
		copy(row[meBorder:meBorder+w], srow)
	}
}
