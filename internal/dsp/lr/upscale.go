package lr

import (
	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// UpscaleParams returns stepX and initialSubpelX (spec 7.16) for a plane
// with downscaled width downW and upscaled width upW (both already rounded
// for subsampling).
func UpscaleParams(downW, upW int) (stepX, initialSubpelX int) {
	const bits = spec.SUPERRES_SCALE_BITS
	stepX = ((downW << bits) + upW/2) / upW
	err := upW*stepX - (downW << bits)
	initialSubpelX = (-((upW-downW)<<(bits-1))+upW/2)/upW +
		(1 << (spec.SUPERRES_EXTRA_BITS - 1)) - err/2
	initialSubpelX &= spec.SUPERRES_SCALE_MASK
	return
}

// upscaleFilters is Upscale_Filter widened to int32.
var upscaleFilters = func() (t [64][8]int32) {
	for i := range t {
		for k := range 8 {
			t[i][k] = int32(spec.Upscale_Filter[i][k])
		}
	}
	return
}()

// UpscaleRow writes len(dst) horizontally upscaled samples from src. Source
// positions are clamped to [0, maxX]; src must have at least maxX+1 samples.
// s provides scratch memory and may be nil (slower path). Rows are
// independent; concurrent calls need separate Scratch values.
func UpscaleRow[P pixel.Pixel](dst, src []P, maxX, stepX, initialSubpelX, bitDepth int, s *Scratch) {
	const (
		bits  = spec.SUPERRES_SCALE_BITS
		extra = spec.SUPERRES_EXTRA_BITS
		off   = spec.SUPERRES_FILTER_OFFSET
	)
	src = src[:maxX+1]
	pmax := int32(1)<<uint(bitDepth) - 1
	pos0 := -(1 << bits) + initialSubpelX
	// Interior outputs [xa, xb) read src[px-3 .. px+4] without clamping.
	xa, xb := len(dst), len(dst)
	for x := range dst {
		if (pos0+x*stepX)>>bits-off >= 0 {
			xa = x
			break
		}
	}
	for xb > xa && (pos0+(xb-1)*stepX)>>bits-off+8 > len(src) {
		xb--
	}
	edge := func(x int) {
		pos := pos0 + x*stepX
		px := pos >> bits
		f := &upscaleFilters[(pos&spec.SUPERRES_SCALE_MASK)>>extra]
		var sum int32
		for k := range 8 {
			sum += int32(src[min(max(px+k-off, 0), maxX)]) * f[k]
		}
		dst[x] = P(min(max((sum+64)>>spec.FILTER_BITS, 0), pmax))
	}
	for x := 0; x < xa; x++ {
		edge(x)
	}
	if s != nil && useSIMD && xb > xa {
		s.row = grow(s.row, len(src))
		s.inter = grow(s.inter, len(dst))
		row := s.row
		for i, v := range src {
			row[i] = int32(v)
		}
		upscaleInterior(s.inter[xa:xb], row, pos0+xa*stepX, stepX, pmax)
		storeRow(dst[xa:xb], s.inter[xa:xb])
	} else {
		for x := xa; x < xb; x++ {
			pos := pos0 + x*stepX
			sx := pos>>bits - off
			f := &upscaleFilters[(pos&spec.SUPERRES_SCALE_MASK)>>extra]
			w := src[sx : sx+8 : sx+8]
			sum := int32(w[0])*f[0] + int32(w[1])*f[1] + int32(w[2])*f[2] + int32(w[3])*f[3] +
				int32(w[4])*f[4] + int32(w[5])*f[5] + int32(w[6])*f[6] + int32(w[7])*f[7]
			dst[x] = P(min(max((sum+64)>>spec.FILTER_BITS, 0), pmax))
		}
	}
	for x := max(xb, xa); x < len(dst); x++ {
		edge(x)
	}
}

// upscaleInteriorScalar filters outputs whose 8 taps are all inside row.
func upscaleInteriorScalar(out, row []int32, pos, stepX int, pmax int32) {
	for x := range out {
		sx := pos>>spec.SUPERRES_SCALE_BITS - spec.SUPERRES_FILTER_OFFSET
		f := &upscaleFilters[(pos&spec.SUPERRES_SCALE_MASK)>>spec.SUPERRES_EXTRA_BITS]
		w := row[sx : sx+8 : sx+8]
		sum := w[0]*f[0] + w[1]*f[1] + w[2]*f[2] + w[3]*f[3] + w[4]*f[4] + w[5]*f[5] + w[6]*f[6] + w[7]*f[7]
		out[x] = min(max((sum+64)>>spec.FILTER_BITS, 0), pmax)
		pos += stepX
	}
}
