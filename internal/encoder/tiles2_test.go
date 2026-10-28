package encoder

import (
	"fmt"
	"testing"
)

func TestNonUniformTilesAndGroups(t *testing.T) {
	const w, h, n = 352, 288, 4
	for _, c := range []struct {
		ws, hs  []int
		log2    int
		groups  int
		threads int
	}{
		{[]int{1, 3, 2}, []int{2, 1}, 0, 0, 1},
		{[]int{2}, []int{1, 4}, 0, 3, 4},
		{nil, []int{3}, 0, 2, 1},
		{nil, nil, 1, 4, 4},
		{[]int{1}, []int{1}, 0, 30, 4},
	} {
		t.Run(fmt.Sprint(c.ws, c.hs, c.log2, c.groups), func(t *testing.T) {
			cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 9, QIndex: 120, Threads: c.threads,
				TileColsLog2: c.log2, TileRowsLog2: c.log2, TileWidthsSB: c.ws, TileHeightsSB: c.hs, TileGroups: c.groups}
			enc, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var tus [][]byte
			var recons [][3][]uint16
			for i := 0; i < n; i++ {
				tu, err := enc.EncodeFrame(rcTestPicture(w, h, i))
				if err != nil {
					t.Fatal(err)
				}
				tus = append(tus, tu)
				var rp [3][]uint16
				for p := 0; p < 3; p++ {
					rp[p], _, _ = enc.Recon(p)
				}
				recons = append(recons, rp)
			}
			if c.groups > 1 {
				tg := 0
				for p := 0; p < len(tus[1]); {
					hdr := tus[1][p]
					v, k := uint64(0), 0
					for shift := 0; ; shift += 7 {
						b := tus[1][p+1+k]
						v |= uint64(b&0x7f) << uint(shift)
						k++
						if b&0x80 == 0 {
							break
						}
					}
					if int(hdr>>3)&15 == obuTileGroup {
						tg++
					}
					p += 1 + k + int(v)
				}
				if tg < 2 {
					t.Fatalf("%d tile group OBUs", tg)
				}
			}
			dec := decodeOurs(t, tus)
			if len(dec) != n {
				t.Fatalf("%d frames", len(dec))
			}
			for i := range dec {
				for p := 0; p < 3; p++ {
					_, pw, ph := enc.Recon(p)
					comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
				}
			}
		})
	}
}
