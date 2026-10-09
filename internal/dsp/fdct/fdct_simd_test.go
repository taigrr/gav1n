//go:build goexperiment.simd && (amd64 || arm64)

package fdct

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/dsp/itx"
	"github.com/taigrr/gav1n/internal/spec"
)

// TestForwardGather covers the narrow-block path (the only one used on
// amd64 for 4-point dimensions) on every size.
func TestForwardGather(t *testing.T) {
	if !simdEnabled {
		t.Skip("no SIMD")
	}
	rng := rand.New(rand.NewPCG(11, 12))
	for txSz := range spec.TX_SIZES_ALL {
		w := int(spec.Tx_Width[txSz])
		h := int(spec.Tx_Height[txSz])
		tw, th := min(w, 32), min(h, 32)
		stride := w + 3
		res := make([]int16, stride*h)
		got := make([]int32, tw*th)
		want := make([]int32, tw*th)
		buf := make([]int32, w*th)
		for txType := range spec.TX_TYPES {
			if !itx.Valid(txSz, txType) {
				continue
			}
			for _, bd := range []int{8, 10} {
				for range 10 {
					randResidual(rng, res, stride, w, h, bd)
					refForward(want, res, stride, txSz, txType)
					p := newParams(txSz, txType)
					var tv [64]vec
					forwardGather(&p, tv[:], buf, got, res, stride)
					for i := range want {
						if got[i] != want[i] {
							t.Fatalf("txSz %d type %d bd %d: coeff %d got %d want %d", txSz, txType, bd, i, got[i], want[i])
						}
					}
				}
			}
		}
	}
}
