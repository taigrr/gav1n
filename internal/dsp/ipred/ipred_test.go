package ipred

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/pixel"
)

var sizes = []int{4, 8, 16, 32, 64}

func validSize(w, h int) bool { return w <= 4*h && h <= 4*w }

func randEdge(r *rand.Rand, n, bd int) []int {
	e := make([]int, n)
	maxV := 1<<bd - 1
	switch r.IntN(3) {
	case 0:
		for i := range e {
			e[i] = r.IntN(maxV + 1)
		}
	case 1:
		v := r.IntN(maxV + 1)
		for i := range e {
			v = min(max(v+r.IntN(17)-8, 0), maxV)
			e[i] = v
		}
	default:
		for i := range e {
			e[i] = []int{0, maxV}[r.IntN(2)]
		}
	}
	return e
}

func toP[P pixel.Pixel](s []int) []P {
	o := make([]P, len(s))
	for i, v := range s {
		o[i] = P(v)
	}
	return o
}

func checkPredict[P pixel.Pixel](t *testing.T, r *rand.Rand, bd int) {
	for _, w := range sizes {
		for _, h := range sizes {
			if !validSize(w, h) {
				continue
			}
			for mode := 0; mode <= 12; mode++ {
				for fi := 0; fi < 6; fi++ {
					useFI := fi < 5
					if useFI && (w > 32 || h > 32 || mode != 0) {
						continue
					}
					for iter := 0; iter < 24; iter++ {
						p := Params{
							HaveLeft:         r.IntN(4) != 0,
							HaveAbove:        r.IntN(4) != 0,
							AngleDelta:       r.IntN(7) - 3,
							UseFilterIntra:   useFI,
							FilterIntraMode:  fi % 5,
							EnableEdgeFilter: r.IntN(4) != 0,
							SmoothNeighbor:   r.IntN(2) == 0,
							AboveInFrame:     1 + r.IntN(2*w),
							LeftInFrame:      1 + r.IntN(2*h),
						}
						above := randEdge(r, w+h, bd)
						left := randEdge(r, w+h, bd)
						tl := r.IntN(1 << bd)
						want := refPredict(mode, w, h, above, left, tl, &p, bd)
						stride := w + r.IntN(8)
						dst := make([]P, stride*h)
						Predict(dst, stride, mode, w, h, toP[P](above), toP[P](left), P(tl), &p, bd)
						for i := 0; i < h; i++ {
							for j := 0; j < w; j++ {
								if int(dst[i*stride+j]) != want[i][j] {
									t.Fatalf("bd=%d %dx%d mode=%d p=%+v: (%d,%d) got %d want %d", bd, w, h, mode, p, i, j, dst[i*stride+j], want[i][j])
								}
							}
						}
					}
				}
			}
		}
	}
}

func TestPredict(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	checkPredict[uint8](t, r, 8)
	checkPredict[uint16](t, r, 10)
	checkPredict[uint16](t, r, 12)
}

func checkCfl[P pixel.Pixel](t *testing.T, r *rand.Rand, bd int) {
	for _, w := range sizes[:4] {
		for _, h := range sizes[:4] {
			if !validSize(w, h) {
				continue
			}
			for sub := 0; sub < 3; sub++ {
				subX, subY := []int{0, 1, 1}[sub], []int{0, 0, 1}[sub]
				for iter := 0; iter < 30; iter++ {
					lw, lh := (w<<subX)+8, (h<<subY)+8
					lumaI := make([][]int, lh)
					lumaP := make([]P, lw*lh)
					for y := range lumaI {
						lumaI[y] = randEdge(r, lw, bd)
						for x, v := range lumaI[y] {
							lumaP[y*lw+x] = P(v)
						}
					}
					startX, startY := r.IntN(4), r.IntN(4)
					maxLW := (startX << subX) + 1<<subX + r.IntN(w<<subX+2)
					maxLH := (startY << subY) + 1<<subY + r.IntN(h<<subY+2)
					maxLW, maxLH = min(maxLW, lw), min(maxLH, lh)
					alpha := r.IntN(33) - 16
					dc := r.IntN(1 << bd)
					chroma := make([][]int, h)
					for i := range chroma {
						chroma[i] = make([]int, w)
						for j := range chroma[i] {
							chroma[i][j] = dc
						}
					}
					refCfl(chroma, lumaI, startX, startY, w, h, subX, subY, maxLW, maxLH, alpha, bd)
					ac := make([]int16, w*h)
					off := (startY<<subY)*lw + startX<<subX
					CflAC(ac, lumaP[off:], lw, w, h, subX, subY, maxLW-startX<<subX, maxLH-startY<<subY)
					dst := make([]P, w*h)
					for k := range dst {
						dst[k] = P(dc)
					}
					CflPredict(dst, w, w, h, ac, alpha, bd)
					for i := 0; i < h; i++ {
						for j := 0; j < w; j++ {
							if int(dst[i*w+j]) != chroma[i][j] {
								t.Fatalf("cfl bd=%d %dx%d sub=%d,%d: (%d,%d) got %d want %d", bd, w, h, subX, subY, i, j, dst[i*w+j], chroma[i][j])
							}
						}
					}
				}
			}
		}
	}
}

