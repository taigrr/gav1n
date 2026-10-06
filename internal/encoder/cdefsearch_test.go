package encoder

import (
	"math/rand"
	"testing"

	"github.com/taigrr/gav1n/internal/pixel"
)

// ---- literal transcription of spec 7.15 ----

var tDivTable = [9]int{0, 840, 420, 280, 210, 168, 140, 120, 105}

var tCdefUvDir = [2][2][8]int{
	{{0, 1, 2, 3, 4, 5, 6, 7}, {1, 2, 2, 2, 3, 4, 6, 0}},
	{{7, 0, 2, 4, 5, 6, 6, 6}, {0, 1, 2, 3, 4, 5, 6, 7}},
}

var tCdefPriTaps = [2][2]int{{4, 2}, {3, 3}}
var tCdefSecTaps = [2][2]int{{2, 1}, {2, 1}}

var tCdefDirections = [8][2][2]int{
	{{-1, 1}, {-2, 2}},
	{{0, 1}, {-1, 2}},
	{{0, 1}, {0, 2}},
	{{0, 1}, {1, 2}},
	{{1, 1}, {2, 2}},
	{{1, 0}, {2, 1}},
	{{1, 0}, {2, 0}},
	{{1, 0}, {2, -1}},
}

func tFloorLog2(x int) int {
	s := 0
	for x > 1 {
		x >>= 1
		s++
	}
	return s
}

