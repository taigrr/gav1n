package encoder

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

// TestCoeffCostMatchesWriter checks the fast counting path against the
// generic coefficient writer in counting mode, for random levels over all
// transform sizes and types, including adapted (non-default) CDFs.
func TestCoeffCostMatchesWriter(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var cdf CDFContext
	cdf.InitNonCoeff()
	cdf.InitCoeff(100)
	// perturb the coefficient CDFs so contexts matter
	flat := cdfFlat(&cdf)
	for i := range flat {
		if flat[i] > 64 && flat[i] < 32700 {
			flat[i] = uint16(int(flat[i]) + r.IntN(64) - 32)
		}
	}
	var scratch [1024]uint8
	for iter := 0; iter < 4000; iter++ {
		txSz := r.IntN(spec.TX_SIZES_ALL)
		isInter := r.IntN(2) == 0
		txType := spec.DCT_DCT
		if set := getTxSet(txSz, isInter, false); set > 0 {
			for {
				txType = r.IntN(spec.TX_TYPES)
				if txTypeInSet(set, txType, isInter) {
					break
				}
			}
		}
		adj := int(spec.Adjusted_Tx_Size[txSz])
		n := int(spec.Tx_Width[adj]) * int(spec.Tx_Height[adj])
		levels := make([]int32, n)
		scan := scanFor(txSz, txType)
		eob := 1 + r.IntN(min(n, 1024))
		for ci := 0; ci < eob; ci++ {
			var v int32
			switch r.IntN(6) {
			case 0, 1:
			case 2, 3:
				v = int32(1 + r.IntN(2))
			case 4:
				v = int32(3 + r.IntN(13))
			default:
				v = int32(15 + r.IntN(400))
			}
			if r.IntN(2) == 0 {
				v = -v
			}
			levels[scan[ci]] = v
		}
		if levels[scan[eob-1]] == 0 {
			levels[scan[eob-1]] = 1
		}
		plane := r.IntN(3)
		b := blockCtx{miSize: spec.BLOCK_64X64, planeSize: spec.BLOCK_64X64, planeSizeUV: spec.BLOCK_32X32,
			isInter: isInter, yMode: r.IntN(13), qIdx: 100}
		w4 := int(spec.Tx_Width[txSz]) >> 2
		h4 := int(spec.Tx_Height[txSz]) >> 2
		var cc1, cc2 coefCtx
		cc1.alloc(64, 64)
		cc2.alloc(64, 64)
		for p := 0; p < 3; p++ {
			for i := range cc1.aboveLevel[p] {
				v, dc := uint8(r.IntN(64)), uint8(r.IntN(3))
				cc1.aboveLevel[p][i], cc2.aboveLevel[p][i] = v, v
				cc1.aboveDc[p][i], cc2.aboveDc[p][i] = dc, dc
			}
			for i := range cc1.leftLevel[p] {
				v, dc := uint8(r.IntN(64)), uint8(r.IntN(3))
				cc1.leftLevel[p][i], cc2.leftLevel[p][i] = v, v
				cc1.leftDc[p][i], cc2.leftDc[p][i] = dc, dc
			}
		}
		maxX4, maxY4 := 16+r.IntN(16), 16+r.IntN(16)
		fast := sink{counting: true}
		slow := sink{counting: true}
		writeCoeffs(&fast, &cdf, &cc1, &b, maxX4, maxY4, plane, 0, 0, txSz, txType, eob, levels, &scratch)
		slowCoeffCost = true
		writeCoeffs(&slow, &cdf, &cc2, &b, maxX4, maxY4, plane, 0, 0, txSz, txType, eob, levels, &scratch)
		slowCoeffCost = false
		if fast.cost != slow.cost {
			t.Fatalf("iter %d txSz %d txType %d eob %d: cost %d, want %d", iter, txSz, txType, eob, fast.cost, slow.cost)
		}
		for i := 0; i < w4; i++ {
			if cc1.aboveLevel[plane][i] != cc2.aboveLevel[plane][i] || cc1.aboveDc[plane][i] != cc2.aboveDc[plane][i] {
				t.Fatalf("iter %d: above ctx mismatch", iter)
			}
		}
		for i := 0; i < h4; i++ {
			if cc1.leftLevel[plane][i] != cc2.leftLevel[plane][i] || cc1.leftDc[plane][i] != cc2.leftDc[plane][i] {
				t.Fatalf("iter %d: left ctx mismatch", iter)
			}
		}
	}
}

func BenchmarkCoeffCost(b *testing.B) {
	r := rand.New(rand.NewPCG(3, 4))
	var cdf CDFContext
	cdf.InitNonCoeff()
	cdf.InitCoeff(100)
	var scratch [1024]uint8
	txSz := spec.TX_16X16
	n := 256
	levels := make([]int32, n)
	scan := scanFor(txSz, spec.DCT_DCT)
	eob := 60
	for ci := 0; ci < eob; ci++ {
		if r.IntN(3) > 0 {
			levels[scan[ci]] = int32(1 + r.IntN(4))
		}
	}
	levels[scan[eob-1]] = 1
	var cc coefCtx
	cc.alloc(64, 64)
	bc := blockCtx{miSize: spec.BLOCK_16X16, planeSize: spec.BLOCK_16X16, planeSizeUV: spec.BLOCK_8X8, qIdx: 100}
	for _, mode := range []struct {
		name string
		slow bool
	}{{"fast", false}, {"slow", true}} {
		b.Run(mode.name, func(b *testing.B) {
			slowCoeffCost = mode.slow
			defer func() { slowCoeffCost = false }()
			for i := 0; i < b.N; i++ {
				s := sink{counting: true}
				writeCoeffs(&s, &cdf, &cc, &bc, 64, 64, 0, 0, 0, txSz, spec.DCT_DCT, eob, levels, &scratch)
			}
		})
	}
}
