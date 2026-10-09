package fdct

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/dsp/itx"
	"github.com/taigrr/gav1n/internal/spec"
)

var bitDepths = []int{8, 10, 12}

func randResidual(rng *rand.Rand, res []int16, stride, w, h, bitDepth int) {
	lim := 1<<bitDepth - 1
	switch rng.IntN(4) {
	case 0: // full range extremes
		for i := range h {
			for j := range w {
				if rng.IntN(2) == 0 {
					res[i*stride+j] = int16(lim)
				} else {
					res[i*stride+j] = int16(-lim)
				}
			}
		}
	case 1: // constant
		v := int16(rng.IntN(2*lim+1) - lim)
		for i := range h {
			for j := range w {
				res[i*stride+j] = v
			}
		}
	default:
		amp := 1 + rng.IntN(lim)
		for i := range h {
			for j := range w {
				res[i*stride+j] = int16(rng.IntN(2*amp+1) - amp)
			}
		}
	}
}

func TestRef1D(t *testing.T) {
	// The SSA kernels must equal the literal transcriptions.
	rng := rand.New(rand.NewPCG(1, 2))
	for kind := range 3 {
		for l := 2; l <= 6; l++ {
			rf := refTxfmTypeLs[l-2][kind]
			if rf == nil {
				continue
			}
			n := 1 << l
			for range 2000 {
				bit := int8(10 + rng.IntN(4))
				var in, out [64]int32
				for i := range n {
					in[i] = int32(rng.IntN(1<<20) - 1<<19)
				}
				rf(in[:], out[:], bit)
				tt := in
				run1D(kind, l, tt[:], &cospiData[bit-cosBitMin], uint(bit))
				for i := range min(n, 32) {
					if tt[i] != out[i] {
						t.Fatalf("kind %d n %d bit %d: [%d] got %d want %d", kind, n, bit, i, tt[i], out[i])
					}
				}
			}
		}
	}
}

func TestForwardMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for txSz := range spec.TX_SIZES_ALL {
		w := int(spec.Tx_Width[txSz])
		h := int(spec.Tx_Height[txSz])
		tw, th := min(w, 32), min(h, 32)
		stride := w + 5
		res := make([]int16, stride*h)
		got := make([]int32, tw*th)
		want := make([]int32, tw*th)
		for txType := range spec.TX_TYPES {
			if !itx.Valid(txSz, txType) {
				continue
			}
			for _, bd := range bitDepths {
				for it := range 30 {
					randResidual(rng, res, stride, w, h, bd)
					refForward(want, res, stride, txSz, txType)
					Forward(got, res, stride, txSz, txType, bd)
					for i := range want {
						if got[i] != want[i] {
							t.Fatalf("txSz %d type %d bd %d it %d: coeff %d got %d want %d", txSz, txType, bd, it, i, got[i], want[i])
						}
					}
					forward2D(make([]int32, w*h), got, res, stride, txSz, txType)
					for i := range want {
						if got[i] != want[i] {
							t.Fatalf("scalar txSz %d type %d bd %d: coeff %d got %d want %d", txSz, txType, bd, i, got[i], want[i])
						}
					}
				}
			}
		}
	}
}

func TestWHTMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	res := make([]int16, 4*7)
	var got [16]int32
	var lib [16]int32
	for _, bd := range bitDepths {
		for range 2000 {
			randResidual(rng, res, 7, 4, 4, bd)
			refFwht4x4(res, lib[:], 7)
			ForwardWHT(got[:], res, 7)
			for r := range 4 {
				for c := range 4 {
					if got[r*4+c] != lib[c*4+r] {
						t.Fatalf("bd %d: [%d][%d] got %d want %d", bd, r, c, got[r*4+c], lib[c*4+r])
					}
				}
			}
		}
	}
}

