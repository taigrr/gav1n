//go:build goexperiment.simd

package ipred

import "simd/archsimd"

var useSIMD = archsimd.X86.AVX2()

func storeU8x8(p *[8]uint8, v archsimd.Uint16x8) {
	var t [8]uint16
	v.StoreArray(&t)
	for i := range p {
		p[i] = uint8(t[i])
	}
}

func storeU8x4(p *[4]uint8, v archsimd.Uint16x8) {
	var t [8]uint16
	v.StoreArray(&t)
	for i := range p {
		p[i] = uint8(t[i])
	}
}

func storeU16x4(p *[4]uint16, v archsimd.Uint16x8) {
	var t [8]uint16
	v.StoreArray(&t)
	copy(p[:], t[:4])
}

func loadU8x8(p *[8]uint8) archsimd.Uint16x8 {
	var t [8]uint16
	for i, v := range p {
		t[i] = uint16(v)
	}
	return archsimd.LoadUint16x8Array(&t)
}

func loadU8x4(p *[4]uint8) archsimd.Uint16x8 {
	var t [8]uint16
	for i, v := range p {
		t[i] = uint16(v)
	}
	return archsimd.LoadUint16x8Array(&t)
}

// pack32 narrows two vectors of values in [0, 65535] into one.
func pack32(lo, hi archsimd.Int32x4) archsimd.Uint16x8 { return lo.SaturateToUint16Concat(hi) }

func extHi16(x archsimd.Int16x8) archsimd.Int32x4 {
	var t [8]int16
	x.StoreArray(&t)
	return archsimd.LoadInt32x4Array(&[4]int32{int32(t[4]), int32(t[5]), int32(t[6]), int32(t[7])})
}