func tClip3(lo, hi, v int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func tAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func tConstrain(diff, threshold, damping int) int {
	if threshold == 0 {
		return 0
	}
	dampingAdj := max(0, damping-tFloorLog2(threshold))
	sign := 1
	if diff < 0 {
		sign = -1
	}
	return sign * tClip3(0, tAbs(diff), threshold-(tAbs(diff)>>dampingAdj))
}

type specCdef struct {
	CurrFrame, CdefFrame [3][][]int
	MiRows, MiCols       int
	subX, subY           int
	NumPlanes, BitDepth  int
	Skips                func(r, c int) bool
	res                  *cdefResult
	CdefAvailable        bool
}

func (s *specCdef) run() {
	stride := (s.MiCols + 15) >> 4
	for r := 0; r < s.MiRows; r += 2 {
		for c := 0; c < s.MiCols; c += 2 {
			idx := int(s.res.idx[(r>>4)*stride+(c>>4)])
			s.block(r, c, idx)
		}
	}
}

func (s *specCdef) block(r, c, idx int) {
	if idx == -1 {
		return
	}
	coeffShift := s.BitDepth - 8
	skip := s.Skips(r, c) && s.Skips(r+1, c) && s.Skips(r, c+1) && s.Skips(r+1, c+1)
	if skip {
		return
	}
	yDir, vr := s.direction(r, c)
	priStr := s.res.y[idx][0] << coeffShift
	secStr := s.res.y[idx][1] << coeffShift
	dir := 0
	if priStr != 0 {
		dir = yDir
	}
	varStr := 0
	if vr>>6 != 0 {
		varStr = min(tFloorLog2(vr>>6), 12)
	}
	if vr != 0 {
		priStr = (priStr*(4+varStr) + 8) >> 4
	} else {
		priStr = 0
	}
	damping := s.res.damping + coeffShift
	s.filter(0, r, c, priStr, secStr, damping, dir)
	if s.NumPlanes == 1 {
		return
	}
	priStr = s.res.uv[idx][0] << coeffShift
	secStr = s.res.uv[idx][1] << coeffShift
	dir = 0
	if priStr != 0 {
		dir = tCdefUvDir[s.subX][s.subY][yDir]
	}
	damping = s.res.damping + coeffShift - 1
	s.filter(1, r, c, priStr, secStr, damping, dir)
	s.filter(2, r, c, priStr, secStr, damping, dir)
}

func (s *specCdef) direction(r, c int) (yDir, vr int) {
	var cost [8]int
	var partial [8][15]int
	bestCost := 0
	x0, y0 := c<<2, r<<2
	for i := 0; i < 8; i++ {
		for j := 0; j < 8; j++ {
			x := (s.CurrFrame[0][y0+i][x0+j] >> (s.BitDepth - 8)) - 128
			partial[0][i+j] += x
			partial[1][i+j/2] += x
			partial[2][i] += x
			partial[3][3+i-j/2] += x
			partial[4][7+i-j] += x
			partial[5][3-i/2+j] += x
			partial[6][j] += x
			partial[7][i/2+j] += x
		}
	}
	for i := 0; i < 8; i++ {
		cost[2] += partial[2][i] * partial[2][i]
		cost[6] += partial[6][i] * partial[6][i]
	}
	cost[2] *= tDivTable[8]
	cost[6] *= tDivTable[8]
	for i := 0; i < 7; i++ {
		cost[0] += (partial[0][i]*partial[0][i] + partial[0][14-i]*partial[0][14-i]) * tDivTable[i+1]
		cost[4] += (partial[4][i]*partial[4][i] + partial[4][14-i]*partial[4][14-i]) * tDivTable[i+1]
	}
	cost[0] += partial[0][7] * partial[0][7] * tDivTable[8]
	cost[4] += partial[4][7] * partial[4][7] * tDivTable[8]
	for i := 1; i < 8; i += 2 {
		for j := 0; j < 4+1; j++ {
			cost[i] += partial[i][3+j] * partial[i][3+j]
		}
		cost[i] *= tDivTable[8]
		for j := 0; j < 4-1; j++ {
			cost[i] += (partial[i][j]*partial[i][j] + partial[i][10-j]*partial[i][10-j]) * tDivTable[2*j+2]
		}
	}
	for i := 0; i < 8; i++ {
		if cost[i] > bestCost {
			bestCost = cost[i]
			yDir = i
		}
	}
	vr = (bestCost - cost[(yDir+4)&7]) >> 10
	return
}

func (s *specCdef) getAt(plane, x0, y0, i, j, dir, k, sign, subX, subY int) int {
	y := y0 + i + sign*tCdefDirections[dir][k][0]
	x := x0 + j + sign*tCdefDirections[dir][k][1]
	candidateR := (y << subY) >> 2
	candidateC := (x << subX) >> 2
	if candidateC >= 0 && candidateC < s.MiCols && candidateR >= 0 && candidateR < s.MiRows {
		s.CdefAvailable = true
		return s.CurrFrame[plane][y][x]
	}
	s.CdefAvailable = false
	return 0
}

func (s *specCdef) filter(plane, r, c, priStr, secStr, damping, dir int) {
	coeffShift := s.BitDepth - 8
	subX, subY := 0, 0
	if plane > 0 {
		subX, subY = s.subX, s.subY
	}
	x0 := (c * 4) >> subX
	y0 := (r * 4) >> subY
	w := 8 >> subX
	h := 8 >> subY
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			sum := 0
			x := s.CurrFrame[plane][y0+i][x0+j]
			mx, mn := x, x
			for k := 0; k < 2; k++ {
				for sign := -1; sign <= 1; sign += 2 {
					p := s.getAt(plane, x0, y0, i, j, dir, k, sign, subX, subY)
					if s.CdefAvailable {
						sum += tCdefPriTaps[(priStr>>coeffShift)&1][k] * tConstrain(p-x, priStr, damping)
						mx = max(p, mx)
						mn = min(p, mn)
					}
					for dirOff := -2; dirOff <= 2; dirOff += 4 {
						sv := s.getAt(plane, x0, y0, i, j, (dir+dirOff)&7, k, sign, subX, subY)
						if s.CdefAvailable {
							sum += tCdefSecTaps[(priStr>>coeffShift)&1][k] * tConstrain(sv-x, secStr, damping)
							mx = max(sv, mx)
							mn = min(sv, mn)
						}
					}
				}
			}
			neg := 0
			if sum < 0 {
				neg = 1
			}
			s.CdefFrame[plane][y0+i][x0+j] = tClip3(mn, mx, x+((8+sum-neg)>>4))
		}
	}
}

