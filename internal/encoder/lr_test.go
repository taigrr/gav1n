package encoder

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n/internal/spec"
)

func TestLoopRestoration(t *testing.T) {
	cases := []struct {
		bd, subX, subY int
		mono           bool
		speed, w, h    int
		tiles          int
		superres       int
	}{
		{8, 1, 1, false, 2, 200, 136, 0, 0},
		{8, 1, 1, false, 5, 136, 100, 0, 0},
		{10, 1, 1, false, 4, 136, 100, 0, 0},
		{12, 0, 0, false, 2, 120, 72, 0, 0},
		{8, 0, 0, false, 5, 136, 100, 0, 0},
		{10, 1, 0, false, 5, 136, 100, 0, 0},
		{8, 1, 1, true, 3, 136, 100, 0, 0},
		{8, 1, 1, false, 4, 520, 300, 1, 0},
		{8, 1, 1, false, 2, 200, 136, 0, 12},
		{10, 1, 1, false, 4, 264, 136, 0, 14},
		{8, 0, 0, false, 4, 200, 136, 1, 10},
		{8, 1, 1, false, 4, 264, 136, 0, 16},
	}
	for ci, tc := range cases {
		force := []int{spec.RESTORE_NONE, spec.RESTORE_WIENER, spec.RESTORE_SGRPROJ, spec.RESTORE_SWITCHABLE}[ci%4]
		t.Run(fmt.Sprintf("bd%d_ss%d%d_m%v_s%d_f%d_sr%d", tc.bd, tc.subX, tc.subY, tc.mono, tc.speed, force, tc.superres), func(t *testing.T) {
			lrForceType = force
			defer func() { lrForceType = spec.RESTORE_NONE }()
			planes := 3
			if tc.mono {
				planes = 1
			}
			base := synthPicture(tc.w, tc.h, tc.bd, tc.subX, tc.subY, tc.mono, 7)
			before := lrFramesUsed.Load()
			var outs [][]byte
			for _, threads := range []int{1, 4} {
				enc, err := New(Config{Width: tc.w, Height: tc.h, BitDepth: tc.bd, SubX: tc.subX, SubY: tc.subY,
					Mono: tc.mono, Speed: tc.speed, QIndex: 160, GopSize: 4, KeepRecon: true, Threads: threads,
					TileColsLog2: tc.tiles, TileRowsLog2: tc.tiles, KeyInt: 2,
					ToolConfig: ToolConfig{SuperresMode: b2i(tc.superres != 0), SuperresDenom: tc.superres}})
				if err != nil {
					t.Fatal(err)
				}
				var tus [][]byte
				for i := range 5 {
					tp := shiftedPicture(base, i, i)
					pks, err := enc.Encode(&tp.pic, int64(i))
					if err != nil {
						t.Fatal(err)
					}
					for _, pk := range pks {
						tus = append(tus, pk.Data)
					}
				}
				pks, _ := enc.Flush()
				for _, pk := range pks {
					tus = append(tus, pk.Data)
				}
				recons := enc.ReconFrames()
				dec := decodeOurs(t, tus)
				if len(dec) != 5 {
					t.Fatalf("decoded %d", len(dec))
				}
				var raw bytes.Buffer
				for i := range dec {
					for p := range planes {
						_, pw, ph := enc.Recon(p)
						comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
						for _, v := range recons[i][p][:pw*ph] {
							if tc.bd == 8 {
								raw.WriteByte(byte(v))
							} else {
								raw.WriteByte(byte(v))
								raw.WriteByte(byte(v >> 8))
							}
						}
					}
				}
				if threads == 1 && !tc.mono {
					path := filepath.Join(t.TempDir(), "out.ivf")
					writeIVF(t, path, tc.w, tc.h, tus)
					checkExternal(t, path, raw.Bytes(), false)
				}
				var all []byte
				for _, tu := range tus {
					all = append(all, tu...)
				}
				outs = append(outs, all)
			}
			if !bytes.Equal(outs[0], outs[1]) {
				t.Fatal("output depends on thread count")
			}
			if force != spec.RESTORE_NONE && lrFramesUsed.Load() == before {
				t.Fatal("loop restoration never selected")
			}
		})
	}
}
