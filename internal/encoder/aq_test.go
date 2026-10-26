package encoder

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
)

func TestNegInterleaveRoundTrip(t *testing.T) {
	deint := func(diff, ref, mx int) int {
		if ref == 0 {
			return diff
		}
		if ref >= mx-1 {
			return mx - diff - 1
		}
		if 2*ref < mx {
			if diff <= 2*ref {
				if diff&1 != 0 {
					return ref + ((diff + 1) >> 1)
				}
				return ref - (diff >> 1)
			}
			return diff
		}
		if diff <= 2*(mx-ref-1) {
			if diff&1 != 0 {
				return ref + ((diff + 1) >> 1)
			}
			return ref - (diff >> 1)
		}
		return mx - (diff + 1)
	}
	for mx := 1; mx <= 8; mx++ {
		for ref := 0; ref < mx; ref++ {
			for x := 0; x < mx; x++ {
				if d := negInterleave(x, ref, mx); d < 0 || d >= mx || deint(d, ref, mx) != x {
					t.Fatalf("x %d ref %d max %d -> %d", x, ref, mx, d)
				}
			}
		}
	}
}

func runAQCase(t *testing.T, cfg Config, frames int, external bool) []byte {
	t.Helper()
	w, h := cfg.Width, cfg.Height
	base := synthPicture(w, h, cfg.BitDepth, 1, 1, false, uint64(cfg.AQMode+7))
	enc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	var tus [][]byte
	for i := 0; i < frames; i++ {
		tp := shiftedPicture(base, i, i/2)
		pks, err := enc.Encode(&tp.pic, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		for _, pk := range pks {
			all = append(all, pk.Data...)
			tus = append(tus, pk.Data)
		}
	}
	pks, _ := enc.Flush()
	for _, pk := range pks {
		all = append(all, pk.Data...)
		tus = append(tus, pk.Data)
	}
	recons := enc.ReconFrames()
	dec := decodeOurs(t, tus)
	if len(dec) != frames {
		t.Fatalf("decoded %d frames", len(dec))
	}
	var raw bytes.Buffer
	for i := range dec {
		for p := 0; p < 3; p++ {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
			for _, v := range recons[i][p] {
				raw.WriteByte(byte(v))
				if cfg.BitDepth > 8 {
					raw.WriteByte(byte(v >> 8))
				}
			}
		}
	}
	if external {
		path := filepath.Join(t.TempDir(), "aq.ivf")
		writeIVF(t, path, w, h, tus)
		checkExternal(t, path, raw.Bytes(), false)
	}
	return all
}

func TestAQModes(t *testing.T) {
	modes := []struct {
		name string
		mode int
		dlf  int
		qm   bool
		rc   int
	}{
		{"seg", aqTestSeg, 0, false, RCCQP},
		{"lossless", aqTestLossless, 0, false, RCCQP},
		{"features", aqTestFeatures, 0, false, RCCQP},
		{"delta", aqTestDelta, 0, false, RCCQP},
		{"variance", AQVariance, 0, false, RCCQP},
		{"complexity", AQComplexity, 0, false, RCCQP},
		{"cyclic", AQCyclic, 0, false, RCCQP},
		{"deltaq", AQDeltaQ, 2, false, RCCQP},
		{"qm", AQNone, 0, true, RCCQP},
	}
	for _, m := range modes {
		for _, bd := range []int{8, 10} {
			t.Run(fmt.Sprintf("%s/%dbit", m.name, bd), func(t *testing.T) {
				var outs [][]byte
				for _, th := range []int{1, 4} {
					cfg := Config{Width: 136, Height: 100, BitDepth: bd, SubX: 1, SubY: 1, Speed: 8, QIndex: 110,
						GopSize: 4, KeepRecon: true, Threads: th, AQMode: m.mode, DeltaLF: m.dlf, QM: m.qm}
					outs = append(outs, runAQCase(t, cfg, 6, th == 1))
				}
				if !bytes.Equal(outs[0], outs[1]) {
					t.Fatalf("threads 1 vs 4 differ: %d vs %d bytes", len(outs[0]), len(outs[1]))
				}
			})
		}
	}
}
