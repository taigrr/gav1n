package ipred

import "github.com/taigrr/gav1n/internal/spec"

// Literal transcription of spec 7.11.2 / 7.11.4 / 7.11.5.

const refOff = 16

type refEdge [refOff + 300]int

func (e *refEdge) at(i int) int { return e[refOff+i] }
func (e *refEdge) set(i, v int) { e[refOff+i] = v }
func refAbs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
func refRound2(x, n int) int {
	if n == 0 {
		return x
	}
	return (x + (1 << (n - 1))) >> n
}
func refRound2Signed(x, n int) int {
	if x >= 0 {
		return refRound2(x, n)
	}
	return -refRound2(-x, n)
}
func refClip3(lo, hi, x int) int {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

type refCtx struct {
	AboveRow, LeftCol refEdge
	BitDepth          int
}

func (c *refCtx) clip1(x int) int { return refClip3(0, (1<<c.BitDepth)-1, x) }

func refSmWeights(log2 int) []uint8 {
	switch log2 {
	case 2:
		return spec.Sm_Weights_Tx_4x4[:]
	case 3:
		return spec.Sm_Weights_Tx_8x8[:]
	case 4:
		return spec.Sm_Weights_Tx_16x16[:]
	case 5:
		return spec.Sm_Weights_Tx_32x32[:]
	}
	return spec.Sm_Weights_Tx_64x64[:]
}

func refLog2(n int) int {
	l := 0
	for (1 << l) < n {
		l++
	}
	return l
}

func refPredict(mode, w, h int, above, left []int, topLeft int, p *Params, bitDepth int) [][]int {
	c := &refCtx{BitDepth: bitDepth}
	for i := 0; i < w+h; i++ {
		c.AboveRow.set(i, above[i])
		c.LeftCol.set(i, left[i])
	}
	c.AboveRow.set(-1, topLeft)
	c.LeftCol.set(-1, topLeft)
	log2W, log2H := refLog2(w), refLog2(h)
	pred := make([][]int, h)
	for i := range pred {
		pred[i] = make([]int, w)
	}
	switch {
	case p.UseFilterIntra:
		c.recursive(pred, w, h, p.FilterIntraMode)
	case mode >= 1 && mode <= 8:
		c.directional(pred, mode, w, h, p)
	case mode == spec.SMOOTH_PRED || mode == spec.SMOOTH_V_PRED || mode == spec.SMOOTH_H_PRED:
		c.smooth(pred, mode, log2W, log2H, w, h)
	case mode == spec.DC_PRED:
		c.dc(pred, p.HaveLeft, p.HaveAbove, log2W, log2H, w, h)
	default:
		c.basic(pred, w, h)
	}
	return pred
}

func (c *refCtx) basic(pred [][]int, w, h int) {
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			base := c.AboveRow.at(j) + c.LeftCol.at(i) - c.AboveRow.at(-1)
			pLeft := refAbs(base - c.LeftCol.at(i))
			pTop := refAbs(base - c.AboveRow.at(j))
			pTopLeft := refAbs(base - c.AboveRow.at(-1))
			if pLeft <= pTop && pLeft <= pTopLeft {
				pred[i][j] = c.LeftCol.at(i)
			} else if pTop <= pTopLeft {
				pred[i][j] = c.AboveRow.at(j)
			} else {
				pred[i][j] = c.AboveRow.at(-1)
			}
		}
	}
}

