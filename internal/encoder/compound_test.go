package encoder

import (
	"bytes"
	"fmt"
	"testing"
)

// TestCompoundTypes exercises wedge / diffwtd / distance compound and
// inter-intra prediction (speeds that enable their search) and checks the
// recon against our decoder and aomdec/dav1d.
func TestCompoundTypes(t *testing.T) {
	cases := []struct{ w, h, bd, sx, sy, q, speed, n, gop int }{
		{96, 72, 8, 1, 1, 80, 4, 9, 4},
		{64, 64, 10, 1, 1, 100, 2, 7, 4},
		{48, 40, 8, 0, 0, 120, 5, 7, 4},
		{72, 56, 10, 0, 0, 90, 6, 7, 4},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_bd%d_%d%d_s%d", c.w, c.h, c.bd, c.sx, c.sy, c.speed), func(t *testing.T) {
			runGopCase(t, c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed, c.n, c.gop, 0)
		})
	}
}

func forceCompHook(blk blockInfo) compInfo {
	h := uint(blk.miRow*7 + blk.miCol*13 + blk.miRow/2 + blk.miCol/4)
	switch {
	case blk.refFrame[1] > 0:
		h += uint(blk.mv[0][0]+blk.mv[0][1]+blk.mv[1][0]) & 15
		ci := compInfo{typ: uint8(h % 4), maskType: uint8(h / 4 % 2)}
		if ci.typ == cmpWedge {
			if wedgeOK(blk.miSize) {
				ci.wedgeIndex, ci.wedgeSign = uint8(h/2%16), uint8(h/3%2)
			} else {
				ci.typ = cmpDiffwtd
			}
		}
		blk.cmp = ci
	case interIntraAllowed(blk.miSize) && h%3 != 0:
		blk.cmp = compInfo{ii: true, iiMode: uint8(h / 3 % 4), iiWedge: h%5 < 2, wedgeIndex: uint8(h / 5 % 16)}
	}
	return blk.cmp
}

func TestCompoundTypesForced(t *testing.T) {
	testForceComp = forceCompHook
	defer func() { testForceComp = nil }()
	cases := []struct{ w, h, bd, sx, sy, q, speed, n, gop int }{
		{96, 72, 8, 1, 1, 80, 4, 9, 4},
		{64, 64, 10, 1, 1, 100, 6, 7, 4},
		{48, 40, 8, 0, 0, 120, 5, 7, 4},
		{72, 56, 10, 0, 0, 90, 6, 7, 4},
		{77, 53, 8, 1, 1, 60, 3, 5, 4},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_bd%d_%d%d_s%d", c.w, c.h, c.bd, c.sx, c.sy, c.speed), func(t *testing.T) {
			runGopCase(t, c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed, c.n, c.gop, 0)
		})
	}
}

func TestCompoundDeterministic(t *testing.T) {
	w, h := 160, 128
	base := synthPicture(w, h, 8, 1, 1, false, 5)
	for _, force := range []bool{false, true} {
		if force {
			testForceComp = forceCompHook
		}
		var outs [][]byte
		for _, th := range []int{1, 4} {
			enc, err := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 4, QIndex: 90,
				GopSize: 4, Threads: th})
			if err != nil {
				t.Fatal(err)
			}
			var all []byte
			for i := 0; i < 5; i++ {
				tp := shiftedPicture(base, i, 2*i)
				pks, _ := enc.Encode(&tp.pic, int64(i))
				for _, pk := range pks {
					all = append(all, pk.Data...)
				}
			}
			pks, _ := enc.Flush()
			for _, pk := range pks {
				all = append(all, pk.Data...)
			}
			outs = append(outs, all)
		}
		testForceComp = nil
		if !bytes.Equal(outs[0], outs[1]) {
			t.Fatalf("force=%v: threads 1 vs 4 differ (%d vs %d bytes)", force, len(outs[0]), len(outs[1]))
		}
	}
}
