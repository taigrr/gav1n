package encdsp

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/taigrr/gav1n/internal/pixel"
)

var sizes = []int{4, 8, 16, 32, 64, 128}

// satd4Ref is a transcription of the encoder's satd4 (internal/encoder/rdtools.go).
func satd4Ref(diff *[16]int32) int64 {
	var t [16]int32
	for i := 0; i < 4; i++ {
		a0 := diff[i*4] + diff[i*4+1]
		a1 := diff[i*4] - diff[i*4+1]
		a2 := diff[i*4+2] + diff[i*4+3]
		a3 := diff[i*4+2] - diff[i*4+3]
		t[i*4] = a0 + a2
		t[i*4+1] = a1 + a3
		t[i*4+2] = a0 - a2
		t[i*4+3] = a1 - a3
	}
	var s int64
	ab := func(v int32) int64 {
		if v < 0 {
			return int64(-v)
		}
		return int64(v)
	}
	for j := 0; j < 4; j++ {
		a0 := t[j] + t[4+j]
		a1 := t[j] - t[4+j]
		a2 := t[8+j] + t[12+j]
		a3 := t[8+j] - t[12+j]
		s += ab(a0+a2) + ab(a1+a3) + ab(a0-a2) + ab(a1-a3)
	}
	return s
}

func genBlock[P pixel.Pixel](r *rand.Rand, n, bd, mode int) []P {
	mx := 1<<bd - 1
	s := make([]P, n)
	for i := range s {
		switch mode {
		case 0:
			s[i] = P(r.IntN(mx + 1))
		case 1:
			s[i] = P(mx)
		default:
			s[i] = 0
		}
	}
	return s
}

type blk[P pixel.Pixel] struct {
	a, b   []P
	as, bs int
}

func mkPair[P pixel.Pixel](r *rand.Rand, w, h, bd, iter int) blk[P] {
	as := w + r.IntN(3)*4
	bs := w + r.IntN(3)*8
	ma, mb := 0, 0
	if iter%5 == 1 {
		ma, mb = 1, 2
	} else if iter%5 == 2 {
		ma, mb = 2, 1
	}
	// exact-length slices exercise the no-slack load paths
	return blk[P]{genBlock[P](r, (h-1)*as+w, bd, ma), genBlock[P](r, (h-1)*bs+w, bd, mb), as, bs}
}

func testKernels[P pixel.Pixel](t *testing.T, bds []int) {
	r := rand.New(rand.NewPCG(1, 2))
	widths := append([]int{12, 20, 24, 36, 44}, sizes...)
	for _, bd := range bds {
		for _, w := range widths {
			for _, h := range sizes {
				for it := 0; it < 6; it++ {
					p := mkPair[P](r, w, h, bd, it)
					name := fmt.Sprintf("bd%d_%dx%d", bd, w, h)
					if g, e := SAD(p.a, p.as, p.b, p.bs, w, h), sadScalar(p.a, p.as, p.b, p.bs, w, h); g != e {
						t.Fatalf("SAD %s: %d != %d", name, g, e)
					}
					if g, e := SSE(p.a, p.as, p.b, p.bs, w, h), sseScalar(p.a, p.as, p.b, p.bs, w, h); g != e {
						t.Fatalf("SSE %s: %d != %d", name, g, e)
					}
					es := satdScalar(p.a, p.as, p.b, p.bs, w, h)
					if g := SATD(p.a, p.as, p.b, p.bs, w, h); g != es {
						t.Fatalf("SATD %s: %d != %d", name, g, es)
					}
					var ref int64
					for by := 0; by < h; by += 4 {
						for bx := 0; bx < w; bx += 4 {
							var d [16]int32
							for i := 0; i < 16; i++ {
								d[i] = int32(p.a[(by+i/4)*p.as+bx+i%4]) - int32(p.b[(by+i/4)*p.bs+bx+i%4])
							}
							ref += satd4Ref(&d)
						}
					}
					if ref != es {
						t.Fatalf("satdScalar %s mismatch vs encoder satd4: %d != %d", name, es, ref)
					}
					if w%8 == 0 && h%8 == 0 {
						if g, e := SATD8(p.a, p.as, p.b, p.bs, w, h), satd8Scalar(p.a, p.as, p.b, p.bs, w, h); g != e {
							t.Fatalf("SATD8 %s: %d != %d", name, g, e)
						}
					}
					var refs [4][]P
					for i := range refs {
						refs[i] = genBlock[P](r, (h-1)*p.bs+w, bd, (it+i)%3)
					}
					got := SADx4(p.a, p.as, refs, p.bs, w, h)
					for i := range refs {
						if e := sadScalar(p.a, p.as, refs[i], p.bs, w, h); got[i] != e {
							t.Fatalf("SADx4[%d] %s: %d != %d", i, name, got[i], e)
						}
					}
					ds := w + 4
					d1 := make([]int16, (h-1)*ds+w)
					d2 := make([]int16, len(d1))
					Residual(d1, ds, p.a, p.as, p.b, p.bs, w, h)
					residualScalar(d2, ds, p.a, p.as, p.b, p.bs, w, h)
					for i := range d1 {
						if d1[i] != d2[i] {
							t.Fatalf("Residual %s @%d: %d != %d", name, i, d1[i], d2[i])
						}
					}
				}
			}
		}
	}
}

