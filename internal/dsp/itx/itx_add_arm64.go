//go:build goexperiment.simd

package itx

import (
	"simd/archsimd"
	"unsafe"

	"github.com/taigrr/gav1n/internal/pixel"
)

// Residual adds run in int16 lanes: residuals are narrowed with signed
// saturation and added with saturation, which cannot change the clamped
// sum for pixels <= 10 bits.

func ldPix[P pixel.Pixel](row []P, n int) archsimd.Int16x8 {
	_ = row[n-1]
	p := unsafe.Pointer(unsafe.SliceData(row))
	if unsafe.Sizeof(P(0)) == 1 {
		var x uint64
		if n == 8 {
			x = *(*uint64)(p)
		} else {
			x = uint64(*(*uint32)(p))
		}
		return archsimd.BroadcastUint64x2(x).ReshapeToUint8s().ExtendLo8ToUint16().BitsToInt16()
	}
	if n == 8 {
		return archsimd.LoadUint16x8Array((*[8]uint16)(p)).BitsToInt16()
	}
	return archsimd.BroadcastUint64x2(*(*uint64)(p)).ReshapeToUint16s().BitsToInt16()
}

func stPix[P pixel.Pixel](row []P, v archsimd.Int16x8, n int) {
	_ = row[n-1]
	p := unsafe.Pointer(unsafe.SliceData(row))
	u := v.ToBits()
	if unsafe.Sizeof(P(0)) == 1 {
		b := u.TruncToUint8().ReshapeToUint64s().GetElem(0)
		if n == 8 {
			*(*uint64)(p) = b
		} else {
			*(*uint32)(p) = uint32(b)
		}
		return
	}
	if n == 8 {
		u.StoreArray((*[8]uint16)(p))
	} else {
		*(*uint64)(p) = u.ReshapeToUint64s().GetElem(0)
	}
}

func ldRes(r []int32, n int) archsimd.Int16x8 {
	lo := archsimd.LoadInt32x4(r[:4]).SaturateToInt16()
	if n == 4 {
		return lo
	}
	hi := archsimd.LoadInt32x4(r[4:8]).SaturateToInt16()
	return lo.ToBits().ReshapeToUint64s().InterleaveLo(hi.ToBits().ReshapeToUint64s()).ReshapeToUint16s().BitsToInt16()
}

func addResidualSIMD[P pixel.Pixel](dst []P, stride int, res []int32, w, h int, flipUD bool, bitDepth int) bool {
	if bitDepth > 10 {
		return false
	}
	n := min(w, 8)
	zero := archsimd.BroadcastInt16x8(0)
	mx := archsimd.BroadcastInt16x8(int16(1)<<bitDepth - 1)
	for i := range h {
		yy := i
		if flipUD {
			yy = h - 1 - i
		}
		row := dst[yy*stride : yy*stride+w]
		r := res[i*w : i*w+w]
		for j := 0; j < w; j += n {
			stPix(row[j:], ldPix(row[j:], n).AddSaturated(ldRes(r[j:], n)).Max(zero).Min(mx), n)
		}
	}
	return true
}

func dcAddSIMD[P pixel.Pixel](dst []P, stride, w, h, dc, bitDepth int) bool {
	if bitDepth > 10 {
		return false
	}
	n := min(w, 8)
	d := archsimd.BroadcastInt16x8(int16(min(max(dc, -32768), 32767)))
	zero := archsimd.BroadcastInt16x8(0)
	mx := archsimd.BroadcastInt16x8(int16(1)<<bitDepth - 1)
	for i := range h {
		row := dst[i*stride : i*stride+w]
		for j := 0; j < w; j += n {
			stPix(row[j:], ldPix(row[j:], n).AddSaturated(d).Max(zero).Min(mx), n)
		}
	}
	return true
}
