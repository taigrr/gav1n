package encoder

import (
	"sync"
	"sync/atomic"

	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/spec"
)

// superresInterFrames counts inter frames coded with superres (tests).
var superresInterFrames atomic.Int64

// superresState holds idle cores that encode frames of other sizes than
// the sequence, by coded (FrameWidth, FrameHeight). A job takes a core for
// its whole run (it may block on references there), so a busy size gets a
// new core rather than waiting for the lock holder (deadlock).
type superresState struct {
	mu    sync.Mutex
	cores map[[2]int][]frameCore
}

func (e *Encoder) sizedCore(w, h int) frameCore {
	st := &e.ext.sr
	st.mu.Lock()
	defer st.mu.Unlock()
	key := [2]int{w, h}
	if n := len(st.cores[key]); n > 0 {
		c := st.cores[key][n-1]
		st.cores[key] = st.cores[key][:n-1]
		return c
	}
	cfg := e.cfg
	cfg.Width, cfg.Height = w, h
	c := e.newCoreFor(&cfg)
	c.setThreads(e.cfg.Threads)
	return c
}

func (e *Encoder) putSizedCore(w, h int, c frameCore) {
	st := &e.ext.sr
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.cores == nil {
		st.cores = map[[2]int][]frameCore{}
	}
	key := [2]int{w, h}
	st.cores[key] = append(st.cores[key], c)
}

// superresDownW returns FrameWidth for the upscaled width w and denom.
func superresDownW(w, denom int) int {
	return (w*spec.SUPERRES_NUM + denom/2) / denom
}

// planSuperres chooses superres for the frame.
func (e *Encoder) planSuperres(fp *frameParams) {
	c := &e.cfg.ToolConfig
	if c.SuperresMode == 0 || fp.codedLossless || fp.frameType == spec.SWITCH_FRAME {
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
	upW := fp.codedUpW(&e.seq)
	// references are at most sequence size: keep 2 * FrameWidth >= every
	// RefUpscaledWidth (spec 7.20 / 7.11.3.3)
	// (and keep FrameWidth >= 16 like libaom)
	for denom > spec.SUPERRES_NUM && (2*superresDownW(upW, denom) < e.cfg.Width || superresDownW(upW, denom) < min(16, upW)) {
		denom--
	}
	if denom <= spec.SUPERRES_NUM {
		return
	}
	dw := superresDownW(upW, denom)
	if dw == upW {
		return
	}
	fp.superresDenom = denom
	fp.allowIntrabc = false
	fp.miCols = 2 * ((dw + 7) >> 3)
}

// encodeJob encodes a planned frame. Frames coded at another size than
// the sequence (resize, superres) run on a core of that size, built from a
// copy of the configuration (e.cfg is never mutated: planning runs
// concurrently with the job pipeline).
func (e *Encoder) encodeJob(core frameCore, j *frameJob) ([]byte, error) {
	fp := j.fp
	upW, fh := fp.codedUpW(&e.seq), fp.codedH(&e.seq)
	if fp.superresDenom == 0 && upW == e.cfg.Width && fh == e.cfg.Height {
		return core.encode(j.pic, fp)
	}
	fw := upW
	if fp.superresDenom != 0 {
		fw = superresDownW(upW, fp.superresDenom)
	}
	sc := e.sizedCore(fw, fh)
	defer e.putSizedCore(fw, fh, sc)
	is8 := e.cfg.BitDepth == 8
	pic := j.pic
	if upW != e.cfg.Width || fh != e.cfg.Height {
		pic = resamplePicture(pic, e.cfg.Width, e.cfg.Height, upW, fh, e.seq.subX, e.seq.subY, e.seq.numPlanes, is8)
	}
	fp.fullPic = nil
	if fp.superresDenom != 0 {
		fp.fullPic = pic
		pic = downscalePicture(pic, upW, fw, fh, e.seq.subX, e.seq.subY, e.seq.numPlanes, is8)
	}
	out, err := sc.encode(pic, fp)
	if fp.superresDenom != 0 && !fp.frameIsIntra {
		superresInterFrames.Add(1)
	}
	if err == nil && j.show && e.cfg.KeepRecon {
		for p := 0; p < e.seq.numPlanes; p++ {
			if fp.outRef != nil {
				j.recon[p] = e.core.refReconPlane(fp.outRef, p)
			} else if fp.superresDenom == 0 {
				j.recon[p], _, _ = sc.reconPlane(p)
			}
		}
	}
	return out, err
}

// resamplePicture downscales pic from w x h to dw x dh (dw <= w, dh <= h)
// with a separable area filter.
func resamplePicture(pic *Picture, w, h, dw, dh, subX, subY, planes int, is8 bool) *Picture {
	if dw != w {
		pic = downscalePicture(pic, w, dw, h, subX, subY, planes, is8)
	}
	if dh == h {
		return pic
	}
	out := &Picture{}
	for p := 0; p < planes; p++ {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = subX, subY
		}
		pw := (dw + sx) >> uint(sx)
		oh, nh := (h+sy)>>uint(sy), (dh+sy)>>uint(sy)
		st := pic.Stride[p]
		out.Stride[p] = pw
		if is8 {
			out.Pix8[p] = make([]uint8, pw*nh)
		} else {
			out.Pix16[p] = make([]uint16, pw*nh)
		}
		for y := 0; y < nh; y++ {
			s0, s1 := y*oh, (y+1)*oh
			for x := 0; x < pw; x++ {
				var sum int64
				for k := s0 / nh; k*nh < s1 && k < oh; k++ {
					lo, hi := max(k*nh, s0), min((k+1)*nh, s1)
					var v int64
					if is8 {
						v = int64(pic.Pix8[p][k*st+x])
					} else {
						v = int64(pic.Pix16[p][k*st+x])
					}
					sum += v * int64(hi-lo)
				}
				r := (sum + int64(oh)/2) / int64(oh)
				if is8 {
					out.Pix8[p][y*pw+x] = uint8(r)
				} else {
					out.Pix16[p][y*pw+x] = uint16(r)
				}
			}
		}
	}
	return out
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
	fullW := fe.upW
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

// codedUpW is the frame's UpscaledWidth.
func (f *frameParams) codedUpW(s *seqParams) int {
	if f.upW > 0 {
		return f.upW
	}
	return s.width
}

// codedH is the frame's FrameHeight.
func (f *frameParams) codedH(s *seqParams) int {
	if f.frameH > 0 {
		return f.frameH
	}
	return s.height
}
