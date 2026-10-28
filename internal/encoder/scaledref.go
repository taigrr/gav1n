package encoder

import (
	"github.com/taigrr/gav1n/internal/dsp/mc"
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// mePad returns the motion search plane of rp for the current frame size.
func (fe *frameEnc[P]) mePad(rp *refPic[P]) *planeBuf[P] {
	w, h := fe.visW[0], fe.visH[0]
	if rp.upW == w && rp.h == h {
		return &rp.padY
	}
	rp.spMu.Lock()
	defer rp.spMu.Unlock()
	for _, sp := range rp.scaled {
		if sp.w == w && sp.h == h {
			return &sp.pad
		}
	}
	pw, ph := w+2*meBorder, h+2*meBorder
	sp := &scaledRefPad[P]{w: w, h: h, pad: newPlane[P](pw, ph)}
	tmp := make([]P, w*h+64)
	pb := &rp.planes[0]
	rnd := mc.RoundingVars(fe.bitDepth, false)
	lastX, lastY := rp.upW-1, rp.h-1
	const bs = 64
	for by := 0; by < h; by += bs {
		for bx := 0; bx < w; bx += bs {
			bw, bh := min(bs, w-bx), min(bs, h-by)
			sx, sy, stX, stY := mc.ScaleMV(bx, by, 0, 0, 0, 0, w, h, rp.upW, rp.h)
			mc.PredictSingle(tmp[by*w+bx:], w, pb.pix, pb.stride, lastX, lastY, sx, sy, stX, stY, bw, bh,
				spec.EIGHTTAP, spec.EIGHTTAP, fe.bitDepth, rnd)
		}
	}
	for y := 0; y < ph; y++ {
		srow := tmp[min(max(y-meBorder, 0), h-1)*w:][:w]
		row := sp.pad.pix[y*pw : (y+1)*pw]
		for x := 0; x < meBorder; x++ {
			row[x] = srow[0]
			row[meBorder+w+x] = srow[w-1]
		}
		copy(row[meBorder:meBorder+w], srow)
	}
	rp.scaled = append(rp.scaled, sp)
	return &sp.pad
}

// scaledRefPad is a reference luma plane resampled to another frame size
// and padded like refPic.padY, so that full-pel motion search against a
// scaled reference works in the current frame's coordinates. It is only a
// search aid: predictions always use the exact scaled MC of 7.11.3.
type scaledRefPad[P pixel.Pixel] struct {
	w, h int
	pad  planeBuf[P]
}
