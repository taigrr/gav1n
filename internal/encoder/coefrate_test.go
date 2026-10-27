package encoder

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func randCoefCtx(rng *rand.Rand) *coefCtx {
	cc := &coefCtx{}
	cc.alloc(64, 64)
	for p := 0; p < 3; p++ {
		for _, s := range [][]uint8{cc.aboveLevel[p], cc.leftLevel[p]} {
			for i := range s {
				s[i] = uint8(rng.IntN(64))
			}
		}
		for _, s := range [][]uint8{cc.aboveDc[p], cc.leftDc[p]} {
			for i := range s {
				s[i] = uint8(rng.IntN(3))
			}
		}
	}
	return cc
}

func cloneCC(c *coefCtx) *coefCtx {
	n := &coefCtx{}
	for p := 0; p < 3; p++ {
		n.aboveLevel[p] = slices.Clone(c.aboveLevel[p])
		n.aboveDc[p] = slices.Clone(c.aboveDc[p])
		n.leftLevel[p] = slices.Clone(c.leftLevel[p])
		n.leftDc[p] = slices.Clone(c.leftDc[p])
	}
	return n
}

func equalCC(a, b *coefCtx) bool {
	for p := 0; p < 3; p++ {
		if !slices.Equal(a.aboveLevel[p], b.aboveLevel[p]) || !slices.Equal(a.aboveDc[p], b.aboveDc[p]) ||
			!slices.Equal(a.leftLevel[p], b.leftLevel[p]) || !slices.Equal(a.leftDc[p], b.leftDc[p]) {
			return false
		}
	}
	return true
}

type coefCase struct {
	plane, txSz, txType, x4, y4, maxX4, maxY4 int
	b                                         blockCtx
	dcQ, acQ                                  int
	coefs, levels                             []int32
	eob                                       int
	scan                                      []uint16
}

func randCoefCase(rng *rand.Rand) (coefCase, bool) {
	var c coefCase
	c.plane = rng.IntN(3)
	c.txSz = rng.IntN(spec.TX_SIZES_ALL)
	types := []int{spec.DCT_DCT, spec.ADST_DCT, spec.DCT_ADST, spec.ADST_ADST, spec.IDTX, spec.V_DCT, spec.H_DCT}
	c.txType = types[rng.IntN(len(types))]
	if spec.Tx_Size_Sqr_Up[c.txSz] > spec.TX_32X32 || (spec.Tx_Size_Sqr_Up[c.txSz] == spec.TX_32X32 && c.txType != spec.DCT_DCT && c.txType != spec.IDTX) {
		c.txType = spec.DCT_DCT
	}
	c.b = blockCtx{miSize: spec.BLOCK_64X64, planeSize: spec.BLOCK_64X64, planeSizeUV: spec.BLOCK_32X32,
		isInter: rng.IntN(2) == 0, yMode: rng.IntN(13), qIdx: 1 + rng.IntN(255)}
	if !c.b.isInter && (c.txType == spec.V_DCT || c.txType == spec.H_DCT) {
		c.txType = spec.DCT_DCT
	}
	c.x4, c.y4 = rng.IntN(16), rng.IntN(16)
	c.maxX4, c.maxY4 = 16+rng.IntN(20), 16+rng.IntN(20)
	n := min(int(spec.Tx_Width[c.txSz]), 32) * min(int(spec.Tx_Height[c.txSz]), 32)
	c.scan = scanFor(c.txSz, c.txType)
	c.dcQ, c.acQ = 8+rng.IntN(1500), 8+rng.IntN(1500)
	c.coefs = make([]int32, n)
	randCoefs(rng, c.coefs, c.acQ)
	c.levels = make([]int32, n)
	c.eob = quantize(c.levels, c.coefs, n, c.scan, c.txSz, c.dcQ, c.acQ, 64, 64)
	return c, c.eob > 0
}

