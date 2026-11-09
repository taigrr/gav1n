package encoder

import (
	"bytes"
	"fmt"
	"testing"
)

func TestRealtime(t *testing.T) {
	cases := []struct {
		speed, bd, subX, subY int
		rc                    int
		over                  string
	}{
		{5, 8, 1, 1, RCCQP, ""},
		{7, 8, 1, 1, RCCBR, ""},
		{8, 10, 1, 1, RCCQP, ""},
		{10, 8, 1, 1, RCCBR, ""},
		{8, 8, 1, 1, RCCQP, "varpart=1"},
		{10, 10, 1, 1, RCCBR, "varpart=1"},
		{9, 8, 1, 1, RCCQP, "varpart=1"},
	}
	for _, c := range cases {
		name := fmt.Sprintf("s%d/%dbit/%d%d/rc%d/%s", c.speed, c.bd, c.subX, c.subY, c.rc, c.over)
		t.Run(name, func(t *testing.T) {
			var outs [][]byte
			for _, th := range []int{1, 4} {
				cfg := Config{Width: 200, Height: 120, BitDepth: c.bd, SubX: c.subX, SubY: c.subY,
					Speed: 10, RTSpeed: c.speed, QIndex: 120, GopSize: 1, KeepRecon: true, Threads: th,
					RateControl: c.rc, BitrateKbps: 300, FPSNum: 30, FPSDen: 1}
				cfg.SpeedOverrides = c.over
				outs = append(outs, runAQCase(t, cfg, 8, th == 1))
			}
			if !bytes.Equal(outs[0], outs[1]) {
				t.Fatalf("threads 1 vs 4 differ: %d vs %d bytes", len(outs[0]), len(outs[1]))
			}
		})
	}
}

func TestRealtimeFilterModels(t *testing.T) {
	for _, bd := range []int{8, 10, 12} {
		for q := 0; q < 256; q++ {
			for _, key := range []bool{false, true} {
				if l := lfLevelFromQ(q, bd, key); l < 0 || l > 63 {
					t.Fatalf("lf level %d at q %d bd %d", l, q, bd)
				}
				y, uv := cdefFromQ(q, bd, key)
				for _, s := range [][2]int{y, uv} {
					if s[0] < 0 || s[0] > 15 || (s[1] != 0 && s[1] != 1 && s[1] != 2 && s[1] != 4) {
						t.Fatalf("cdef strength %v at q %d bd %d", s, q, bd)
					}
				}
			}
		}
	}
}
