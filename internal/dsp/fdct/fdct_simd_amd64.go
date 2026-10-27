//go:build goexperiment.simd

package fdct

import "simd/archsimd"

type vec = archsimd.Int32x8

const lanes = 8

func useSIMD() bool { return archsimd.X86.AVX2() }

func broadcast(x int32) vec         { return archsimd.BroadcastInt32x8(x) }
func loadArray(p *[lanes]int32) vec { return archsimd.LoadInt32x8Array(p) }

// loadRes widens the first lanes residuals of s.
func loadRes(s []int16) vec {
	return archsimd.LoadInt16x8(s[:8]).ExtendToInt32()
}

// transposeBlock transposes the lanes x lanes block t[0:lanes].
func transposeBlock(t []vec) {
	t = t[:lanes]
	var m [lanes][lanes]int32
	for i := range lanes {
		t[i].StoreArray(&m[i])
	}
	var r [lanes]int32
	for j := range lanes {
		for i := range lanes {
			r[i] = m[i][j]
		}
		t[j] = loadArray(&r)
	}
}
func loadSliceV(s []int32) vec { return archsimd.LoadInt32x8(s) }

type shiftArg = uint64

func mkShift(n uint64) shiftArg { return n }
func sra(v vec, s shiftArg) vec { return v.ShiftAllRight(s) }

// forward4x4 is only used with 4 lanes.
func forward4x4(*params, []int32, []int16, int) { panic("fdct: forward4x4 needs 4 lanes") }

type shiftArgL = uint64

func mkShiftL(n uint64) shiftArgL { return n }
func sla(v vec, s shiftArgL) vec  { return v.ShiftAllLeft(s) }