func TestCoeffRateEquivalence(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	var cdf CDFContext
	cdf.InitNonCoeff()
	for it := 0; it < 20000; it++ {
		if it%500 == 0 {
			cdf.InitCoeff(rng.IntN(256))
		}
		c, _ := randCoefCase(rng)
		eob := c.eob
		if rng.IntN(5) == 0 {
			eob = 0
		}
		cc := randCoefCtx(rng)
		ref := cloneCC(cc)
		s := sink{counting: true}
		writeCoeffs(&s, &cdf, ref, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType, eob, c.levels, new([1024]uint8))
		got := cloneCC(cc)
		cost, cul, dc := coeffRate(&cdf, got, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType, eob, c.levels)
		if !equalCC(got, cc) {
			t.Fatal("coeffRate modified contexts")
		}
		setCoefCtx(got, c.plane, c.x4, c.y4, c.txSz, cul, dc)
		if cost != s.cost || !equalCC(got, ref) {
			t.Fatalf("it %d: cost %d vs %d (ctx equal %v)", it, cost, s.cost, equalCC(got, ref))
		}
	}
}

func TestOptimizeTxbRateEquivalence(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	fe := &frameEnc[uint8]{}
	fe.cdf.InitNonCoeff()
	for it := 0; it < 20000; it++ {
		if it%500 == 0 {
			fe.cdf.InitCoeff(rng.IntN(256))
			fe.coefCost.invalidate()
		}
		c, ok := randCoefCase(rng)
		if !ok {
			continue
		}
		fe.lambda = int64(1 + rng.IntN(200000))
		cc := randCoefCtx(rng)
		l1 := slices.Clone(c.levels)
		eob1 := fe.optimizeTxb(l1, c.coefs, c.scan, c.eob, c.txSz, c.txType, c.plane, c.dcQ, c.acQ)
		want, wcul, wdc := 0, 0, 0
		if eob1 > 0 {
			want, wcul, wdc = coeffRate(&fe.cdf, cc, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType, eob1, l1)
		}
		l2 := slices.Clone(c.levels)
		head, dcCdf := coeffRateHead(&fe.cdf, cc, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType)
		eob2, rate, cul, dc := fe.optimizeTxbRate(l2, c.coefs, c.scan, c.eob, c.txSz, c.txType, c.plane, c.dcQ, c.acQ, dcCdf)
		if eob1 != eob2 || !slices.Equal(l1, l2) || want != rate+head || wcul != cul || wdc != dc {
			t.Fatalf("it %d txSz %d type %d: eob %d/%d rate %d/%d cul %d/%d dc %d/%d", it, c.txSz, c.txType, eob1, eob2, want, rate+head, wcul, cul, wdc, dc)
		}
	}
}

func benchCases(b *testing.B) ([]coefCase, *frameEnc[uint8], *coefCtx) {
	rng := rand.New(rand.NewPCG(9, 10))
	fe := &frameEnc[uint8]{lambda: 20000}
	fe.cdf.InitNonCoeff()
	fe.cdf.InitCoeff(120)
	var cs []coefCase
	for len(cs) < 256 {
		if c, ok := randCoefCase(rng); ok {
			cs = append(cs, c)
		}
	}
	return cs, fe, randCoefCtx(rng)
}

func BenchmarkRDOQThenRate(b *testing.B) {
	cs, fe, cc := benchCases(b)
	lv := make([]int32, 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := &cs[i&255]
		l := lv[:len(c.levels)]
		copy(l, c.levels)
		eob := fe.optimizeTxb(l, c.coefs, c.scan, c.eob, c.txSz, c.txType, c.plane, c.dcQ, c.acQ)
		coeffRate(&fe.cdf, cc, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType, eob, l)
	}
}

func BenchmarkRDOQRateFused(b *testing.B) {
	cs, fe, cc := benchCases(b)
	lv := make([]int32, 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := &cs[i&255]
		l := lv[:len(c.levels)]
		copy(l, c.levels)
		_, dcCdf := coeffRateHead(&fe.cdf, cc, &c.b, c.maxX4, c.maxY4, c.plane, c.x4, c.y4, c.txSz, c.txType)
		fe.optimizeTxbRate(l, c.coefs, c.scan, c.eob, c.txSz, c.txType, c.plane, c.dcQ, c.acQ, dcCdf)
	}
}
