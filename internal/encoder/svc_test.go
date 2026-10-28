package encoder

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

// dropLayers removes frame OBUs whose temporal id exceeds maxTid.
func dropLayers(t *testing.T, tu []byte, maxTid int) []byte {
	t.Helper()
	var out []byte
	for p := 0; p < len(tu); {
		hdr := tu[p]
		pos := p + 1
		tid := 0
		if hdr&4 != 0 {
			tid = int(tu[pos] >> 5)
			pos++
		}
		v, n := uint64(0), 0
		for shift := 0; ; shift += 7 {
			b := tu[pos+n]
			v |= uint64(b&0x7f) << uint(shift)
			n++
			if b&0x80 == 0 {
				break
			}
		}
		end := pos + n + int(v)
		if tid <= maxTid {
			out = append(out, tu[p:end]...)
		}
		p = end
	}
	return out
}

func TestTemporalLayers(t *testing.T) {
	const w, h, n = 96, 64, 13
	for _, c := range []struct {
		mode, layers int
	}{{ScalabilityL1T2, 2}, {ScalabilityL1T3, 3}} {
		t.Run(fmt.Sprint("L1T", c.layers), func(t *testing.T) {
			var ref [][]byte
			for _, th := range []int{1, 4} {
				cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 100, Threads: th}
				cfg.Scalability = c.mode
				enc, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				var tus [][]byte
				var recons [][3][]uint16
				var tids []int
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
					tids = append(tids, enc.svc.tid(i))
				}
				if ref == nil {
					ref = tus
				} else {
					for i := range tus {
						if !bytes.Equal(ref[i], tus[i]) {
							t.Fatalf("threads %d: tu %d differs", th, i)
						}
					}
				}
				// operating point k decodes the layers below c.layers-k
				for op := 0; op < c.layers; op++ {
					maxTid := c.layers - 1 - op
					for _, extract := range []bool{false, true} {
						d := decoder.New(decoder.Options{OperatingPoint: op})
						if extract {
							d = decoder.New(decoder.Options{})
						}
						var got []*decoder.Frame
						for i, tu := range tus {
							if extract {
								tu = dropLayers(t, tu, maxTid)
							}
							if err := d.Decode(tu); err != nil {
								t.Fatalf("op %d tu %d: %v", op, i, err)
							}
							for _, o := range d.Outputs() {
								got = append(got, o.Frame)
							}
						}
						if err := d.Drain(); err != nil {
							t.Fatal(err)
						}
						for _, o := range d.Outputs() {
							got = append(got, o.Frame)
						}
						k := 0
						for i := 0; i < n; i++ {
							if tids[i] > maxTid {
								continue
							}
							if k >= len(got) {
								t.Fatalf("op %d extract %v: only %d frames", op, extract, len(got))
							}
							for p := 0; p < 3; p++ {
								_, pw, ph := enc.Recon(p)
								comparePlane(t, fmt.Sprintf("op %d frame %d", op, i), recons[i][p], pw, ph, got[k], p)
							}
							k++
						}
						if k != len(got) {
							t.Fatalf("op %d extract %v: %d frames, want %d", op, extract, len(got), k)
						}
					}
				}
			}
		})
	}
}

func TestSpatialLayers(t *testing.T) {
	const w, h, n = 128, 96, 9
	for _, c := range []struct {
		name   string
		mode   int
		sl, tl int
	}{{"L2T1", ScalabilityL2T1, 2, 1}, {"L2T2", ScalabilityL2T2, 2, 2}, {"L3T3", ScalabilityL3T3, 3, 3}} {
		t.Run(c.name, func(t *testing.T) {
			var ref []byte
			for _, th := range []int{1, 4} {
				cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 110, Threads: th, KeepRecon: true}
				cfg.Scalability = c.mode
				enc, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				var tus [][]byte
				var all []byte
				for i := 0; i < n; i++ {
					pk, err := enc.Encode(rcTestPicture(w, h, i), int64(i))
					if err != nil {
						t.Fatal(err)
					}
					for _, p := range pk {
						tus = append(tus, p.Data)
						all = append(all, p.Data...)
					}
				}
				if len(tus) != n {
					t.Fatalf("%d temporal units", len(tus))
				}
				recs := enc.ReconFrames() // n*sl frames, lowest layer first per TU
				if len(recs) != n*c.sl {
					t.Fatalf("%d recon frames", len(recs))
				}
				if ref == nil {
					ref = all
				} else if !bytes.Equal(ref, all) {
					t.Fatalf("threads %d: output differs", th)
				}
				op := 0
				for sMax := c.sl - 1; sMax >= 0; sMax-- {
					for tMax := c.tl - 1; tMax >= 0; tMax-- {
						for _, allLayers := range []bool{false, true} {
							d := decoder.New(decoder.Options{OperatingPoint: op, AllLayers: allLayers})
							var got []*decoder.Frame
							for i, tu := range tus {
								if err := d.Decode(tu); err != nil {
									t.Fatalf("op %d tu %d: %v", op, i, err)
								}
								for _, o := range d.Outputs() {
									got = append(got, o.Frame)
								}
							}
							d.Drain()
							for _, o := range d.Outputs() {
								got = append(got, o.Frame)
							}
							k := 0
							for i := 0; i < n; i++ {
								if enc.svc.tid(i) > tMax {
									continue
								}
								lo := sMax
								if allLayers {
									lo = 0
								}
								for s := lo; s <= sMax; s++ {
									if k >= len(got) {
										t.Fatalf("op %d all %v: only %d frames", op, allLayers, len(got))
									}
									f := got[k]
									r := recs[i*c.sl+s]
									for p := 0; p < 3; p++ {
										pw, ph := f.Width, f.Height
										if p > 0 {
											pw, ph = (pw+1)/2, (ph+1)/2
										}
										comparePlane(t, fmt.Sprintf("op %d tu %d layer %d", op, i, s), r[p], pw, ph, f, p)
									}
									if want := w >> uint(c.sl-1-s); f.Width != want {
										t.Fatalf("op %d layer %d: width %d, want %d", op, s, f.Width, want)
									}
									k++
								}
							}
							if k != len(got) {
								t.Fatalf("op %d all %v: %d frames, want %d", op, allLayers, len(got), k)
							}
						}
						op++
					}
				}
			}
		})
	}
}
