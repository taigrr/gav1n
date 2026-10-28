//go:build goexperiment.simd && (amd64 || arm64)

package mc

import (
	"simd/archsimd"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

type wv = archsimd.Int32x4

var warpF32 = func() (t [len(spec.Warped_Filters)][8]int32) {
	for i, f := range spec.Warped_Filters {
		for k, v := range f {
			t[i][k] = int32(v)
		}
	}
	return
}()

func wtr4(a, b, c, d wv) (wv, wv, wv, wv) {
	p0, p1 := a.InterleaveLo(c), a.InterleaveHi(c)
	p2, p3 := b.InterleaveLo(d), b.InterleaveHi(d)
	return p0.InterleaveLo(p2), p0.InterleaveHi(p2), p1.InterleaveLo(p3), p1.InterleaveHi(p3)
}

func wld(s []int32) wv { return archsimd.LoadInt32x4Array((*[4]int32)(s[:4])) }

// warpTaps gathers the filters of 8 lanes and transposes them so that
// lo[k] / hi[k] hold tap k of lanes 0-3 / 4-7. The filter of lane l is
// Warped_Filters[Round2(base+step*(l-4), WARPEDDIFF_PREC_BITS)+64].
func warpTaps(base, step int, lo, hi *[8]wv) {
	const sh, off = spec.WARPEDDIFF_PREC_BITS, spec.WARPEDPIXEL_PREC_SHIFTS
	const rnd = 1 << (sh - 1)
	b := base - 4*step + rnd
	f0 := &warpF32[(b>>sh)+off]
	f1 := &warpF32[((b+step)>>sh)+off]
	f2 := &warpF32[((b+2*step)>>sh)+off]
	f3 := &warpF32[((b+3*step)>>sh)+off]
	f4 := &warpF32[((b+4*step)>>sh)+off]
	f5 := &warpF32[((b+5*step)>>sh)+off]
	f6 := &warpF32[((b+6*step)>>sh)+off]
	f7 := &warpF32[((b+7*step)>>sh)+off]
	lo[0], lo[1], lo[2], lo[3] = wtr4(wld(f0[0:]), wld(f1[0:]), wld(f2[0:]), wld(f3[0:]))
	lo[4], lo[5], lo[6], lo[7] = wtr4(wld(f0[4:]), wld(f1[4:]), wld(f2[4:]), wld(f3[4:]))
	hi[0], hi[1], hi[2], hi[3] = wtr4(wld(f4[0:]), wld(f5[0:]), wld(f6[0:]), wld(f7[0:]))
	hi[4], hi[5], hi[6], hi[7] = wtr4(wld(f4[4:]), wld(f5[4:]), wld(f6[4:]), wld(f7[4:]))
}

// warp8x8SIMD is warp8x8 with 8 outputs per step: per-lane filters are
// gathered and transposed into tap-major vectors.
func warp8x8SIMD[P pixel.Pixel](dst []int32, dstStride int, ref []P, refStride, lastX, lastY int, wp *[6]int, sh Shear, bx, by, bw, bh, subX, subY int, rnd Rounding) bool {
	if !simdOK || bw != 8 {
		return false
	}
	srcX := int64((bx + 4) << subX)
	srcY := int64((by + 4) << subY)
	dstX := int64(wp[2])*srcX + int64(wp[3])*srcY + int64(wp[0])
	dstY := int64(wp[4])*srcX + int64(wp[5])*srcY + int64(wp[1])
	x4 := dstX >> subX
	y4 := dstY >> subY
	const precMask = (1 << spec.WARPEDMODEL_PREC_BITS) - 1
	ix4 := int(x4 >> spec.WARPEDMODEL_PREC_BITS)
	sx4 := int(x4 & precMask)
	iy4 := int(y4 >> spec.WARPEDMODEL_PREC_BITS)
	sy4 := int(y4 & precMask)

	var inter [15][8]int32
	var row [16]int32
	var lo, hi [8]wv
	b0, s0 := archsimd.BroadcastInt32x4(int32(1)<<rnd.Round0>>1), mkShift(uint64(rnd.Round0))
	b1, s1 := archsimd.BroadcastInt32x4(int32(1)<<rnd.Round1>>1), mkShift(uint64(rnd.Round1))
	for i1 := -7; i1 < 8; i1++ {
		srcRow := ref[clampInt(iy4+i1, 0, lastY)*refStride:]
		loadRow(row[:15], srcRow, ix4-7, lastX)
		warpTaps(sx4+sh.Beta*i1, sh.Alpha, &lo, &hi)
		a := lo[0].Mul(wld(row[0:]))
		b := hi[0].Mul(wld(row[4:]))
		for k := 1; k < 8; k++ {
			a = a.Add(lo[k].Mul(wld(row[k:])))
			b = b.Add(hi[k].Mul(wld(row[k+4:])))
		}
		o := &inter[i1+7]
		sra(a.Add(b0), s0).StoreArray((*[4]int32)(o[0:4]))
		sra(b.Add(b0), s0).StoreArray((*[4]int32)(o[4:8]))
	}
	for i1 := -4; i1 < bh-4; i1++ {
		warpTaps(sy4+sh.Delta*i1, sh.Gamma, &lo, &hi)
		bi := i1 + 4
		a := lo[0].Mul(wld(inter[bi][0:]))
		b := hi[0].Mul(wld(inter[bi][4:]))
		for k := 1; k < 8; k++ {
			a = a.Add(lo[k].Mul(wld(inter[bi+k][0:])))
			b = b.Add(hi[k].Mul(wld(inter[bi+k][4:])))
		}
		d := dst[bi*dstStride : bi*dstStride+8]
		sra(a.Add(b1), s1).StoreArray((*[4]int32)(d[0:4]))
		sra(b.Add(b1), s1).StoreArray((*[4]int32)(d[4:8]))
	}
	return true
}