// ---- test frame generation ----

type testFrame[P pixel.Pixel] struct {
	in   cdefInput[P]
	skip []bool
}

func genSmooth(r *rand.Rand, w, h, bd int, noise int) [][]int {
	mx := (1 << bd) - 1
	out := make([][]int, h)
	fx, fy := r.Float64()*0.3, r.Float64()*0.3
	for y := range h {
		out[y] = make([]int, w)
		for x := range w {
			v := float64(mx) * (0.5 + 0.35*sinApprox(float64(x)*fx+float64(y)*fy))
			if (x/7+y/5)%3 == 0 {
				v = float64(mx) * 0.2
			}
			out[y][x] = pixel.Clip(int(v)+r.Intn(2*noise+1)-noise, bd)
		}
	}
	return out
}

func sinApprox(x float64) float64 {
	for x > 3.14159 {
		x -= 6.28318
	}
	return x - x*x*x/6 + x*x*x*x*x/120
}

func newTestFrame[P pixel.Pixel](r *rand.Rand, miRows, miCols, subX, subY, numPlanes, bd int, noise int) *testFrame[P] {
	tf := &testFrame[P]{}
	in := &tf.in
	in.miRows, in.miCols = miRows, miCols
	in.width, in.height = miCols*4-r.Intn(4), miRows*4-r.Intn(4)
	in.subX, in.subY, in.numPlanes, in.bitDepth = subX, subY, numPlanes, bd
	for p := range numPlanes {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = subX, subY
		}
		w := (((miCols+1)&^1)*4)>>sx + r.Intn(3)
		h := (((miRows + 1) &^ 1) * 4) >> sy
		src := genSmooth(r, w, h, bd, 0)
		in.rec[p] = make([]P, w*h)
		in.src[p] = make([]P, w*h)
		in.recStride[p], in.srcStride[p] = w, w
		mx := (1 << bd) - 1
		for y := range h {
			for x := range w {
				in.src[p][y*w+x] = P(src[y][x])
				v := src[y][x] + r.Intn(2*noise+1) - noise
				if r.Intn(40) == 0 {
					v = r.Intn(mx + 1)
				}
				in.rec[p][y*w+x] = P(pixel.Clip(v, bd))
			}
		}
	}
	tf.skip = make([]bool, miRows*miCols)
	for fb := range tf.skip {
		tf.skip[fb] = r.Intn(3) == 0
	}
	// Make a whole 64x64 fb skip-only sometimes.
	if miRows > 16 && miCols > 16 {
		for y := 0; y < 16; y++ {
			for x := 16; x < min(32, miCols); x++ {
				tf.skip[y*miCols+x] = true
			}
		}
	}
	in.skip = func(rr, cc int) bool { return tf.skip[rr*miCols+cc] }
	return tf
}

func randomResult(r *rand.Rand, ctx *cdefCtx) *cdefResult {
	res := &cdefResult{damping: 3 + r.Intn(4), bits: r.Intn(4)}
	secs := []int{0, 1, 2, 4}
	for i := range 8 {
		res.y[i] = [2]int{r.Intn(16), secs[r.Intn(4)]}
		res.uv[i] = [2]int{r.Intn(16), secs[r.Intn(4)]}
	}
	res.idx = make([]int8, len(ctx.blocks))
	for i := range res.idx {
		if len(ctx.blocks[i]) == 0 {
			res.idx[i] = -1
		} else {
			res.idx[i] = int8(r.Intn(1 << res.bits))
		}
	}
	return res
}