func (c *refCtx) recursive(pred [][]int, w, h, filterIntraMode int) {
	w4 := w >> 2
	h2 := h >> 1
	var p [7]int
	for i2 := 0; i2 < h2; i2++ {
		for j4 := 0; j4 < w4; j4++ {
			for i := 0; i < 7; i++ {
				if i < 5 {
					if i2 == 0 {
						p[i] = c.AboveRow.at((j4 << 2) + i - 1)
					} else if j4 == 0 && i == 0 {
						p[i] = c.LeftCol.at((i2 << 1) - 1)
					} else {
						p[i] = pred[(i2<<1)-1][(j4<<2)+i-1]
					}
				} else {
					if j4 == 0 {
						p[i] = c.LeftCol.at((i2 << 1) + i - 5)
					} else {
						p[i] = pred[(i2<<1)+i-5][(j4<<2)-1]
					}
				}
			}
			for i1 := 0; i1 < 2; i1++ {
				for j1 := 0; j1 < 4; j1++ {
					pr := 0
					for i := 0; i < 7; i++ {
						pr += int(spec.Intra_Filter_Taps[filterIntraMode][(i1<<2)+j1][i]) * p[i]
					}
					pred[(i2<<1)+i1][(j4<<2)+j1] = c.clip1(refRound2Signed(pr, spec.INTRA_FILTER_SCALE_BITS))
				}
			}
		}
	}
}

func refFilterStrength(w, h, filterType, delta int) int {
	d := refAbs(delta)
	blkWh := w + h
	strength := 0
	if filterType == 0 {
		if blkWh <= 8 {
			if d >= 56 {
				strength = 1
			}
		} else if blkWh <= 12 {
			if d >= 40 {
				strength = 1
			}
		} else if blkWh <= 16 {
			if d >= 40 {
				strength = 1
			}
		} else if blkWh <= 24 {
			if d >= 8 {
				strength = 1
			}
			if d >= 16 {
				strength = 2
			}
			if d >= 32 {
				strength = 3
			}
		} else if blkWh <= 32 {
			strength = 1
			if d >= 4 {
				strength = 2
			}
			if d >= 32 {
				strength = 3
			}
		} else {
			strength = 3
		}
	} else {
		if blkWh <= 8 {
			if d >= 40 {
				strength = 1
			}
			if d >= 64 {
				strength = 2
			}
		} else if blkWh <= 16 {
			if d >= 20 {
				strength = 1
			}
			if d >= 48 {
				strength = 2
			}
		} else if blkWh <= 24 {
			if d >= 4 {
				strength = 3
			}
		} else {
			strength = 3
		}
	}
	return strength
}

func refUpsampleSel(w, h, filterType, delta int) int {
	d := refAbs(delta)
	blkWh := w + h
	if d <= 0 || d >= 40 {
		return 0
	} else if filterType == 0 {
		if blkWh <= 16 {
			return 1
		}
		return 0
	}
	if blkWh <= 8 {
		return 1
	}
	return 0
}

func (c *refCtx) upsample(numPx, dir int) {
	buf := &c.AboveRow
	if dir == 1 {
		buf = &c.LeftCol
	}
	dup := make([]int, numPx+3)
	dup[0] = buf.at(-1)
	for i := -1; i < numPx; i++ {
		dup[i+2] = buf.at(i)
	}
	dup[numPx+2] = buf.at(numPx - 1)
	buf.set(-2, dup[0])
	for i := 0; i < numPx; i++ {
		s := -dup[i] + (9 * dup[i+1]) + (9 * dup[i+2]) - dup[i+3]
		s = c.clip1(refRound2(s, 4))
		buf.set(2*i-1, s)
		buf.set(2*i, dup[i+2])
	}
}

func (c *refCtx) edgeFilter(sz, strength, left int) {
	if strength == 0 {
		return
	}
	edge := make([]int, sz)
	for i := 0; i < sz; i++ {
		if left == 1 {
			edge[i] = c.LeftCol.at(i - 1)
		} else {
			edge[i] = c.AboveRow.at(i - 1)
		}
	}
	for i := 1; i < sz; i++ {
		s := 0
		for j := 0; j < spec.INTRA_EDGE_TAPS; j++ {
			k := refClip3(0, sz-1, i-2+j)
			s += int(spec.Intra_Edge_Kernel[strength-1][j]) * edge[k]
		}
		if left == 1 {
			c.LeftCol.set(i-1, (s+8)>>4)
		}
		if left == 0 {
			c.AboveRow.set(i-1, (s+8)>>4)
		}
	}
}

