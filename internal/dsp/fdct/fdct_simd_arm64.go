//go:build goexperiment.simd

package fdct

import (
	"simd/archsimd"
	"unsafe"
)

type vec = archsimd.Int32x4

const lanes = 4

func useSIMD() bool { return true }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x4(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x4Array(p) }

// loadRes widens the first lanes residuals of s.
func loadRes(s []int16) vec {
	_ = s[3]
	x := *(*uint64)(unsafe.Pointer(unsafe.SliceData(s)))
	return archsimd.BroadcastUint64x2(x).ReshapeToUint16s().BitsToInt16().ExtendLo4ToInt32()
}

func transpose(a, b, c, d vec) (vec, vec, vec, vec) {
	p0, p1 := a.InterleaveLo(c), a.InterleaveHi(c)
	p2, p3 := b.InterleaveLo(d), b.InterleaveHi(d)
	return p0.InterleaveLo(p2), p0.InterleaveHi(p2), p1.InterleaveLo(p3), p1.InterleaveHi(p3)
}

// transposeBlock transposes the lanes x lanes block t[0:lanes].
func transposeBlock(t []vec) {
	b := (*[4]vec)(t)
	b[0], b[1], b[2], b[3] = transpose(b[0], b[1], b[2], b[3])
}
func loadSliceV(s []int32) vec { return archsimd.LoadInt32x4(s) }

// shiftArg is a right shift count; NEON shifts right by a negated vector.
type shiftArg = vec

func mkShift(n uint64) shiftArg { return broadcast(-int32(n)) }
func sra(v vec, s shiftArg) vec { return v.Shift(s) }

// forward4x4 is forwardBlocks for 4x4 with 4 lanes, kept in registers.
func forward4x4(p *params, coeffs []int32, residual []int16, stride int) {
	_ = residual[3*stride+3]
	coeffs = coeffs[:16]
	var t [4]vec
	for r := range 4 {
		sr := r
		if p.flipUD {
			sr = 3 - r
		}
		t[r] = loadRes(residual[sr*stride : sr*stride+4]).ShiftAllLeft(p.s0)
	}
	run1DV(p.ck, 2, t[:], p.kc)
	if p.s1 > 0 {
		r1, sh1 := broadcast(int32(1)<<p.s1>>1), mkShift(p.s1)
		for i := range t {
			t[i] = sra(t[i].Add(r1), sh1)
		}
	}
	t[0], t[1], t[2], t[3] = transpose(t[0], t[1], t[2], t[3])
	if p.flipLR {
		t[0], t[1], t[2], t[3] = t[3], t[2], t[1], t[0]
	}
	run1DV(p.rk, 2, t[:], p.kr)
	if p.s2 > 0 {
		r2, sh2 := broadcast(int32(1)<<p.s2>>1), mkShift(p.s2)
		for i := range t {
			t[i] = sra(t[i].Add(r2), sh2)
		}
	}
	t[0], t[1], t[2], t[3] = transpose(t[0], t[1], t[2], t[3])
	for l := range t {
		t[l].Store(coeffs[l*4 : l*4+4])
	}
}

type shiftArgL = vec

func mkShiftL(n uint64) shiftArgL { return broadcast(int32(n)) }
func sla(v vec, s shiftArgL) vec  { return v.Shift(s) }