func TestCfl(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	checkCfl[uint8](t, r, 8)
	checkCfl[uint16](t, r, 10)
	checkCfl[uint16](t, r, 12)
}

func TestPalette(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for _, w := range sizes {
		for _, h := range sizes {
			pal := []uint16{1, 900, 4095, 7, 33, 2000, 100, 3}
			m := make([]uint8, 64*64)
			for k := range m {
				m[k] = uint8(r.IntN(8))
			}
			dst := make([]uint16, w*h)
			Palette(dst, w, w, h, pal, m, 64)
			for i := 0; i < h; i++ {
				for j := 0; j < w; j++ {
					if dst[i*w+j] != pal[m[i*64+j]] {
						t.Fatal("palette mismatch")
					}
				}
			}
		}
	}
}

func BenchmarkPredict(b *testing.B) {
	r := rand.New(rand.NewPCG(7, 8))
	names := []string{"DC", "V", "H", "D45", "D135", "D113", "D157", "D203", "D67", "Smooth", "SmoothV", "SmoothH", "Paeth"}
	for _, sz := range []int{4, 16, 64} {
		above := toP[uint8](randEdge(r, 2*sz, 8))
		left := toP[uint8](randEdge(r, 2*sz, 8))
		dst := make([]uint8, sz*sz)
		for mode, n := range names {
			p := Params{HaveLeft: true, HaveAbove: true, AngleDelta: 1, EnableEdgeFilter: true, AboveInFrame: 2 * sz, LeftInFrame: 2 * sz}
			b.Run(fmt.Sprintf("%s/%dx%d", n, sz, sz), func(b *testing.B) {
				for b.Loop() {
					Predict(dst, sz, mode, sz, sz, above, left, 128, &p, 8)
				}
			})
		}
		if sz <= 32 {
			p := Params{UseFilterIntra: true, FilterIntraMode: 3}
			b.Run(fmt.Sprintf("FilterIntra/%dx%d", sz, sz), func(b *testing.B) {
				for b.Loop() {
					Predict(dst, sz, 0, sz, sz, above, left, 128, &p, 8)
				}
			})
		}
	}
}

func BenchmarkCfl(b *testing.B) {
	r := rand.New(rand.NewPCG(9, 10))
	luma := toP[uint16](randEdge(r, 64*64, 10))
	ac := make([]int16, 32*32)
	dst := make([]uint16, 32*32)
	b.Run("AC420/32x32", func(b *testing.B) {
		for b.Loop() {
			CflAC(ac, luma, 64, 32, 32, 1, 1, 64, 64)
		}
	})
	b.Run("Predict/32x32", func(b *testing.B) {
		for b.Loop() {
			CflPredict(dst, 32, 32, 32, ac, 5, 10)
		}
	})
	luma8 := toP[uint8](randEdge(r, 64*64, 8))
	dst8 := make([]uint8, 32*32)
	for _, sz := range []int{4, 8, 32} {
		CflAC(ac, luma8, 64, sz, sz, 1, 1, 64, 64)
		b.Run(fmt.Sprintf("Predict8/%dx%d", sz, sz), func(b *testing.B) {
			for b.Loop() {
				CflPredict(dst8, 32, sz, sz, ac, -7, 8)
			}
		})
	}
}
