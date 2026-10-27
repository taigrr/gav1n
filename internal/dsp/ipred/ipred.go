package ipred

import (
	"math/bits"

	"github.com/taigrr/gav1n/internal/pixel"
	"github.com/taigrr/gav1n/internal/spec"
)

// Params holds the per-block spec variables needed by Predict. See the
// package documentation for their exact meaning.
type Params struct {
	HaveLeft, HaveAbove bool
	AngleDelta          int
	UseFilterIntra      bool
	FilterIntraMode     int
	EnableEdgeFilter    bool
	SmoothNeighbor      bool
	AboveInFrame        int
	LeftInFrame         int
}

// Intra prediction modes (spec y_mode / uv_mode values).
const (
	DcPred     = spec.DC_PRED
	VPred      = 1
	HPred      = 2
	D45Pred    = 3
	D135Pred   = 4
	D113Pred   = 5
	D157Pred   = 6
	D203Pred   = 7
	D67Pred    = 8
	SmoothPred = spec.SMOOTH_PRED
	SmoothV    = spec.SMOOTH_V_PRED
	SmoothH    = spec.SMOOTH_H_PRED
	PaethPred  = spec.PAETH_PRED
)

// edge buffer layout: index edgeOff corresponds to spec index 0.
const (
	edgeOff = 16
	edgeLen = edgeOff + 2*128 + 16
)

// IsDirectional reports whether mode is a directional mode (V_PRED..D67_PRED).
func IsDirectional(mode int) bool { return mode >= VPred && mode <= D67Pred }

// Predict writes the w x h intra prediction for mode into dst.
func Predict[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P, topLeft P, p *Params, bitDepth int) {
	_ = dst[(h-1)*stride+w-1]
	_ = above[w+h-1]
	_ = left[w+h-1]
	switch {
	case p.UseFilterIntra:
		filterIntra(dst, stride, w, h, above, left, topLeft, p.FilterIntraMode, bitDepth)
	case IsDirectional(mode):
		directional(dst, stride, mode, w, h, above, left, topLeft, p, bitDepth)
	case mode == SmoothPred || mode == SmoothV || mode == SmoothH:
		smooth(dst, stride, mode, w, h, above, left)
	case mode == DcPred:
		dcPred(dst, stride, w, h, above, left, p.HaveLeft, p.HaveAbove, bitDepth)
	default:
		paeth(dst, stride, w, h, above, left, topLeft)
	}
}

func fill[P pixel.Pixel](dst []P, stride, w, h int, v P) {
	row := dst[:w]
	for j := range row {
		row[j] = v
	}
	for i := 1; i < h; i++ {
		copy(dst[i*stride:i*stride+w], row)
	}
}

func dcPred[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, haveLeft, haveAbove bool, bitDepth int) {
	var v int
	switch {
	case haveLeft && haveAbove:
		sum := 0
		for _, x := range left[:h] {
			sum += int(x)
		}
		for _, x := range above[:w] {
			sum += int(x)
		}
		v = (sum + (w+h)>>1) / (w + h)
	case haveLeft:
		sum := 0
		for _, x := range left[:h] {
			sum += int(x)
		}
		v = (sum + h>>1) >> uint(bits.TrailingZeros(uint(h)))
	case haveAbove:
		sum := 0
		for _, x := range above[:w] {
			sum += int(x)
		}
		v = (sum + w>>1) >> uint(bits.TrailingZeros(uint(w)))
	default:
		v = 1 << uint(bitDepth-1)
	}
	fill(dst, stride, w, h, P(v))
}

func paethScalar[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, topLeft P) {
	tl := int(topLeft)
	for i := 0; i < h; i++ {
		l := int(left[i])
		pTop := abs(l - tl)
		row := dst[i*stride : i*stride+w]
		for j := range row {
			a := int(above[j])
			pLeft := abs(a - tl)
			pTL := abs(a + l - 2*tl)
			switch {
			case pLeft <= pTop && pLeft <= pTL:
				row[j] = P(l)
			case pTop <= pTL:
				row[j] = P(a)
			default:
				row[j] = topLeft
			}
		}
	}
}

func smWeights(n int) []uint8 {
	switch n {
	case 4:
		return spec.Sm_Weights_Tx_4x4[:]
	case 8:
		return spec.Sm_Weights_Tx_8x8[:]
	case 16:
		return spec.Sm_Weights_Tx_16x16[:]
	case 32:
		return spec.Sm_Weights_Tx_32x32[:]
	}
	return spec.Sm_Weights_Tx_64x64[:]
}