func (c *refCtx) directional(pred [][]int, mode, w, h int, p *Params) {
	haveAbove, haveLeft := p.HaveAbove, p.HaveLeft
	angleDelta := p.AngleDelta
	pAngle := int(spec.Mode_To_Angle[mode]) + angleDelta*spec.ANGLE_STEP
	upsampleAbove, upsampleLeft := 0, 0
	filterType := 0
	if p.SmoothNeighbor {
		filterType = 1
	}
	if p.EnableEdgeFilter {
		if pAngle != 90 && pAngle != 180 {
			if pAngle > 90 && pAngle < 180 && (w+h) >= 24 {
				s := c.LeftCol.at(0)*5 + c.AboveRow.at(-1)*6 + c.AboveRow.at(0)*5
				v := refRound2(s, 4)
				c.LeftCol.set(-1, v)
				c.AboveRow.set(-1, v)
			}
			if haveAbove {
				strength := refFilterStrength(w, h, filterType, pAngle-90)
				numPx := min(w, p.AboveInFrame)
				if pAngle < 90 {
					numPx += h
				}
				numPx++
				c.edgeFilter(numPx, strength, 0)
			}
			if haveLeft {
				strength := refFilterStrength(w, h, filterType, pAngle-180)
				numPx := min(h, p.LeftInFrame)
				if pAngle > 180 {
					numPx += w
				}
				numPx++
				c.edgeFilter(numPx, strength, 1)
			}
		}
		upsampleAbove = refUpsampleSel(w, h, filterType, pAngle-90)
		numPx := w
		if pAngle < 90 {
			numPx += h
		}
		if upsampleAbove == 1 {
			c.upsample(numPx, 0)
		}
		upsampleLeft = refUpsampleSel(w, h, filterType, pAngle-180)
		numPx = h
		if pAngle > 180 {
			numPx += w
		}
		if upsampleLeft == 1 {
			c.upsample(numPx, 1)
		}
	}
	var dx, dy int
	if pAngle < 90 {
		dx = int(spec.Dr_Intra_Derivative[pAngle])
	} else if pAngle > 90 && pAngle < 180 {
		dx = int(spec.Dr_Intra_Derivative[180-pAngle])
	}
	if pAngle > 90 && pAngle < 180 {
		dy = int(spec.Dr_Intra_Derivative[pAngle-90])
	} else if pAngle > 180 {
		dy = int(spec.Dr_Intra_Derivative[270-pAngle])
	}
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			switch {
			case pAngle < 90:
				idx := (i + 1) * dx
				base := (idx >> (6 - upsampleAbove)) + (j << upsampleAbove)
				shift := ((idx << upsampleAbove) >> 1) & 0x1F
				maxBaseX := (w + h - 1) << upsampleAbove
				if base < maxBaseX {
					pred[i][j] = refRound2(c.AboveRow.at(base)*(32-shift)+c.AboveRow.at(base+1)*shift, 5)
				} else {
					pred[i][j] = c.AboveRow.at(maxBaseX)
				}
			case pAngle > 90 && pAngle < 180:
				idx := (j << 6) - (i+1)*dx
				base := idx >> (6 - upsampleAbove)
				if base >= -(1 << upsampleAbove) {
					shift := ((idx << upsampleAbove) >> 1) & 0x1F
					pred[i][j] = refRound2(c.AboveRow.at(base)*(32-shift)+c.AboveRow.at(base+1)*shift, 5)
				} else {
					idx = (i << 6) - (j+1)*dy
					base = idx >> (6 - upsampleLeft)
					shift := ((idx << upsampleLeft) >> 1) & 0x1F
					pred[i][j] = refRound2(c.LeftCol.at(base)*(32-shift)+c.LeftCol.at(base+1)*shift, 5)
				}
			case pAngle > 180:
				idx := (j + 1) * dy
				base := (idx >> (6 - upsampleLeft)) + (i << upsampleLeft)
				shift := ((idx << upsampleLeft) >> 1) & 0x1F
				pred[i][j] = refRound2(c.LeftCol.at(base)*(32-shift)+c.LeftCol.at(base+1)*shift, 5)
			case pAngle == 90:
				pred[i][j] = c.AboveRow.at(j)
			default:
				pred[i][j] = c.LeftCol.at(i)
			}
		}
	}
}