func checkApply[P pixel.Pixel](t *testing.T, r *rand.Rand, miRows, miCols, subX, subY, numPlanes, bd int) {
	tf := newTestFrame[P](r, miRows, miCols, subX, subY, numPlanes, bd, 1<<(bd-6))
	in := &tf.in
	ctx := newCdefCtx(in)
	res := randomResult(r, ctx)
	sp := &specCdef{MiRows: miRows, MiCols: miCols, subX: subX, subY: subY, NumPlanes: numPlanes, BitDepth: bd,
		res: res, Skips: func(rr, cc int) bool {
			return in.skip(min(rr, miRows-1), min(cc, miCols-1))
		}}
	for p := range numPlanes {
		st := in.recStride[p]
		h := len(in.rec[p]) / st
		sp.CurrFrame[p] = make([][]int, h)
		sp.CdefFrame[p] = make([][]int, h)
		for y := range h {
			sp.CurrFrame[p][y] = make([]int, st)
			sp.CdefFrame[p][y] = make([]int, st)
			for x := range st {
				v := int(in.rec[p][y*st+x])
				sp.CurrFrame[p][y][x] = v
				sp.CdefFrame[p][y][x] = v
			}
		}
	}
	sp.run()
	cdefApply(in, res)
	for p := range numPlanes {
		sx, sy := 0, 0
		if p > 0 {
			sx, sy = subX, subY
		}
		W, H := (miCols*4)>>sx, (miRows*4)>>sy
		st := in.recStride[p]
		for y := range H {
			for x := range W {
				if got, want := int(in.rec[p][y*st+x]), sp.CdefFrame[p][y][x]; got != want {
					t.Fatalf("bd%d sub%d%d np%d mi %dx%d plane %d (%d,%d): got %d want %d",
						bd, subX, subY, numPlanes, miCols, miRows, p, x, y, got, want)
				}
			}
		}
	}
}

func TestCdefApplyMatchesSpec(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	formats := []struct{ sx, sy, np int }{{1, 1, 3}, {1, 0, 3}, {0, 0, 3}, {1, 1, 1}}
	sizes := [][2]int{{2, 2}, {5, 7}, {17, 33}, {35, 18}, {32, 32}}
	for _, f := range formats {
		for _, bd := range []int{8, 10, 12} {
			for _, sz := range sizes {
				for range 2 {
					if bd == 8 {
						checkApply[uint8](t, r, sz[0], sz[1], f.sx, f.sy, f.np, bd)
					} else {
						checkApply[uint16](t, r, sz[0], sz[1], f.sx, f.sy, f.np, bd)
					}
				}
			}
		}
	}
}

func frameSSE[P pixel.Pixel](in *cdefInput[P]) int64 {
	var e int64
	for p := range in.numPlanes {
		sx, sy := in.planeSub(p)
		w, h := (in.width+sx)>>sx, (in.height+sy)>>sy
		for y := range h {
			for x := range w {
				d := int64(in.rec[p][y*in.recStride[p]+x]) - int64(in.src[p][y*in.srcStride[p]+x])
				e += d * d
			}
		}
	}
	return e
}

func TestCdefSearchReducesSSE(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for _, speed := range []int{0, 4, 8} {
		for _, bd := range []int{8, 10} {
			var before, after int64
			var res cdefResult
			if bd == 8 {
				tf := newTestFrame[uint8](r, 40, 52, 1, 1, 3, bd, 6)
				before = frameSSE(&tf.in)
				res = cdefSearch(&tf.in, 1000, speed)
				cdefApply(&tf.in, &res)
				after = frameSSE(&tf.in)
			} else {
				tf := newTestFrame[uint16](r, 40, 52, 1, 1, 3, bd, 24)
				before = frameSSE(&tf.in)
				res = cdefSearch(&tf.in, 1000, speed)
				cdefApply(&tf.in, &res)
				after = frameSSE(&tf.in)
			}
			t.Logf("speed %d bd %d: SSE %d -> %d (damping %d bits %d y %v uv %v)",
				speed, bd, before, after, res.damping, res.bits, res.y[:1<<res.bits], res.uv[:1<<res.bits])
			if after >= before {
				t.Errorf("speed %d bd %d: CDEF did not reduce SSE (%d -> %d)", speed, bd, before, after)
			}
		}
	}
}
