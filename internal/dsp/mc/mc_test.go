package mc

import (
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

var bitDepths = []int{8, 10, 12}

var blockSizes = []int{2, 4, 8, 16, 32, 64, 128}

type refPlane[P pixel.Pixel] struct {
	pix          []P
	stride       int
	lastX, lastY int
	rows         [][]int
}

func newRefPlane[P pixel.Pixel](rng *rand.Rand, w, h, bitDepth int) refPlane[P] {
	stride := w + rng.IntN(5)
	p := refPlane[P]{pix: make([]P, stride*h), stride: stride, lastX: w - 1, lastY: h - 1, rows: make([][]int, h)}
	maxv := 1 << bitDepth
	smooth := rng.IntN(2) == 0
	for y := range h {
		p.rows[y] = make([]int, w)
		for x := range w {
			v := rng.IntN(maxv)
			if smooth {
				v = ((x*7 + y*13) * maxv / 300) % maxv
				if rng.IntN(8) == 0 {
					v = rng.IntN(maxv)
				}
			}
			p.pix[y*stride+x] = P(v)
			p.rows[y][x] = v
		}
	}
	return p
}

func depthsFor[P pixel.Pixel]() []int {
	var z P
	if ^z == 0xff {
		return []int{8}
	}
	return []int{8, 10, 12}
}

func toRounding(r refRounding) Rounding {
	return Rounding{Round0: r.InterRound0, Round1: r.InterRound1, PostRound: r.InterPostRound}
}

func TestRoundingVars(t *testing.T) {
	for _, bd := range bitDepths {
		for _, c := range []bool{false, true} {
			if got, want := RoundingVars(bd, c), toRounding(refRoundingVars(bd, c)); got != want {
				t.Fatalf("bd=%d compound=%v: got %+v want %+v", bd, c, got, want)
			}
		}
	}
}

func comparePred(t *testing.T, ctx string, got []int32, stride int, want [][]int) {
	t.Helper()
	for r := range want {
		for c := range want[r] {
			if int(got[r*stride+c]) != want[r][c] {
				t.Fatalf("%s: mismatch at (%d,%d): got %d want %d", ctx, r, c, got[r*stride+c], want[r][c])
			}
		}
	}
}

func testBlockInterPred[P pixel.Pixel](t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 1))
	dst := make([]int32, MaxBlock*(MaxBlock+3))
	for _, bd := range depthsFor[P]() {
		for _, compound := range []bool{false, true} {
			rr := refRoundingVars(bd, compound)
			for _, w := range blockSizes {
				for _, h := range blockSizes {
					for iter := range 3 {
						ref := newRefPlane[P](rng, 8+rng.IntN(220), 8+rng.IntN(220), bd)
						fx, fy := rng.IntN(4), rng.IntN(4)
						x := rng.IntN((ref.lastX+40)<<10) - 20<<10
						y := rng.IntN((ref.lastY+40)<<10) - 20<<10
						xStep, yStep := scaleOne, scaleOne
						if iter == 2 {
							xStep = 512 + rng.IntN(1537)
							yStep = 512 + rng.IntN(1537)
						}
						if iter == 1 && rng.IntN(2) == 0 {
							x &^= 1023
						}
						if iter == 1 && rng.IntN(2) == 0 {
							y &^= 1023
						}
						stride := w + rng.IntN(3)
						BlockInterPred(dst, stride, ref.pix, ref.stride, ref.lastX, ref.lastY, x, y, xStep, yStep, w, h, fx, fy, toRounding(rr))
						want := refBlockInterPred(ref.rows, ref.lastX, ref.lastY, x, y, xStep, yStep, w, h, [2]int{fy, fx}, rr)
						comparePred(t, "inter", dst, stride, want)
						if !compound {
							px := make([]P, stride*h)
							PredictSingle(px, stride, ref.pix, ref.stride, ref.lastX, ref.lastY, x, y, xStep, yStep, w, h, fx, fy, bd, toRounding(rr))
							for r := range h {
								for c := range w {
									if int(px[r*stride+c]) != refClip1(want[r][c], bd) {
										t.Fatalf("PredictSingle mismatch at (%d,%d)", r, c)
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestBlockInterPred(t *testing.T) {
	t.Run("u8", func(t *testing.T) { testBlockInterPred[uint8](t, 1) })
	t.Run("u16", func(t *testing.T) { testBlockInterPred[uint16](t, 2) })
}

func TestBlockInterPredAllPhases(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 3))
	dst := make([]int32, 16*16)
	for _, bd := range bitDepths {
		ref := newRefPlane[uint16](rng, 40, 40, bd)
		for _, compound := range []bool{false, true} {
			rr := refRoundingVars(bd, compound)
			for _, sz := range []int{4, 8, 16} {
				for fx := range 4 {
					for fy := range 4 {
						for px := range 16 {
							for py := range 16 {
								x := (10 << 10) + px<<6
								y := (12 << 10) + py<<6
								BlockInterPred(dst, sz, ref.pix, ref.stride, ref.lastX, ref.lastY, x, y, scaleOne, scaleOne, sz, sz, fx, fy, toRounding(rr))
								want := refBlockInterPred(ref.rows, ref.lastX, ref.lastY, x, y, scaleOne, scaleOne, sz, sz, [2]int{fy, fx}, rr)
								comparePred(t, "phase", dst, sz, want)
							}
						}
					}
				}
			}
		}
	}
}

func TestScaleMV(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	for range 20000 {
		fw := 16 + rng.IntN(4000)
		fh := 16 + rng.IntN(4000)
		rw := clampInt(fw/2+rng.IntN(fw*2), (fw+1)/2, 16*fw)
		rh := clampInt(fh/2+rng.IntN(fh*2), (fh+1)/2, 16*fh)
		if rng.IntN(3) == 0 {
			rw, rh = fw, fh
		}
		subX, subY := rng.IntN(2), rng.IntN(2)
		x, y := rng.IntN(fw>>subX), rng.IntN(fh>>subY)
		mv := [2]int{rng.IntN(1<<15) - 1<<14, rng.IntN(1<<15) - 1<<14}
		a, b, c, d := ScaleMV(x, y, mv[0], mv[1], subX, subY, fw, fh, rw, rh)
		ea, eb, ec, ed := refScaleMV(x, y, mv, subX, subY, fw, fh, rw, rh)
		if a != ea || b != eb || c != ec || d != ed {
			t.Fatalf("ScaleMV mismatch: got %d %d %d %d want %d %d %d %d", a, b, c, d, ea, eb, ec, ed)
		}
	}
}

func randWarpParams(rng *rand.Rand, spread int) [6]int {
	var p [6]int
	p[0] = rng.IntN(1<<22) - 1<<21
	p[1] = rng.IntN(1<<22) - 1<<21
	p[2] = 1<<16 + rng.IntN(2*spread+1) - spread
	p[3] = rng.IntN(2*spread+1) - spread
	p[4] = rng.IntN(2*spread+1) - spread
	p[5] = 1<<16 + rng.IntN(2*spread+1) - spread
	return p
}

func TestSetupShear(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	for i := range 200000 {
		p := randWarpParams(rng, []int{2000, 8000, 30000}[i%3])
		if p[2] == 0 {
			continue
		}
		s, ok := SetupShear(&p)
		wok, a, b, g, d := refSetupShear(p)
		if ok != wok || s != (Shear{a, b, g, d}) {
			t.Fatalf("SetupShear(%v): got %v %+v want %v %d %d %d %d", p, ok, s, wok, a, b, g, d)
		}
	}
	for range 100000 {
		d := rng.Int64N(1<<40) - 1<<39
		if d == 0 {
			continue
		}
		s, f := ResolveDivisor(d)
		es, ef := refResolveDivisor(int(d))
		if s != es || int(f) != ef {
			t.Fatalf("ResolveDivisor(%d)", d)
		}
	}
}

func TestWarpEstimation(t *testing.T) {
	rng := rand.New(rand.NewPCG(6, 6))
	for range 100000 {
		bsize := rng.IntN(spec.BLOCK_SIZES)
		w4 := int(spec.Num_4x4_Blocks_Wide[bsize])
		h4 := int(spec.Num_4x4_Blocks_High[bsize])
		miRow, miCol := rng.IntN(500), rng.IntN(500)
		mv := [2]int{rng.IntN(2048) - 1024, rng.IntN(2048) - 1024}
		n := 1 + rng.IntN(8)
		cands := make([][4]int, n)
		midY := (miRow*4 + h4*2 - 1) * 8
		midX := (miCol*4 + w4*2 - 1) * 8
		for i := range cands {
			sy := midY + rng.IntN(1024) - 512
			sx := midX + rng.IntN(1024) - 512
			jit := 300
			cands[i] = [4]int{sy, sx, sy + mv[0] + rng.IntN(jit) - jit/2, sx + mv[1] + rng.IntN(jit) - jit/2}
		}
		p, ok := WarpEstimation(cands, mv[0], mv[1], miRow, miCol, w4, h4)
		ep, eok := refWarpEstimation(cands, mv, miRow, miCol, w4, h4)
		if ok != eok || (ok && p != ep) {
			t.Fatalf("WarpEstimation: got %v %v want %v %v", p, ok, ep, eok)
		}
	}
}

func testBlockWarp[P pixel.Pixel](t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 7))
	dst := make([]int32, MaxBlock*MaxBlock)
	sizes := []int{8, 16, 32, 64, 128}
	for _, bd := range depthsFor[P]() {
		for _, compound := range []bool{false, true} {
			rr := refRoundingVars(bd, compound)
			for _, w := range sizes {
				for _, h := range sizes {
					for range 3 {
						ref := newRefPlane[P](rng, 16+rng.IntN(300), 16+rng.IntN(300), bd)
						var p [6]int
						for {
							p = randWarpParams(rng, 6000)
							p[0] = rng.IntN((ref.lastX+64)<<16) - 32<<16
							p[1] = rng.IntN((ref.lastY+64)<<16) - 32<<16
							if _, ok := SetupShear(&p); ok {
								break
							}
						}
						subX, subY := rng.IntN(2), rng.IntN(2)
						x := rng.IntN(ref.lastX + 1)
						y := rng.IntN(ref.lastY + 1)
						BlockWarp(dst, w, ref.pix, ref.stride, ref.lastX, ref.lastY, &p, x, y, w, h, subX, subY, toRounding(rr))
						want := make([][]int, h)
						for i := range want {
							want[i] = make([]int, w)
						}
						for i8 := 0; i8 <= (h-1)>>3; i8++ {
							for j8 := 0; j8 <= (w-1)>>3; j8++ {
								refBlockWarp(want, ref.rows, ref.lastX, ref.lastY, p, x, y, i8, j8, w, h, subX, subY, rr)
							}
						}
						comparePred(t, "warp", dst, w, want)
					}
				}
			}
		}
	}
}

func TestBlockWarp(t *testing.T) {
	t.Run("u8", func(t *testing.T) { testBlockWarp[uint8](t, 8) })
	t.Run("u16", func(t *testing.T) { testBlockWarp[uint16](t, 9) })
	t.Run("u16-10", func(t *testing.T) { testBlockWarp[uint16](t, 10) })
	t.Run("u16-12", func(t *testing.T) { testBlockWarp[uint16](t, 12) })
}

func TestWedgeMasks(t *testing.T) {
	want := refInitWedgeMasks()
	for bsize := range spec.BLOCK_SIZES {
		w := 4 * int(spec.Num_4x4_Blocks_Wide[bsize])
		for sign := range 2 {
			for idx := range spec.WEDGE_TYPES {
				got := WedgeMask(bsize, sign, idx)
				exp := want[bsize][sign][idx]
				if (got == nil) != (exp == nil) {
					t.Fatalf("bsize %d: nil mismatch", bsize)
				}
				for i := range exp {
					for j := range exp[i] {
						if int(got[i*w+j]) != exp[i][j] {
							t.Fatalf("wedge bsize=%d sign=%d idx=%d (%d,%d)", bsize, sign, idx, i, j)
						}
					}
				}
			}
		}
	}
}

func randPreds(rng *rand.Rand, w, h, stride, bd int, rr refRounding) ([]int32, [][]int) {
	top := (1 << bd) << rr.InterPostRound
	flat := make([]int32, stride*h)
	rows := make([][]int, h)
	for i := range h {
		rows[i] = make([]int, w)
		for j := range w {
			v := rng.IntN(top+top/4) - top/8
			flat[i*stride+j] = int32(v)
			rows[i][j] = v
		}
	}
	return flat, rows
}

func TestMasks(t *testing.T) {
	rng := rand.New(rand.NewPCG(10, 10))
	mask := make([]uint8, MaxBlock*MaxBlock)
	for _, bd := range bitDepths {
		rr := refRoundingVars(bd, true)
		for _, w := range blockSizes {
			for _, h := range blockSizes {
				p0, r0 := randPreds(rng, w, h, w, bd, rr)
				p1, r1 := randPreds(rng, w, h, w, bd, rr)
				for _, mt := range []bool{false, true} {
					DiffWeightMask(mask, w, p0, p1, w, w, h, mt, bd, toRounding(rr))
					want := refDiffWeightMask([2][][]int{r0, r1}, w, h, mt, bd, rr)
					for i := range h {
						for j := range w {
							if int(mask[i*w+j]) != want[i][j] {
								t.Fatalf("diffwtd mismatch")
							}
						}
					}
				}
			}
		}
	}
	for _, w := range []int{4, 8, 16, 32, 64} {
		for _, h := range []int{4, 8, 16, 32, 64} {
			for mode := range 4 {
				InterIntraMask(mask, w, w, h, mode)
				want := refIIMask(w, h, mode)
				for i := range h {
					for j := range w {
						if int(mask[i*w+j]) != want[i][j] {
							t.Fatalf("ii mask mismatch")
						}
					}
				}
			}
		}
	}
	for d0 := -40; d0 <= 40; d0++ {
		for d1 := -40; d1 <= 40; d1++ {
			ad0, ad1 := refAbs(d0), refAbs(d1)
			f, b := DistanceWeights(ad0, ad1)
			ef, eb := refDistanceWeights([2]int{d0, d1})
			if f != ef || b != eb {
				t.Fatalf("DistanceWeights(%d,%d)", d0, d1)
			}
		}
	}
}

func testBlends[P pixel.Pixel](t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 11))
	dst := make([]P, (MaxBlock+1)*MaxBlock)
	mask := make([]uint8, MaxBlock*MaxBlock)
	for _, bd := range depthsFor[P]() {
		maxv := 1 << bd
		for _, w := range blockSizes {
			for _, h := range blockSizes {
				stride := w + 1
				check := func(name string, want [][]int) {
					t.Helper()
					for i := range want {
						for j := range want[i] {
							if int(dst[i*stride+j]) != want[i][j] {
								t.Fatalf("%s bd=%d %dx%d mismatch at (%d,%d): got %d want %d", name, bd, w, h, i, j, dst[i*stride+j], want[i][j])
							}
						}
					}
				}
				single := refRoundingVars(bd, false)
				s0, sr := randPreds(rng, w, h, w, bd, single)
				Put(dst, stride, s0, w, w, h, bd)
				want := make([][]int, h)
				for i := range want {
					want[i] = make([]int, w)
					for j := range want[i] {
						want[i][j] = refClip1(sr[i][j], bd)
					}
				}
				check("put", want)

				rr := refRoundingVars(bd, true)
				p0, r0 := randPreds(rng, w, h, w, bd, rr)
				p1, r1 := randPreds(rng, w, h, w, bd, rr)
				Avg(dst, stride, p0, p1, w, w, h, bd, toRounding(rr))
				for i := range want {
					for j := range want[i] {
						want[i][j] = refClip1(refRound2(r0[i][j]+r1[i][j], 1+rr.InterPostRound), bd)
					}
				}
				check("avg", want)

				fwd, bck := refDistanceWeights([2]int{rng.IntN(20), rng.IntN(20)})
				DistAvg(dst, stride, p0, p1, w, w, h, fwd, bck, bd, toRounding(rr))
				for i := range want {
					for j := range want[i] {
						want[i][j] = refClip1(refRound2(fwd*r0[i][j]+bck*r1[i][j], 4+rr.InterPostRound), bd)
					}
				}
				check("dist", want)

				for _, sub := range [][2]int{{0, 0}, {1, 0}, {1, 1}} {
					if sub[0] > 0 && w > 64 || sub[1] > 0 && h > 64 {
						continue
					}
					mw, mh := w<<sub[0], h<<sub[1]
					maskRows := make([][]int, mh)
					for i := range mh {
						maskRows[i] = make([]int, mw)
						for j := range mw {
							v := rng.IntN(65)
							mask[i*mw+j] = uint8(v)
							maskRows[i][j] = v
						}
					}
					MaskBlend(dst, stride, p0, p1, w, mask, mw, w, h, sub[0], sub[1], bd, toRounding(rr))
					refMaskBlend(want, [2][][]int{r0, r1}, maskRows, w, h, sub[0], sub[1], false, false, bd, rr)
					check("mask", want)

					for _, wedgeII := range []bool{false, true} {
						subX, subY := sub[0], sub[1]
						if !wedgeII {
							subX, subY = 0, 0
						}
						for i := range h {
							for j := range w {
								v := rng.IntN(maxv)
								dst[i*stride+j] = P(v)
								want[i][j] = v
							}
						}
						InterIntraBlend(dst, stride, s0, w, mask, mw, w, h, subX, subY, bd, toRounding(single))
						refMaskBlend(want, [2][][]int{sr, nil}, maskRows, w, h, sub[0], sub[1], true, wedgeII, bd, single)
						check("interintra", want)
					}
				}

				for pass := range 2 {
					obmc := make([]P, w*h)
					obmcRows := make([][]int, h)
					for i := range h {
						obmcRows[i] = make([]int, w)
						for j := range w {
							v := rng.IntN(maxv)
							obmc[i*w+j] = P(v)
							obmcRows[i][j] = v
							v = rng.IntN(maxv)
							dst[i*stride+j] = P(v)
							want[i][j] = v
						}
					}
					ln := h
					if pass == 1 {
						ln = w
					}
					m := ObmcMask(ln)
					if len(m) < ln {
						continue
					}
					OverlapBlend(dst, stride, obmc, w, w, h, m, pass)
					refOverlapBlend(want, obmcRows, w, h, pass, m)
					check("obmc", want)
				}
			}
		}
	}
}

func TestBlends(t *testing.T) {
	t.Run("u8", func(t *testing.T) { testBlends[uint8](t, 12) })
	t.Run("u16", func(t *testing.T) { testBlends[uint16](t, 13) })
}

// TestBlockInterPredU8Small covers the 8-bit fast paths on narrow and
// non-square blocks for every filter and phase.
func TestBlockInterPredU8Small(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	dst := make([]int32, 16*32)
	ref := newRefPlane[uint8](rng, 48, 48, 8)
	for _, compound := range []bool{false, true} {
		rr := refRoundingVars(8, compound)
		for _, wh := range [][2]int{{4, 4}, {4, 8}, {4, 16}, {8, 4}, {8, 8}, {16, 4}, {16, 32}, {4, 2}} {
			w, h := wh[0], wh[1]
			for fx := range 4 {
				for fy := range 4 {
					for px := range 16 {
						for py := range 16 {
							x := (10 << 10) + px<<6
							y := (12 << 10) + py<<6
							BlockInterPred(dst, w, ref.pix, ref.stride, ref.lastX, ref.lastY, x, y, scaleOne, scaleOne, w, h, fx, fy, toRounding(rr))
							want := refBlockInterPred(ref.rows, ref.lastX, ref.lastY, x, y, scaleOne, scaleOne, w, h, [2]int{fy, fx}, rr)
							comparePred(t, "u8small", dst, w, want)
						}
					}
				}
			}
		}
	}
}

func TestAvgPixels(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	for _, w := range []int{4, 8, 16, 24, 32, 64, 128} {
		for _, h := range []int{4, 8, 32} {
			a8, b8, d8 := make([]uint8, w*h), make([]uint8, w*h), make([]uint8, w*h)
			a16, b16, d16 := make([]uint16, w*h), make([]uint16, w*h), make([]uint16, w*h)
			for i := range a8 {
				a8[i], b8[i] = uint8(rng.IntN(256)), uint8(rng.IntN(256))
				a16[i], b16[i] = uint16(rng.IntN(4096)), uint16(rng.IntN(4096))
			}
			AvgPixels(d8, w, a8, w, b8, w, w, h)
			AvgPixels(d16, w, a16, w, b16, w, w, h)
			for i := range d8 {
				if int(d8[i]) != (int(a8[i])+int(b8[i])+1)>>1 || int(d16[i]) != (int(a16[i])+int(b16[i])+1)>>1 {
					t.Fatalf("w %d h %d i %d", w, h, i)
				}
			}
		}
	}
}