// smoothCoeffs expresses all three smooth modes in the common form
// pred[i][j] = (rA[i]*cA[j] + rB[i]*cB[j] + rC[i] + cC[j] + rnd) >> sh.
type smoothCoeffs struct {
	cA, cB, cC [64]int32
	rA, rB, rC [64]int32
	sh         uint
}

func (c *smoothCoeffs) setup(mode, w, h int, above, left []uint32) {
	wx, wy := smWeights(w), smWeights(h)
	bl, tr := int32(left[h-1]), int32(above[w-1])
	switch mode {
	case SmoothPred:
		for j := 0; j < w; j++ {
			c.cA[j] = int32(above[j])
			c.cB[j] = int32(wx[j])
			c.cC[j] = (256 - int32(wx[j])) * tr
		}
		for i := 0; i < h; i++ {
			c.rA[i] = int32(wy[i])
			c.rB[i] = int32(left[i])
			c.rC[i] = (256-int32(wy[i]))*bl + 256
		}
		c.sh = 9
	case SmoothV:
		for j := 0; j < w; j++ {
			c.cA[j] = int32(above[j])
			c.cB[j] = 0
			c.cC[j] = 0
		}
		for i := 0; i < h; i++ {
			c.rA[i] = int32(wy[i])
			c.rB[i] = 0
			c.rC[i] = (256-int32(wy[i]))*bl + 128
		}
		c.sh = 8
	default:
		for j := 0; j < w; j++ {
			c.cA[j] = 0
			c.cB[j] = int32(wx[j])
			c.cC[j] = (256 - int32(wx[j])) * tr
		}
		for i := 0; i < h; i++ {
			c.rA[i] = 0
			c.rB[i] = int32(left[i])
			c.rC[i] = 128
		}
		c.sh = 8
	}
}

func smoothPrep[P pixel.Pixel](c *smoothCoeffs, mode, w, h int, above, left []P) {
	var a, l [64]uint32
	for j := 0; j < w; j++ {
		a[j] = uint32(above[j])
	}
	for i := 0; i < h; i++ {
		l[i] = uint32(left[i])
	}
	c.setup(mode, w, h, a[:], l[:])
}

func smoothScalar[P pixel.Pixel](dst []P, stride, w, h int, c *smoothCoeffs) {
	for i := 0; i < h; i++ {
		ra, rb, rc := c.rA[i], c.rB[i], c.rC[i]
		row := dst[i*stride : i*stride+w]
		for j := range row {
			row[j] = P((ra*c.cA[j] + rb*c.cB[j] + rc + c.cC[j]) >> c.sh)
		}
	}
}

func filterIntra[P pixel.Pixel](dst []P, stride, w, h int, above, left []P, topLeft P, fmode, bitDepth int) {
	taps := &spec.Intra_Filter_Taps[fmode]
	maxV := int32(1)<<uint(bitDepth) - 1
	var p [7]int32
	for i2 := 0; i2 < h>>1; i2++ {
		y := i2 << 1
		for j4 := 0; j4 < w>>2; j4++ {
			x := j4 << 2
			if i2 == 0 {
				if x == 0 {
					p[0] = int32(topLeft)
				} else {
					p[0] = int32(above[x-1])
				}
				for k := 1; k < 5; k++ {
					p[k] = int32(above[x+k-1])
				}
			} else {
				prev := dst[(y-1)*stride:]
				if j4 == 0 {
					p[0] = int32(left[y-1])
				} else {
					p[0] = int32(prev[x-1])
				}
				for k := 1; k < 5; k++ {
					p[k] = int32(prev[x+k-1])
				}
			}
			if j4 == 0 {
				p[5], p[6] = int32(left[y]), int32(left[y+1])
			} else {
				p[5], p[6] = int32(dst[y*stride+x-1]), int32(dst[(y+1)*stride+x-1])
			}
			for k := 0; k < 8; k++ {
				t := &taps[k]
				pr := int32(t[0])*p[0] + int32(t[1])*p[1] + int32(t[2])*p[2] + int32(t[3])*p[3] +
					int32(t[4])*p[4] + int32(t[5])*p[5] + int32(t[6])*p[6]
				if pr >= 0 {
					pr = (pr + 8) >> 4
				} else {
					pr = -((-pr + 8) >> 4)
				}
				pr = min(max(pr, 0), maxV)
				dst[(y+k>>2)*stride+x+k&3] = P(pr)
			}
		}
	}
}

