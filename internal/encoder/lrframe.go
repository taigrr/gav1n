package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/lr"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// lrFrame is the restoration input of one plane: the CDEF output and the
// deblocked frame (both upscaled with superres) and the source they are
// compared against.
type lrFrame[P pixel.Pixel] struct {
	cdef, cur, src    []P
	stride, srcStride int
	w, h              int
}

func picPlane[P pixel.Pixel](pic *Picture, p int) []P {
	var z P
	if _, ok := any(z).(uint8); ok {
		return any(pic.Pix8[p]).([]P)
	}
	return any(pic.Pix16[p]).([]P)
}

// lrSetupFrame fills fe.lr.frame for the current frame.
func (fe *frameEnc[P]) lrSetupFrame() {
	st := fe.lr
	st.superres = fe.fp.superresDenom != 0 && fe.fp.fullPic != nil
	for p := 0; p < fe.numPlanes; p++ {
		f := &st.frame[p]
		if !st.superres {
			*f = lrFrame[P]{cdef: fe.rec[p].pix, cur: st.cur[p], src: fe.src[p].pix,
				stride: fe.rec[p].stride, srcStride: fe.src[p].stride, w: fe.visW[p], h: fe.visH[p]}
			continue
		}
		sx, _ := fe.planeSub(p)
		upW := (fe.seq.width + sx) >> uint(sx)
		h := fe.visH[p]
		f.w, f.h, f.stride = upW, h, upW
		f.src, f.srcStride = picPlane[P](fe.fp.fullPic, p), fe.fp.fullPic.Stride[p]
		st.upCdef[p] = fe.lrUpscale(st.upCdef[p], fe.rec[p].pix, fe.rec[p].stride, p, upW, h)
		st.upCur[p] = fe.lrUpscale(st.upCur[p], st.cur[p], fe.rec[p].stride, p, upW, h)
		f.cdef, f.cur = st.upCdef[p], st.upCur[p]
	}
}

// lrUpscale applies the superres upscaling (spec 7.16) to rows [0, h) of
// plane p of src, returning a upW-stride buffer.
func (fe *frameEnc[P]) lrUpscale(dst, src []P, stride, p, upW, h int) []P {
	if cap(dst) < upW*h {
		dst = make([]P, upW*h)
	}
	dst = dst[:upW*h]
	sx, _ := fe.planeSub(p)
	stepX, initX := lr.UpscaleParams(fe.visW[p], upW)
	maxX := (fe.miCols>>uint(sx))*spec.MI_SIZE - 1
	type ws struct{ s lr.Scratch }
	const band = 32
	lrParallel(fe.threads, (h+band-1)/band, func(w *ws, i int) {
		for y := i * band; y < min(h, (i+1)*band); y++ {
			lr.UpscaleRow(dst[y*upW:(y+1)*upW], src[y*stride:y*stride+maxX+1], maxX, stepX, initX, fe.bitDepth, &w.s)
		}
	})
	return dst
}