func (c *refCtx) dc(pred [][]int, haveLeft, haveAbove bool, log2W, log2H, w, h int) {
	var v int
	if haveLeft && haveAbove {
		sum := 0
		for k := 0; k < h; k++ {
			sum += c.LeftCol.at(k)
		}
		for k := 0; k < w; k++ {
			sum += c.AboveRow.at(k)
		}
		sum += (w + h) >> 1
		v = sum / (w + h)
	} else if haveLeft {
		sum := 0
		for k := 0; k < h; k++ {
			sum += c.LeftCol.at(k)
		}
		v = c.clip1((sum + (h >> 1)) >> log2H)
	} else if haveAbove {
		sum := 0
		for k := 0; k < w; k++ {
			sum += c.AboveRow.at(k)
		}
		v = c.clip1((sum + (w >> 1)) >> log2W)
	} else {
		v = 1 << (c.BitDepth - 1)
	}
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			pred[i][j] = v
		}
	}
}

func (c *refCtx) smooth(pred [][]int, mode, log2W, log2H, w, h int) {
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			switch mode {
			case spec.SMOOTH_PRED:
				smWeightsX := refSmWeights(log2W)
				smWeightsY := refSmWeights(log2H)
				smoothPred := int(smWeightsY[i])*c.AboveRow.at(j) +
					(256-int(smWeightsY[i]))*c.LeftCol.at(h-1) +
					int(smWeightsX[j])*c.LeftCol.at(i) +
					(256-int(smWeightsX[j]))*c.AboveRow.at(w-1)
				pred[i][j] = refRound2(smoothPred, 9)
			case spec.SMOOTH_V_PRED:
				smWeights := refSmWeights(log2H)
				smoothPred := int(smWeights[i])*c.AboveRow.at(j) +
					(256-int(smWeights[i]))*c.LeftCol.at(h-1)
				pred[i][j] = refRound2(smoothPred, 8)
			default:
				smWeights := refSmWeights(log2W)
				smoothPred := int(smWeights[j])*c.LeftCol.at(i) +
					(256-int(smWeights[j]))*c.AboveRow.at(w-1)
				pred[i][j] = refRound2(smoothPred, 8)
			}
		}
	}
}

// refCfl: frame is CurrFrame[0] (luma), chroma is the DC predicted block,
// updated in place.
func refCfl(chroma [][]int, luma [][]int, startX, startY, w, h, subX, subY, maxLumaW, maxLumaH, alpha, bitDepth int) {
	c := &refCtx{BitDepth: bitDepth}
	L := make([][]int, h)
	lumaAvg := 0
	for i := 0; i < h; i++ {
		L[i] = make([]int, w)
		lumaY := (startY + i) << subY
		lumaY = min(lumaY, maxLumaH-(1<<subY))
		for j := 0; j < w; j++ {
			lumaX := (startX + j) << subX
			lumaX = min(lumaX, maxLumaW-(1<<subX))
			t := 0
			for dy := 0; dy <= subY; dy++ {
				for dx := 0; dx <= subX; dx++ {
					t += luma[lumaY+dy][lumaX+dx]
				}
			}
			v := t << (3 - subX - subY)
			L[i][j] = v
			lumaAvg += v
		}
	}
	lumaAvg = refRound2(lumaAvg, refLog2(w)+refLog2(h))
	for i := 0; i < h; i++ {
		for j := 0; j < w; j++ {
			dc := chroma[i][j]
			scaledLuma := refRound2Signed(alpha*(L[i][j]-lumaAvg), 6)
			chroma[i][j] = c.clip1(dc + scaledLuma)
		}
	}
}
