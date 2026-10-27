//go:build goexperiment.simd && (amd64 || arm64)

package itx

import "github.com/taigrr/gav1n/internal/spec"

var simdEnabled = useSIMD()

// inverse2DSIMD is the vectorized form of inverse2D. The row pass works on
// lanes rows at a time (lane = row) and the column pass on lanes columns at
// a time (lane = column). It uses 32-bit lanes, which is exact for
// conformant streams up to 10-bit; 12-bit falls back to the scalar path.
func inverse2DSIMD(res, coeffs []int32, txSz, rk, ck, bitDepth int) bool {
	if !simdEnabled || bitDepth > 10 {
		return false
	}
	if lanes == 4 {
		inverse2D4(res, coeffs, txSz, rk, ck, bitDepth)
		return true
	}
	log2W := int(spec.Tx_Width_Log2[txSz])
	log2H := int(spec.Tx_Height_Log2[txSz])
	w, h := 1<<log2W, 1<<log2H
	tw, th := min(w, 32), min(h, 32)
	rowShift := uint64(spec.Transform_Row_Shift[txSz])
	// runVKernel dispatches with direct calls: calling through the
	// vkernels table would move t (1-2 KiB) to the heap on every call.
	rmax := int32(1)<<(bitDepth+7) - 1
	cmax := int32(1)<<(max(bitDepth+6, 16)-1) - 1
	rect := log2W-log2H == 1 || log2H-log2W == 1

	rlo, rhi := broadcast(-rmax-1), broadcast(rmax)
	clo, chi := broadcast(-cmax-1), broadcast(cmax)
	k2896 := broadcast(2896)
	k2048 := broadcast(2048)
	rrnd := broadcast(int32(1) << rowShift >> 1)
	var zero vec

	var t [64]vec
	var tmp [lanes]int32
	for i0 := 0; i0 < th; i0 += lanes {
		n := min(lanes, th-i0)
		blk := coeffs[i0*tw : (i0+n)*tw]
		nz := false
		for _, v := range blk {
			if v != 0 {
				nz = true
				break
			}
		}
		if !nz {
			continue
		}
		for j := range tw {
			for l := range n {
				tmp[l] = blk[l*tw+j]
			}
			t[j] = loadArray(&tmp)
		}
		clear(blk)
		for j := tw; j < w; j++ {
			t[j] = zero
		}
		if rect {
			for j := range tw {
				t[j] = t[j].Mul(k2896).Add(k2048).ShiftAllRight(12)
			}
		}
		runVKernel(rk, log2W, &t, rlo, rhi)
		for j := range w {
			t[j].Add(rrnd).ShiftAllRight(rowShift).Max(clo).Min(chi).StoreArray(&tmp)
			for l := range n {
				res[(i0+l)*w+j] = tmp[l]
			}
		}
	}

	k8 := broadcast(8)
	for j0 := 0; j0 < w; j0 += lanes {
		if w >= lanes {
			for i := range h {
				t[i] = loadSlice(res[i*w+j0:])
			}
		} else {
			for i := range h {
				t[i], _ = loadPart(res[i*w+j0 : i*w+w])
			}
		}
		runVKernel(ck, log2H, &t, clo, chi)
		if w >= lanes {
			for i := range h {
				t[i].Add(k8).ShiftAllRight(4).Store(res[i*w+j0:])
			}
		} else {
			for i := range h {
				t[i].Add(k8).ShiftAllRight(4).StorePart(res[i*w+j0 : i*w+w])
			}
		}
	}
	return true
}