// TestRoundTrip feeds Forward output (which is at the dequantized scale for
// a unit quantizer) to the inverse transform and checks reconstruction.
func TestRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	for txSz := range spec.TX_SIZES_ALL {
		w := int(spec.Tx_Width[txSz])
		h := int(spec.Tx_Height[txSz])
		tw, th := min(w, 32), min(h, 32)
		has64 := w == 64 || h == 64
		res := make([]int16, w*h)
		coeffs := make([]int32, tw*th)
		dst := make([]uint16, w*h)
		for txType := range spec.TX_TYPES {
			if !itx.Valid(txSz, txType) {
				continue
			}
			for _, bd := range bitDepths {
				base := 1 << (bd - 1)
				amp := 1<<(bd-1) - 1
				maxErr := 0
				for range 20 {
					if has64 {
						// band-limited content survives the high-half zeroing.
						fx, fy := rng.Float64()*0.04, rng.Float64()*0.04
						for i := range h {
							for j := range w {
								v := float64(amp) * 0.9 * math.Cos(2*math.Pi*(fx*float64(j)+fy*float64(i)))
								res[i*w+j] = int16(v)
							}
						}
					} else {
						for i := range res {
							res[i] = int16(rng.IntN(2*amp+1) - amp)
						}
					}
					Forward(coeffs, res, w, txSz, txType, bd)
					lim := int32(1)<<(bd+7) - 1
					for i, c := range coeffs {
						coeffs[i] = min(max(c, -lim-1), lim)
					}
					for i := range dst {
						dst[i] = uint16(base)
					}
					itx.InvTxfmAdd(dst, w, coeffs, txSz, txType, tw*th, false, bd)
					for i := range res {
						e := int(dst[i]) - base - int(res[i])
						maxErr = max(maxErr, e, -e)
					}
				}
				tol := 2
				if bd == 12 {
					tol = 3
				}
				if has64 {
					tol = 1 << (bd - 5)
				}
				if maxErr > tol {
					t.Errorf("txSz %d type %d bd %d: max error %d > %d", txSz, txType, bd, maxErr, tol)
				}
			}
		}
	}
}

func TestWHTLosslessRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 10))
	var coeffs [16]int32
	res := make([]int16, 16)
	dst := make([]uint16, 16)
	for _, bd := range bitDepths {
		pmax := 1<<bd - 1
		for range 5000 {
			pred := make([]int, 16)
			for i := range 16 {
				pred[i] = rng.IntN(pmax + 1)
				src := rng.IntN(pmax + 1)
				res[i] = int16(src - pred[i])
				dst[i] = uint16(pred[i])
			}
			ForwardWHT(coeffs[:], res, 4)
			itx.InvTxfmAdd(dst, 4, coeffs[:], spec.TX_4X4, spec.DCT_DCT, 16, true, bd)
			for i := range 16 {
				if int(dst[i]) != pred[i]+int(res[i]) {
					t.Fatalf("bd %d: pixel %d got %d want %d", bd, i, dst[i], pred[i]+int(res[i]))
				}
			}
		}
	}
}

func TestForwardNoAlloc(t *testing.T) {
	res := make([]int16, 64*64)
	coeffs := make([]int32, 32*32)
	for i := range res {
		res[i] = int16(i%51 - 25)
	}
	n := testing.AllocsPerRun(20, func() {
		Forward(coeffs, res, 64, spec.TX_64X64, spec.DCT_DCT, 8)
		Forward(coeffs, res, 64, spec.TX_16X16, spec.ADST_FLIPADST, 10)
		ForwardWHT(coeffs, res, 64)
	})
	if n != 0 {
		t.Fatalf("allocs per run = %v", n)
	}
}

func BenchmarkForward(b *testing.B) {
	types := []struct {
		name string
		typ  int
	}{{"DCT", spec.DCT_DCT}, {"ADST", spec.ADST_ADST}, {"FLIPDCT", spec.FLIPADST_DCT}, {"IDTX", spec.IDTX}, {"HDCT", spec.H_DCT}}
	for _, bd := range []int{8, 10, 12} {
		for txSz := range spec.TX_SIZES_ALL {
			w := int(spec.Tx_Width[txSz])
			h := int(spec.Tx_Height[txSz])
			res := make([]int16, w*h)
			rng := rand.New(rand.NewPCG(1, 1))
			for i := range res {
				res[i] = int16(rng.IntN(511) - 255)
			}
			coeffs := make([]int32, min(w, 32)*min(h, 32))
			for _, ty := range types {
				if !itx.Valid(txSz, ty.typ) {
					continue
				}
				b.Run(fmt.Sprintf("bd%d/%dx%d/%s", bd, w, h, ty.name), func(b *testing.B) {
					for b.Loop() {
						Forward(coeffs, res, w, txSz, ty.typ, bd)
					}
				})
			}
		}
	}
}

func BenchmarkForwardWHT(b *testing.B) {
	res := make([]int16, 16)
	var coeffs [16]int32
	for b.Loop() {
		ForwardWHT(coeffs[:], res, 4)
	}
}
