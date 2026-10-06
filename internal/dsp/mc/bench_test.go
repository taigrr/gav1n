package mc

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func BenchmarkBlockInterPred(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 1))
	ref := newRefPlane[uint8](rng, 512, 512, 8)
	ref16 := newRefPlane[uint16](rng, 512, 512, 10)
	dst := make([]int32, MaxBlock*MaxBlock)
	for _, sz := range []int{8, 16, 64, 128} {
		for _, mode := range []string{"copy", "h", "v", "hv", "scaled"} {
			x, y := 100<<10, 100<<10
			step := scaleOne
			switch mode {
			case "h":
				x += 5 << 6
			case "v":
				y += 7 << 6
			case "hv":
				x += 5 << 6
				y += 7 << 6
			case "scaled":
				x += 3 << 6
				step = 1536
			}
			rnd := RoundingVars(8, true)
			b.Run(fmt.Sprintf("u8/%dx%d/%s", sz, sz, mode), func(b *testing.B) {
				for b.Loop() {
					BlockInterPred(dst, sz, ref.pix, ref.stride, ref.lastX, ref.lastY, x, y, step, step, sz, sz, 0, 0, rnd)
				}
			})
			if mode == "hv" {
				rnd10 := RoundingVars(10, true)
				b.Run(fmt.Sprintf("u16/%dx%d/%s", sz, sz, mode), func(b *testing.B) {
					for b.Loop() {
						BlockInterPred(dst, sz, ref16.pix, ref16.stride, ref16.lastX, ref16.lastY, x, y, step, step, sz, sz, 2, 2, rnd10)
					}
				})
			}
		}
	}
}

func BenchmarkBlockWarp(b *testing.B) {
	rng := rand.New(rand.NewPCG(2, 2))
	ref := newRefPlane[uint8](rng, 512, 512, 8)
	dst := make([]int32, MaxBlock*MaxBlock)
	p := [6]int{100 << 16, 80 << 16, 1<<16 + 500, -300, 200, 1<<16 - 400}
	rnd := RoundingVars(8, false)
	for _, sz := range []int{8, 32, 64} {
		b.Run(fmt.Sprintf("%dx%d", sz, sz), func(b *testing.B) {
			for b.Loop() {
				BlockWarp(dst, sz, ref.pix, ref.stride, ref.lastX, ref.lastY, &p, 64, 64, sz, sz, 0, 0, rnd)
			}
		})
	}
}

func BenchmarkCompound(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 3))
	rr := refRoundingVars(8, true)
	p0, _ := randPreds(rng, 64, 64, 64, 8, rr)
	p1, _ := randPreds(rng, 64, 64, 64, 8, rr)
	dst := make([]uint8, 64*64)
	mask := WedgeMask(9, 0, 3)
	mask64 := make([]uint8, 64*64)
	for i := range mask64 {
		mask64[i] = mask[i%len(mask)]
	}
	rnd := toRounding(rr)
	b.Run("avg64", func(b *testing.B) {
		for b.Loop() {
			Avg(dst, 64, p0, p1, 64, 64, 64, 8, rnd)
		}
	})
	b.Run("dist64", func(b *testing.B) {
		for b.Loop() {
			DistAvg(dst, 64, p0, p1, 64, 64, 64, 9, 7, 8, rnd)
		}
	})
	b.Run("mask64", func(b *testing.B) {
		for b.Loop() {
			MaskBlend(dst, 64, p0, p1, 64, mask64, 64, 64, 64, 0, 0, 8, rnd)
		}
	})
	b.Run("diffwtd64", func(b *testing.B) {
		for b.Loop() {
			DiffWeightMask(mask64, 64, p0, p1, 64, 64, 64, false, 8, rnd)
		}
	})
}
