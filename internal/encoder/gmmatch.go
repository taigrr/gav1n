package encoder

import (
	"math"

	"github.com/taigrr/gav1n/internal/dsp/encdsp"
	"github.com/taigrr/gav1n/internal/pixel"
)

// Correspondence search for global motion: hierarchical block matching on a
// luma pyramid gives (current point -> reference point) pairs.

type gmPlane[P pixel.Pixel] struct {
	pix    []P
	stride int
	w, h   int
}

func gmDown[P pixel.Pixel](s gmPlane[P]) gmPlane[P] {
	w, h := s.w/2, s.h/2
	d := gmPlane[P]{pix: make([]P, w*h), stride: w, w: w, h: h}
	for y := range h {
		r0 := s.pix[2*y*s.stride:]
		r1 := s.pix[(2*y+1)*s.stride:]
		row := d.pix[y*w : (y+1)*w]
		for x := range row {
			row[x] = P((int(r0[2*x]) + int(r0[2*x+1]) + int(r1[2*x]) + int(r1[2*x+1]) + 2) >> 2)
		}
	}
	return d
}

func gmPyramid[P pixel.Pixel](base gmPlane[P], levels int) []gmPlane[P] {
	out := []gmPlane[P]{base}
	for l := 1; l <= levels; l++ {
		out = append(out, gmDown(out[l-1]))
	}
	return out
}

type gmCorr struct {
	x, y, rx, ry float64
	seg          int // index of the 32x32 error block containing the point
}

const gmSegBlock = 32

func gmLevels(w, h int) (bsz, levels int) {
	if w*h >= 640*360 {
		return 32, 2
	}
	return 16, 1
}

// gmMatch block-matches cur against ref and returns correspondences.
func gmMatch[P pixel.Pixel](cur, ref []gmPlane[P], bsz, bitDepth int) []gmCorr {
	levels := len(cur) - 1
	w, h := cur[0].w, cur[0].h
	segStride := (w + gmSegBlock - 1) / gmSegBlock
	const topRange = 10
	texThr := 3 << uint(bitDepth-8)
	var out []gmCorr
	sad := func(l, x, y, dx, dy, b int) int64 {
		c, r := &cur[l], &ref[l]
		rx, ry := x+dx, y+dy
		if rx < 0 || ry < 0 || rx+b > r.w || ry+b > r.h {
			return math.MaxInt64
		}
		return encdsp.SAD(c.pix[y*c.stride+x:], c.stride, r.pix[ry*r.stride+rx:], r.stride, b, b)
	}
	for by := 0; by+bsz <= h; by += bsz {
		for bx := 0; bx+bsz <= w; bx += bsz {
			// texture: mean absolute gradient
			c := &cur[0]
			grad := 0
			for y := by; y < by+bsz-1; y += 2 {
				row := c.pix[y*c.stride:]
				nrow := c.pix[(y+1)*c.stride:]
				for x := bx; x < bx+bsz-1; x += 2 {
					grad += abs(int(row[x+1])-int(row[x])) + abs(int(nrow[x])-int(row[x]))
				}
			}
			if grad*4 < texThr*bsz*bsz {
				continue
			}
			b := bsz >> uint(levels)
			x, y := bx>>uint(levels), by>>uint(levels)
			bestDx, bestDy := 0, 0
			best := sad(levels, x, y, 0, 0, b)
			for dy := -topRange; dy <= topRange; dy++ {
				for dx := -topRange; dx <= topRange; dx++ {
					if s := sad(levels, x, y, dx, dy, b); s < best {
						best, bestDx, bestDy = s, dx, dy
					}
				}
			}
			if best == math.MaxInt64 {
				continue
			}
			for l := levels - 1; l >= 0; l-- {
				b = bsz >> uint(l)
				x, y = bx>>uint(l), by>>uint(l)
				cx, cy := bestDx*2, bestDy*2
				best = math.MaxInt64
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						if s := sad(l, x, y, cx+dx, cy+dy, b); s < best {
							best, bestDx, bestDy = s, cx+dx, cy+dy
						}
					}
				}
				if best == math.MaxInt64 {
					break
				}
			}
			if best == math.MaxInt64 {
				continue
			}
			sub := func(cm, c0, cp int64) float64 {
				if cm == math.MaxInt64 || cp == math.MaxInt64 {
					return 0
				}
				den := cm - 2*c0 + cp
				if den <= 0 {
					return 0
				}
				return max(-0.5, min(0.5, float64(cm-cp)/float64(2*den)))
			}
			fx := sub(sad(0, bx, by, bestDx-1, bestDy, bsz), best, sad(0, bx, by, bestDx+1, bestDy, bsz))
			fy := sub(sad(0, bx, by, bestDx, bestDy-1, bsz), best, sad(0, bx, by, bestDx, bestDy+1, bsz))
			px := float64(bx) + float64(bsz)/2
			py := float64(by) + float64(bsz)/2
			out = append(out, gmCorr{x: px, y: py, rx: px + float64(bestDx) + fx, ry: py + float64(bestDy) + fy,
				seg: (int(py) / gmSegBlock * segStride) + int(px)/gmSegBlock})
		}
	}
	return out
}
