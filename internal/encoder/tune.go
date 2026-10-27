package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/pixel"
)

// Tuning modes (Config.Tune).
const (
	TunePSNR = iota
	TuneSSIM
)

// ssimMap holds per-16x16 Lagrangian scale factors for SSIM tuning,
// normalized so their geometric mean over the frame is 1. Flat areas, where
// SSIM is most sensitive to error, get a smaller lambda; textured areas a
// larger one.
type ssimMap struct {
	cols, rows int
	factor     []float64
	logFactor  []float64
}

// buildSSIMMap computes the map from the luma source. The variance of each
// 8x8 block is normalized to 8-bit scale, averaged per 16x16 and mapped
// through an exponential fit of SSIM sensitivity versus variance.
func buildSSIMMap[P pixel.Pixel](m *ssimMap, src *planeBuf[P], miRows, miCols, bitDepth int) {
	m.cols = (miCols + 3) >> 2
	m.rows = (miRows + 3) >> 2
	n := m.cols * m.rows
	if cap(m.factor) < n {
		m.factor = make([]float64, n)
		m.logFactor = make([]float64, n)
	}
	m.factor, m.logFactor = m.factor[:n], m.logFactor[:n]
	shift := 2 * (bitDepth - 8)
	logSum := 0.0
	for row := 0; row < m.rows; row++ {
		for col := 0; col < m.cols; col++ {
			sum, cnt := 0.0, 0.0
			for r := row * 4; r < miRows && r < (row+1)*4; r += 2 {
				for c := col * 4; c < miCols && c < (col+1)*4; c += 2 {
					sum += float64(perPixelVar8x8(src.pix[r*4*src.stride+c*4:], src.stride, shift))
					cnt++
				}
			}
			v := sum / cnt
			v = 67.035434*(1-math.Exp(-0.0021489*v)) + 17.492222
			m.factor[row*m.cols+col] = v
			logSum += math.Log(v)
		}
	}
	mean := math.Exp(logSum / float64(n))
	for i := range m.factor {
		m.factor[i] /= mean
		m.logFactor[i] = math.Log(m.factor[i])
	}
}

// perPixelVar8x8 returns the rounded per-pixel variance of an 8x8 block with
// sums scaled to 8-bit precision.
func perPixelVar8x8[P pixel.Pixel](pix []P, stride, shift int) uint32 {
	var sum int64
	var sse uint64
	for y := 0; y < 8; y++ {
		row := pix[y*stride : y*stride+8]
		for _, v := range row {
			sum += int64(v)
			sse += uint64(v) * uint64(v)
		}
	}
	if shift > 0 {
		sse = (sse + 1<<(shift-1)) >> shift
		half := shift / 2
		sum = (sum + 1<<(half-1)) >> half
	}
	variance := int64(sse) - (sum*sum)>>6
	if variance < 0 {
		variance = 0
	}
	return uint32((variance + 32) >> 6)
}

// scale returns the geometric mean of the factors covering the block at
// (r, c) of mi size w x h.
func (m *ssimMap) scale(r, c, w4, h4 int) float64 {
	r0, c0 := r>>2, c>>2
	nr, nc := (h4+3)>>2, (w4+3)>>2
	s, n := 0.0, 0
	for row := r0; row < m.rows && row < r0+nr; row++ {
		for col := c0; col < m.cols && col < c0+nc; col++ {
			s += m.logFactor[row*m.cols+col]
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return math.Exp(s / float64(n))
}

// setBlockLambda sets fe.lambda for the block at (r, c) of size bsize
// according to the tuning mode.
func (fe *frameEnc[P]) setBlockLambda(r, c, bsize int) {
	base := fe.frameLambda
	if fe.fp.aq != nil {
		base = fe.setBlockQuant(r, c, bsize)
	}
	if f := fe.tplRDScale(r, c, bsize); f != 1 {
		base = max(int64(float64(base)*f+0.5), 1)
	}
	fe.lambda = base
	if fe.tune != TuneSSIM || fe.ssim.factor == nil {
		return
	}
	s := fe.ssim.scale(r, c, blockWidth(bsize)>>2, blockHeight(bsize)>>2)
	fe.lambda = max(int64(float64(base)*s+0.5), 1)
}

// tplRDMode selects the TPL per-block rdmult scaling: 0 off, 1 libaom
// av1_get_cb_rdmult (rk_block / rb_sb), 2 rk_block / rk_sb, 3 r0-relative
// (rk_block / r0, clamped).
var tplRDMode = envPct("GAV1N_TPLRD", 0)

// tplRDScale returns the TPL lambda factor of a block.
func (fe *frameEnc[P]) tplRDScale(r, c, bsize int) float64 {
	t := fe.fp.aqp.tpl
	if t == nil || tplRDMode == 0 || fe.fp.superresDenom != 0 {
		return 1
	}
	x, y := c*4, r*4
	rk, _, ok := t.rk(x, y, blockWidth(bsize), blockHeight(bsize))
	if !ok {
		return 1
	}
	sbPix := fe.sbSize4 * 4
	sx, sy := x/sbPix*sbPix, y/sbPix*sbPix
	rkSB, rbSB, ok := t.rk(sx, sy, sbPix, sbPix)
	if !ok {
		return 1
	}
	var f float64
	switch tplRDMode {
	case 1:
		f = rk / rbSB
	case 2:
		f = rk / rkSB
	default:
		f = rk / t.r0
	}
	return min(max(f, 0.5), 1.5)
}
