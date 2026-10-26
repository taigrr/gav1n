package encoder

import (
	"math"
	"math/rand"
	"testing"
)

// rcSim models coded size as bits ~ k * cplx / qstep^1.3.
type rcSim struct {
	rng    *rand.Rand
	pixels float64
}

func (s *rcSim) bytes(f rcFrame, q int) int {
	k := 0.35
	switch f.kind {
	case rcKey:
		k = 2.5
	case rcAltref, rcGolden:
		k = 0.9
	case rcLeaf:
		k = 0.2
	}
	noise := math.Max(0.3, 1+0.15*s.rng.NormFloat64())
	step := 4 * math.Exp(float64(q)*math.Log(457.0)/255.0)
	b := k * s.pixels * f.cplx / 40 * noise * 30 / math.Pow(step, 1.3)
	return max(int(b/8), 1)
}

func runRCSim(t *testing.T, mode, n, gop int) (*rateControl, float64) {
	cfg := &Config{Width: 640, Height: 360, BitDepth: 8, RateControl: mode, BitrateKbps: 800,
		FPSNum: 30, FPSDen: 1, KeyInt: 120, QIndex: 100, GopSize: gop,
		RCConfig: RCConfig{BufInitialMs: 5000}}
	rc := newRateControl(cfg)
	sim := &rcSim{rng: rand.New(rand.NewSource(1)), pixels: 640 * 360}
	var total float64
	for d := 0; d < n; {
		cplx := 40 * (1 + 0.5*math.Sin(float64(d)/15))
		var fs []rcFrame
		var shown []int
		var ext []rcFrame
		if gop <= 1 {
			kind := rcInter
			if d%cfg.KeyInt == 0 {
				kind = rcKey
			}
			fs = []rcFrame{{kind: kind, layer: 1, disp: d, cplx: cplx, lowDelay: true}}
			shown = []int{d}
			ext = rc.lowDelayExt(d)
		} else {
			if d%cfg.KeyInt == 0 {
				fs = append(fs, rcFrame{kind: rcKey, disp: d, cplx: cplx})
			}
			fs = append(fs, rcFrame{kind: rcAltref, layer: 0, disp: d + gop - 1, cplx: cplx})
			for i := 0; i < gop-1; i++ {
				fs = append(fs, rcFrame{kind: rcLeaf, layer: 3, disp: d + i, cplx: cplx})
			}
			for i := 0; i < gop; i++ {
				shown = append(shown, d+i)
			}
		}
		rc.beginGroup(fs, shown, ext)
		for i := range fs {
			q := rc.nextQ()
			if q < 1 || q > 255 {
				t.Fatalf("q %d", q)
			}
			b := sim.bytes(fs[i], q)
			for a := 0; ; a++ {
				nq, again := rc.observe(b, a)
				if !again {
					break
				}
				b = sim.bytes(fs[i], nq)
			}
			rc.finish(b, fs[i].kind != rcAltref)
			total += float64(b * 8)
		}
		if gop > 1 {
			rc.showExisting(2)
			total += 16
		}
		d += len(shown)
	}
	return rc, total / float64(n) / rc.avgBits
}

func TestRateControlSim(t *testing.T) {
	for _, c := range []struct {
		mode, n, gop int
	}{{RCVBR, 300, 1}, {RCVBR, 304, 16}, {RCCBR, 300, 1}, {RCVBR, 32, 16}} {
		rc, ratio := runRCSim(t, c.mode, c.n, c.gop)
		if math.Abs(ratio-1) > 0.05 {
			t.Errorf("mode %d gop %d n %d: rate ratio %.3f", c.mode, c.gop, c.n, ratio)
		}
		if c.mode == RCCBR && (rc.bufLevel < 0 || rc.bufLevel > rc.bufSize) {
			t.Errorf("CBR buffer %.0f out of [0,%.0f]", rc.bufLevel, rc.bufSize)
		}
	}
}

func TestRateControlQBounds(t *testing.T) {
	cfg := &Config{Width: 64, Height: 64, BitDepth: 8, RateControl: RCCRF, BitrateKbps: 1, QIndex: 120,
		RCConfig: RCConfig{MaxQIndex: 200}}
	rc := newRateControl(cfg)
	f := []rcFrame{{kind: rcInter, layer: 1, lowDelay: true}}
	rc.beginGroup(f, []int{0}, nil)
	if q := rc.nextQ(); q < 120 || q > 200 {
		t.Fatalf("CRF/max-q bounds violated: %d", q)
	}
	rc = newRateControl(&Config{Width: 64, Height: 64, BitDepth: 8, RateControl: RCCRF, QIndex: 120})
	rc.beginGroup(f, []int{0}, nil)
	if q := rc.nextQ(); q != 120 {
		t.Fatalf("CRF without bitrate must be constant q: %d", q)
	}
}

func TestFirstPassStatsRoundTrip(t *testing.T) {
	st := []fpStats{{intraErr: 1, codedErr: 2, pcntInter: 0.5}, {mvr: 3}}
	got, err := unmarshalStats(marshalStats(st))
	if err != nil || len(got) != 2 || got[0] != st[0] || got[1] != st[1] {
		t.Fatalf("round trip %v %v", got, err)
	}
	if _, err := unmarshalStats([]byte("junk")); err == nil {
		t.Fatal("expected error")
	}
}
