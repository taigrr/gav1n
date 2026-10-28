//go:build goexperiment.simd && (amd64 || arm64)

package mc

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

var subpelF32 = func() (t [len(spec.Subpel_Filters)][16][8]int32) {
	for i := range spec.Subpel_Filters {
		for j := range spec.Subpel_Filters[i] {
			for k, v := range spec.Subpel_Filters[i][j] {
				t[i][j][k] = int32(v)
			}
		}
	}
	return
}()

// predScaledSIMD is predScaled with the horizontal taps as per-column dot
// products reduced 4 columns at a time, and the vertical pass (one filter
// per row) through vFilter.
func predScaledSIMD[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY, x, y, xStep, yStep, w, h, fx, fy int, rnd Rounding) bool {
	if !simdOK || w < 4 || w&3 != 0 {
		return false
	}
	scratch := scratchPool.Get().(*interScratch)
	defer scratchPool.Put(scratch)
	inter := scratch[:]
	var colOff [MaxBlock]int
	var colFilt [MaxBlock]*[8]int32
	interH := (((h-1)*yStep + scaleOne - 1) >> spec.SCALE_SUBPEL_BITS) + 8
	base0 := (x >> spec.SCALE_SUBPEL_BITS) - 3
	for c := range w {
		p := x + xStep*c
		colOff[c] = (p >> spec.SCALE_SUBPEL_BITS) - 3 - base0
		colFilt[c] = &subpelF32[fx][(p>>6)&spec.SUBPEL_MASK]
	}
	span := colOff[w-1] + 8
	var row [2*MaxBlock + 16]int32
	if span > len(row) {
		return false
	}
	y0 := y >> spec.SCALE_SUBPEL_BITS
	b0, s0 := archsimd.BroadcastInt32x4(int32(1)<<rnd.Round0>>1), mkShift(uint64(rnd.Round0))
	for r := range interH {
		srcRow := ref[clampInt(y0+r-3, 0, lastY)*refStride:]
		loadRow(row[:span], srcRow, base0, lastX)
		out := inter[r*w : r*w+w]
		for c := 0; c < w; c += 4 {
			var p [4]wv
			for l := range 4 {
				f, o := colFilt[c+l], colOff[c+l]
				p[l] = wld(row[o:]).Mul(wld(f[0:])).Add(wld(row[o+4:]).Mul(wld(f[4:])))
			}
			v := p[0].ConcatAddPairs(p[1]).ConcatAddPairs(p[2].ConcatAddPairs(p[3]))
			sra(v.Add(b0), s0).StoreArray((*[4]int32)(out[c : c+4]))
		}
	}
	for r := range h {
		p := (y & (scaleOne - 1)) + yStep*r
		f := &spec.Subpel_Filters[fy][(p>>6)&spec.SUBPEL_MASK]
		base := (p >> spec.SCALE_SUBPEL_BITS) * w
		vFilter(dst[r*dstStride:r*dstStride+w], dstStride, inter[base:base+8*w], w, 1, f, rnd.Round1)
	}
	return true
}
