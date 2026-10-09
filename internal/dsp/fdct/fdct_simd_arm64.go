//go:build goexperiment.simd

package fdct

import "simd/archsimd"

type vec = archsimd.Int32x4

const lanes = 4

func useSIMD() bool { return true }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x4(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x4Array(p) }

// loadRes widens the first lanes residuals of s.
func loadRes(s []int16) vec {
	if len(s) >= 8 {
		return archsimd.LoadInt16x8(s).ExtendLo4ToInt32()
	}
	v, _ := archsimd.LoadInt16x8Part(s[:4])
	return v.ExtendLo4ToInt32()
}

func transpose(a, b, c, d vec) (vec, vec, vec, vec) {
	p0, p1 := a.InterleaveLo(c), a.InterleaveHi(c)
	p2, p3 := b.InterleaveLo(d), b.InterleaveHi(d)
	return p0.InterleaveLo(p2), p0.InterleaveHi(p2), p1.InterleaveLo(p3), p1.InterleaveHi(p3)
}

// transposeBlock transposes the lanes x lanes block t[0:lanes].
func transposeBlock(t []vec) {
	t = t[:lanes]
	t[0], t[1], t[2], t[3] = transpose(t[0], t[1], t[2], t[3])
}
func loadSliceV(s []int32) vec { return archsimd.LoadInt32x4(s) }
