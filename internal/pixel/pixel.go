// Package pixel defines the sample type constraint shared by all DSP kernels.
package pixel

// Pixel is the storage type of a sample: uint8 for 8-bit streams, uint16 for
// 10/12-bit streams.
type Pixel interface{ ~uint8 | ~uint16 }

// Plane is a view of one image plane. Stride is in samples.
type Plane[P Pixel] struct {
	Pix    []P
	Stride int
	W, H   int
}

// At returns the sample offset of (x, y).
func (p *Plane[P]) Off(x, y int) int { return y*p.Stride + x }

// Clip clamps v into [0, (1<<bitDepth)-1].
func Clip(v, bitDepth int) int {
	m := (1 << uint(bitDepth)) - 1
	if v < 0 {
		return 0
	}
	if v > m {
		return m
	}
	return v
}