// FilterStrength implements the intra edge filter strength selection
// process (7.11.2.9).
func FilterStrength(w, h int, filterType bool, delta int) int {
	d := abs(delta)
	blkWh := w + h
	strength := 0
	if !filterType {
		switch {
		case blkWh <= 8:
			if d >= 56 {
				strength = 1
			}
		case blkWh <= 16:
			if d >= 40 {
				strength = 1
			}
		case blkWh <= 24:
			if d >= 8 {
				strength = 1
			}
			if d >= 16 {
				strength = 2
			}
			if d >= 32 {
				strength = 3
			}
		case blkWh <= 32:
			strength = 1
			if d >= 4 {
				strength = 2
			}
			if d >= 32 {
				strength = 3
			}
		default:
			strength = 3
		}
	} else {
		switch {
		case blkWh <= 8:
			if d >= 40 {
				strength = 1
			}
			if d >= 64 {
				strength = 2
			}
		case blkWh <= 16:
			if d >= 20 {
				strength = 1
			}
			if d >= 48 {
				strength = 2
			}
		case blkWh <= 24:
			if d >= 4 {
				strength = 3
			}
		default:
			strength = 3
		}
	}
	return strength
}

// UseUpsample implements the intra edge upsample selection process (7.11.2.10).
func UseUpsample(w, h int, filterType bool, delta int) bool {
	d := abs(delta)
	if d <= 0 || d >= 40 {
		return false
	}
	if !filterType {
		return w+h <= 16
	}
	return w+h <= 8
}

// edgeFilter filters buf[-1..sz-2] in place (7.11.2.12); buf[edgeOff] is
// spec index 0.
func edgeFilter(buf *[edgeLen]int32, sz, strength int) {
	if strength == 0 {
		return
	}
	var edge [130]int32
	copy(edge[:sz], buf[edgeOff-1:edgeOff-1+sz])
	k := &spec.Intra_Edge_Kernel[strength-1]
	k0, k1, k2, k3, k4 := int32(k[0]), int32(k[1]), int32(k[2]), int32(k[3]), int32(k[4])
	last := sz - 1
	at := func(i int) int32 { return edge[min(max(i, 0), last)] }
	for i := 1; i < sz; i++ {
		var s int32
		if i >= 2 && i+2 <= last {
			s = k0*edge[i-2] + k1*edge[i-1] + k2*edge[i] + k3*edge[i+1] + k4*edge[i+2]
		} else {
			s = k0*at(i-2) + k1*at(i-1) + k2*at(i) + k3*at(i+1) + k4*at(i+2)
		}
		buf[edgeOff+i-1] = (s + 8) >> 4
	}
}

// edgeUpsample implements 7.11.2.11 in place.
func edgeUpsample(buf *[edgeLen]int32, numPx int, maxV int32) {
	var dup [20]int32
	dup[0] = buf[edgeOff-1]
	for i := -1; i < numPx; i++ {
		dup[i+2] = buf[edgeOff+i]
	}
	dup[numPx+2] = buf[edgeOff+numPx-1]
	buf[edgeOff-2] = dup[0]
	for i := 0; i < numPx; i++ {
		s := -dup[i] + 9*dup[i+1] + 9*dup[i+2] - dup[i+3]
		s = min(max((s+8)>>4, 0), maxV)
		buf[edgeOff+2*i-1] = s
		buf[edgeOff+2*i] = dup[i+2]
	}
}

