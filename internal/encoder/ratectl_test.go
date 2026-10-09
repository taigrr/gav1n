package encoder

import (
	"math"
	"math/rand"
	"testing"
)

type rcSim struct {
	rng    *rand.Rand
	pixels float64
}

func (s *rcSim) bytes(kind rcFrameKind, q int, cplx float64) int {
	k := 0.35
	switch kind {
	case rcKey:
		k = 2.2
	case rcAltref, rcGolden:
		k = 0.8
	case rcLeaf:
		k = 0.25
	}
	noise := 1 + 0.15*s.rng.NormFloat64()
	if noise < 0.3 {
		noise = 0.3
	}
	b := k * s.pixels * cplx * noise * 6 / qstepOf(q)
	return max(int(b), 1)
}

func rcGOP(i, keyInt int) (rcFrameKind, int) {
	if i%keyInt == 0 {
		return rcKey, 0
	}
	switch i % 4 {
	case 0:
		return rcAltref, 0
	case 2:
		return rcInter, 2
	default:
		return rcLeaf, 3
	}
}

func runRC(t *testing.T, mode int, n int) (*rateControl, float64, float64, float64) {
	cfg := &Config{Width: 640, Height: 360, RateControl: mode, BitrateKbps: 800,
		FPSNum: 30, FPSDen: 1, KeyInt: 120, QIndex: 100}
	rc := newRateControl(cfg)
	sim := &rcSim{rng: rand.New(rand.NewSource(1)), pixels: 640 * 360}
	var total float64
	minBuf, maxBuf := math.Inf(1), math.Inf(-1)
	for i := 0; i < n; i++ {
		kind, layer := rcGOP(i, cfg.KeyInt)
		cplx := 1 + 0.3*math.Sin(float64(i)/20)
		q := rc.frameQ(kind, layer, cplx)
		if q < 0 || q > 255 {
			t.Fatalf("q out of range %d", q)
		}
		b := sim.bytes(kind, q, cplx)
		rc.update(kind, q, b, true)
		total += float64(b * 8)
		if i > 30 {
			minBuf = math.Min(minBuf, rc.buffer)
			maxBuf = math.Max(maxBuf, rc.buffer)
		}
	}
	return rc, total / float64(n) / rc.frameBits, minBuf, maxBuf
}

func TestRateControlVBRConverges(t *testing.T) {
	_, ratio, _, _ := runRC(t, RCVBR, 300)
	if math.Abs(ratio-1) > 0.05 {
		t.Fatalf("VBR rate ratio %.3f", ratio)
	}
}

func TestRateControlCBRBuffer(t *testing.T) {
	rc, ratio, lo, hi := runRC(t, RCCBR, 300)
	if math.Abs(ratio-1) > 0.05 {
		t.Fatalf("CBR rate ratio %.3f", ratio)
	}
	if lo < -rc.bufSize*0.5 || hi > rc.bufSize {
		t.Fatalf("CBR buffer out of bounds [%.0f, %.0f] size %.0f", lo, hi, rc.bufSize)
	}
}

func TestRateControlCQPStable(t *testing.T) {
	rc := newRateControl(&Config{Width: 64, Height: 64, RateControl: RCCQP, QIndex: 120})
	key := rc.frameQ(rcKey, 0, 0)
	alt := rc.frameQ(rcAltref, 0, 0)
	l1 := rc.frameQ(rcInter, 1, 0)
	l3 := rc.frameQ(rcLeaf, 3, 0)
	if !(key < alt && alt < l1 && l1 <= 120 && l3 > l1) {
		t.Fatalf("offsets key=%d alt=%d l1=%d l3=%d", key, alt, l1, l3)
	}
	for i := 0; i < 10; i++ {
		rc.update(rcKey, key, 1000*i, true)
		if rc.frameQ(rcKey, 0, 0) != key || rc.frameQ(rcLeaf, 3, 0) != l3 {
			t.Fatal("CQP not stable")
		}
	}
	if newRateControl(&Config{Width: 8, Height: 8, QIndex: 0}).frameQ(rcLeaf, 4, 0) != 0 {
		t.Fatal("lossless base must stay 0")
	}
	for _, b := range []int{1, 255} {
		r := newRateControl(&Config{Width: 8, Height: 8, RateControl: RCCRF, QIndex: b})
		for k := rcKey; k < rcNumKinds; k++ {
			for l := 0; l <= 4; l++ {
				if q := r.frameQ(k, l, 2); q < 1 || q > 255 {
					t.Fatalf("q %d", q)
				}
			}
		}
	}
}