func TestKernels8(t *testing.T)  { testKernels[uint8](t, []int{8}) }
func TestKernels16(t *testing.T) { testKernels[uint16](t, []int{10, 12}) }

func TestSATD8DC(t *testing.T) {
	a := make([]uint8, 64)
	b := make([]uint8, 64)
	for i := range a {
		a[i] = 10
	}
	if g := SATD8(a, 8, b, 8, 8, 8); g != 640 {
		t.Fatalf("DC normalization: %d", g)
	}
}

func TestCoeffKernels(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for _, n := range []int{1, 3, 4, 7, 16, 63, 64, 1024, 4096, 16384} {
		for it := 0; it < 4; it++ {
			a := make([]int16, n)
			c := make([]int32, n)
			dq := make([]int32, n)
			for i := range a {
				switch it {
				case 0:
					a[i] = int16(r.IntN(65536) - 32768)
					c[i] = int32(r.IntN(1<<24) - 1<<23)
					dq[i] = int32(r.IntN(1<<24) - 1<<23)
				case 1:
					a[i] = -32768
					c[i] = 1 << 29
					dq[i] = -(1 << 29)
				default:
					a[i] = int16(r.IntN(8191) - 4095)
					c[i] = int32(r.IntN(1 << 16))
					dq[i] = c[i] + int32(r.IntN(64)-32)
				}
			}
			if g, e := SSEInt16(a, n), sseInt16Scalar(a, n); g != e {
				t.Fatalf("SSEInt16 n=%d: %d != %d", n, g, e)
			}
			if g, e := BlockErr(c, dq, n), blockErrScalar(c, dq, n); g != e {
				t.Fatalf("BlockErr n=%d: %d != %d", n, g, e)
			}
		}
	}
}

var sink int64

func benchPix[P pixel.Pixel](b *testing.B, bd int, fn func(a []P, as int, c []P, cs, w, h int) int64) {
	for _, n := range []int{8, 16, 32, 64} {
		b.Run(fmt.Sprintf("%dx%d", n, n), func(b *testing.B) {
			r := rand.New(rand.NewPCG(5, 6))
			x := genBlock[P](r, 128*n, bd, 0)
			y := genBlock[P](r, 128*n, bd, 0)
			for b.Loop() {
				sink += fn(x, 128, y, 128, n, n)
			}
		})
	}
}

func sadx4Fn[P pixel.Pixel](a []P, as int, c []P, cs, w, h int) int64 {
	r := SADx4(a, as, [4][]P{c, c[1:], c[2:], c[3:]}, cs, w, h)
	return r[0] + r[3]
}

func sadx4Scalar[P pixel.Pixel](a []P, as int, c []P, cs, w, h int) int64 {
	var s int64
	for i := 0; i < 4; i++ {
		s += sadScalar(a, as, c[i:], cs, w, h)
	}
	return s
}

var resBuf [128 * 64]int16

func residualFn[P pixel.Pixel](a []P, as int, c []P, cs, w, h int) int64 {
	d := resBuf[:]
	Residual(d, 128, a, as, c, cs, w, h)
	return int64(d[0])
}

func residualS[P pixel.Pixel](a []P, as int, c []P, cs, w, h int) int64 {
	d := resBuf[:]
	residualScalar(d, 128, a, as, c, cs, w, h)
	return int64(d[0])
}

func benchAll[P pixel.Pixel](b *testing.B, bd int) {
	type k struct {
		name   string
		f, ref func(a []P, as int, c []P, cs, w, h int) int64
	}
	for _, kk := range []k{
		{"SAD", SAD[P], sadScalar[P]},
		{"SSE", SSE[P], sseScalar[P]},
		{"SATD", SATD[P], satdScalar[P]},
		{"SATD8", SATD8[P], satd8Scalar[P]},
		{"SADx4", sadx4Fn[P], sadx4Scalar[P]},
		{"Residual", residualFn[P], residualS[P]},
	} {
		b.Run(kk.name+"/fast", func(b *testing.B) { benchPix(b, bd, kk.f) })
		b.Run(kk.name+"/scalar", func(b *testing.B) { benchPix(b, bd, kk.ref) })
	}
}

func Benchmark8(b *testing.B)  { benchAll[uint8](b, 8) }
func Benchmark12(b *testing.B) { benchAll[uint16](b, 12) }

func BenchmarkCoeff(b *testing.B) {
	for _, n := range []int{64, 256, 1024, 4096} {
		a := make([]int16, n)
		c := make([]int32, n)
		d := make([]int32, n)
		for i := range a {
			a[i], c[i], d[i] = int16(i*7), int32(i*13), int32(i*11)
		}
		b.Run(fmt.Sprintf("SSEInt16/%d/fast", n), func(b *testing.B) {
			for b.Loop() {
				sink += SSEInt16(a, n)
			}
		})
		b.Run(fmt.Sprintf("SSEInt16/%d/scalar", n), func(b *testing.B) {
			for b.Loop() {
				sink += sseInt16Scalar(a, n)
			}
		})
		b.Run(fmt.Sprintf("BlockErr/%d/fast", n), func(b *testing.B) {
			for b.Loop() {
				sink += BlockErr(c, d, n)
			}
		})
		b.Run(fmt.Sprintf("BlockErr/%d/scalar", n), func(b *testing.B) {
			for b.Loop() {
				sink += blockErrScalar(c, d, n)
			}
		})
	}
}