func directionalScalar[P pixel.Pixel](dst []P, stride, mode, w, h int, above, left []P, topLeft P, p *Params, bitDepth int) {
	pAngle := int(spec.Mode_To_Angle[mode]) + p.AngleDelta*spec.ANGLE_STEP
	if pAngle == 90 {
		for i := 0; i < h; i++ {
			copy(dst[i*stride:i*stride+w], above[:w])
		}
		return
	}
	if pAngle == 180 {
		for i := 0; i < h; i++ {
			v := left[i]
			row := dst[i*stride : i*stride+w]
			for j := range row {
				row[j] = v
			}
		}
		return
	}
	var ab, lb [edgeLen]int32
	n := w + h
	for i := 0; i < n; i++ {
		ab[edgeOff+i] = int32(above[i])
		lb[edgeOff+i] = int32(left[i])
	}
	ab[edgeOff-1], lb[edgeOff-1] = int32(topLeft), int32(topLeft)
	upA, upL := 0, 0
	if p.EnableEdgeFilter {
		if pAngle > 90 && pAngle < 180 && n >= 24 {
			s := lb[edgeOff]*5 + ab[edgeOff-1]*6 + ab[edgeOff]*5
			c := (s + 8) >> 4
			ab[edgeOff-1], lb[edgeOff-1] = c, c
		}
		ft := p.SmoothNeighbor
		if p.HaveAbove {
			st := FilterStrength(w, h, ft, pAngle-90)
			numPx := min(w, p.AboveInFrame) + 1
			if pAngle < 90 {
				numPx += h
			}
			edgeFilter(&ab, numPx, st)
		}
		if p.HaveLeft {
			st := FilterStrength(w, h, ft, pAngle-180)
			numPx := min(h, p.LeftInFrame) + 1
			if pAngle > 180 {
				numPx += w
			}
			edgeFilter(&lb, numPx, st)
		}
		maxV := int32(1)<<uint(bitDepth) - 1
		if UseUpsample(w, h, ft, pAngle-90) {
			upA = 1
			numPx := w
			if pAngle < 90 {
				numPx += h
			}
			edgeUpsample(&ab, numPx, maxV)
		}
		if UseUpsample(w, h, ft, pAngle-180) {
			upL = 1
			numPx := h
			if pAngle > 180 {
				numPx += w
			}
			edgeUpsample(&lb, numPx, maxV)
		}
	}
	A := ab[edgeOff-2:]
	L := lb[edgeOff-2:]
	const o = 2
	switch {
	case pAngle < 90:
		dx := int(spec.Dr_Intra_Derivative[pAngle])
		maxBaseX := (n - 1) << upA
		edgeV := P(A[o+maxBaseX])
		for i := 0; i < h; i++ {
			idx := (i + 1) * dx
			shift := int32((idx<<upA)>>1) & 0x1f
			base := idx >> (6 - upA)
			row := dst[i*stride : i*stride+w]
			j := 0
			for ; j < w && base < maxBaseX; j++ {
				row[j] = P((A[o+base]*(32-shift) + A[o+base+1]*shift + 16) >> 5)
				base += 1 << upA
			}
			for ; j < w; j++ {
				row[j] = edgeV
			}
		}
	case pAngle < 180:
		dx := int(spec.Dr_Intra_Derivative[180-pAngle])
		dy := int(spec.Dr_Intra_Derivative[pAngle-90])
		minBase := -(1 << upA)
		for i := 0; i < h; i++ {
			row := dst[i*stride : i*stride+w]
			for j := range row {
				idx := (j << 6) - (i+1)*dx
				base := idx >> (6 - upA)
				if base >= minBase {
					shift := int32((idx<<upA)>>1) & 0x1f
					row[j] = P((A[o+base]*(32-shift) + A[o+base+1]*shift + 16) >> 5)
				} else {
					idx = (i << 6) - (j+1)*dy
					base = idx >> (6 - upL)
					shift := int32((idx<<upL)>>1) & 0x1f
					row[j] = P((L[o+base]*(32-shift) + L[o+base+1]*shift + 16) >> 5)
				}
			}
		}
	default:
		dy := int(spec.Dr_Intra_Derivative[270-pAngle])
		for j := 0; j < w; j++ {
			idx := (j + 1) * dy
			shift := int32((idx<<upL)>>1) & 0x1f
			base := idx >> (6 - upL)
			for i := 0; i < h; i++ {
				b := o + base + (i << upL)
				dst[i*stride+j] = P((L[b]*(32-shift) + L[b+1]*shift + 16) >> 5)
			}
		}
	}
}

// Palette implements the palette prediction process (7.11.4): dst[i][j] =
// palette[colorMap[i*mapStride+j]]. colorMap must already point at the
// (x*4, y*4) offset of the transform block within ColorMapY/ColorMapUV.
func Palette[P pixel.Pixel](dst []P, stride, w, h int, palette []uint16, colorMap []uint8, mapStride int) {
	for i := 0; i < h; i++ {
		row := dst[i*stride : i*stride+w]
		m := colorMap[i*mapStride : i*mapStride+w]
		for j := range row {
			row[j] = P(palette[m[j]])
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
