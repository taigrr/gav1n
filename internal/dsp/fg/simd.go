//go:build goexperiment.simd && (amd64 || arm64)

package fg

import "simd/archsimd"

func ld(s []int32) archsimd.Int32x4 { return archsimd.LoadInt32x4Array((*[4]int32)(s)) }
func bc(x int32) archsimd.Int32x4   { return archsimd.BroadcastInt32x4(x) }

func blendRow(dst, prev, cur []int32, a, c, lo, hi int32) {
	if !useSIMD {
		blendRowScalar(dst, prev, cur, a, c, lo, hi)
		return
	}
	n := len(dst) &^ 3
	va, vc, rnd, vlo, vhi := bc(a), bc(c), bc(16), bc(lo), bc(hi)
	for x := 0; x < n; x += 4 {
		ld(prev[x:]).Mul(va).Add(ld(cur[x:]).Mul(vc)).Add(rnd).ShiftAllRight(5).Max(vlo).Min(vhi).Store(dst[x:])
	}
	blendRowScalar(dst[n:], prev[n:], cur[n:], a, c, lo, hi)
}

func addNoise(out, orig, scale, noise []int32, sh uint, lo, hi int32) {
	if !useSIMD {
		addNoiseScalar(out, orig, scale, noise, sh, lo, hi)
		return
	}
	n := len(out) &^ 3
	rnd, vlo, vhi := bc(1<<(sh-1)), bc(lo), bc(hi)
	for x := 0; x < n; x += 4 {
		ld(scale[x:]).Mul(ld(noise[x:])).Add(rnd).ShiftAllRight(uint64(sh)).Add(ld(orig[x:])).Max(vlo).Min(vhi).Store(out[x:])
	}
	addNoiseScalar(out[n:], orig[n:], scale[n:], noise[n:], sh, lo, hi)
}

func chromaMerge(merged, avg, orig []int32, m0, m1, m2, pmax int32) {
	if !useSIMD {
		chromaMergeScalar(merged, avg, orig, m0, m1, m2, pmax)
		return
	}
	n := len(merged) &^ 3
	v0, v1, v2, zero, vmax := bc(m0), bc(m1), bc(m2), bc(0), bc(pmax)
	for x := 0; x < n; x += 4 {
		ld(avg[x:]).Mul(v0).Add(ld(orig[x:]).Mul(v1)).ShiftAllRight(6).Add(v2).Max(zero).Min(vmax).Store(merged[x:])
	}
	chromaMergeScalar(merged[n:], avg[n:], orig[n:], m0, m1, m2, pmax)
}
