package itx

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

var bitDepths = []int{8, 10, 12}

// randCoeffs fills a tw x th Dequant block with random values of varying
// density and magnitude (within the 8 + bitDepth bit dequant clamp).
func randCoeffs(rng *rand.Rand, c []int32, bitDepth int) {
	clear(c)
	maxBits := bitDepth + 8
	bits := 1 + rng.IntN(maxBits)
	lim := int64(1)<<(bits-1) - 1
	switch rng.IntN(4) {
	case 0: // DC only
		c[0] = int32(rng.Int64N(2*lim+1) - lim)
	case 1: // a few low-frequency coefficients
		n := 1 + rng.IntN(4)
		for range n {
			c[rng.IntN(min(len(c), 16))] = int32(rng.Int64N(2*lim+1) - lim)
		}
	case 2: // sparse
		n := 1 + rng.IntN(len(c)/4+1)
		for range n {
			c[rng.IntN(len(c))] = int32(rng.Int64N(2*lim+1) - lim)
		}
	default: // dense
		for i := range c {
			c[i] = int32(rng.Int64N(2*lim+1) - lim)
		}
	}
}

func lastNonzero(c []int32) int {
	for i := len(c) - 1; i >= 0; i-- {
		if c[i] != 0 {
			return i + 1
		}
	}
	return 0
}

func runCase[P pixel.Pixel](t *testing.T, rng *rand.Rand, txSz, txType, bitDepth int, lossless bool) (tested int) {
	w := int(spec.Tx_Width[txSz])
	h := int(spec.Tx_Height[txSz])
	tw, th := min(w, 32), min(h, 32)
	stride := w + 3
	coeffs := make([]int32, tw*th)
	var dq [64][64]int64
	frame := make([]int, stride*h)
	dst := make([]P, stride*h)
	pmax := 1<<bitDepth - 1
	for range 60 {
		randCoeffs(rng, coeffs, bitDepth)
		if lossless {
			// Keep the WHT within its conformance range.
			for i := range coeffs {
				coeffs[i] >>= uint(rng.IntN(bitDepth + 8))
			}
		}
		for i := range th {
			for j := range tw {
				dq[i][j] = int64(coeffs[i*tw+j])
			}
		}
		for i := range frame {
			frame[i] = rng.IntN(pmax + 1)
			dst[i] = P(frame[i])
		}
		if refReconstruct(frame, stride, &dq, txSz, txType, lossless, bitDepth) {
			continue
		}
		eob := lastNonzero(coeffs)
		if eob > 1 || (eob == 1 && rng.IntN(2) == 0) {
			eob = tw*th + 1 // not a DC-only hint
		}
		in := append([]int32(nil), coeffs...)
		InvTxfmAdd(dst, stride, coeffs, txSz, txType, eob, lossless, bitDepth)
		for i := range dst {
			if int(dst[i]) != frame[i] {
				t.Fatalf("txSz=%d txType=%d bd=%d lossless=%v eob=%d: mismatch at (%d,%d): got %d want %d\ncoeffs=%v",
					txSz, txType, bitDepth, lossless, eob, i%stride, i/stride, dst[i], frame[i], in)
			}
		}
		for i, v := range coeffs {
			if v != 0 {
				t.Fatalf("coeffs[%d] not zeroed", i)
			}
		}
		tested++
	}
	return tested
}

func TestInvTxfmAddMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, bd := range bitDepths {
		for txSz := range spec.TX_SIZES_ALL {
			for txType := range spec.TX_TYPES {
				if !Valid(txSz, txType) {
					continue
				}
				name := fmt.Sprintf("bd%d/sz%d/type%d", bd, txSz, txType)
				t.Run(name, func(t *testing.T) {
					var n int
					if bd == 8 {
						n = runCase[uint8](t, rng, txSz, txType, bd, false)
					} else {
						n = runCase[uint16](t, rng, txSz, txType, bd, false)
					}
					if n < 10 {
						t.Fatalf("only %d conformant cases", n)
					}
				})
			}
		}
		for txType := range spec.TX_TYPES {
			t.Run(fmt.Sprintf("bd%d/lossless/type%d", bd, txType), func(t *testing.T) {
				var n int
				if bd == 8 {
					n = runCase[uint8](t, rng, spec.TX_4X4, txType, bd, true)
				} else {
					n = runCase[uint16](t, rng, spec.TX_4X4, txType, bd, true)
				}
				if n < 10 {
					t.Fatalf("only %d conformant cases", n)
				}
			})
		}
	}
}

func TestEOBZeroNoop(t *testing.T) {
	dst := []uint8{1, 2, 3, 4}
	InvTxfmAdd(dst, 1, make([]int32, 16), spec.TX_4X4, spec.DCT_DCT, 0, false, 8)
	if dst[0] != 1 || dst[3] != 4 {
		t.Fatal("eob=0 modified dst")
	}
}

func BenchmarkInvTxfmAdd(b *testing.B) {
	type bc struct {
		name         string
		txSz, txType int
		dcOnly       bool
	}
	cases := []bc{
		{"4x4_DCT", spec.TX_4X4, spec.DCT_DCT, false},
		{"4x4_ADST", spec.TX_4X4, spec.ADST_ADST, false},
		{"8x8_DCT", spec.TX_8X8, spec.DCT_DCT, false},
		{"8x8_FLIPADST", spec.TX_8X8, spec.FLIPADST_FLIPADST, false},
		{"16x16_DCT", spec.TX_16X16, spec.DCT_DCT, false},
		{"16x16_ADST", spec.TX_16X16, spec.ADST_ADST, false},
		{"32x32_DCT", spec.TX_32X32, spec.DCT_DCT, false},
		{"32x32_IDTX", spec.TX_32X32, spec.IDTX, false},
		{"64x64_DCT", spec.TX_64X64, spec.DCT_DCT, false},
		{"16x64_DCT", spec.TX_16X64, spec.DCT_DCT, false},
		{"32x32_DC", spec.TX_32X32, spec.DCT_DCT, true},
	}
	for _, bd := range []int{8, 10} {
		for _, c := range cases {
			b.Run(fmt.Sprintf("bd%d/%s", bd, c.name), func(b *testing.B) {
				w := int(spec.Tx_Width[c.txSz])
				h := int(spec.Tx_Height[c.txSz])
				tw, th := min(w, 32), min(h, 32)
				rng := rand.New(rand.NewPCG(3, 4))
				src := make([]int32, tw*th)
				for i := range src {
					src[i] = int32(rng.IntN(512) - 256)
				}
				eob := len(src)
				if c.dcOnly {
					clear(src[1:])
					eob = 1
				}
				coeffs := make([]int32, len(src))
				dst := make([]uint16, w*h)
				dst8 := make([]uint8, w*h)
				b.ResetTimer()
				for b.Loop() {
					copy(coeffs, src)
					if bd == 8 {
						InvTxfmAdd(dst8, w, coeffs, c.txSz, c.txType, eob, false, bd)
					} else {
						InvTxfmAdd(dst, w, coeffs, c.txSz, c.txType, eob, false, bd)
					}
				}
			})
		}
	}
}
