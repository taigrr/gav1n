package gav1n

import (
	"fmt"
	"image"
	"image/color"
)

// NewFrame allocates a zeroed frame suitable as Encoder input. 8-bit frames
// use Plane.Pix8, 10- and 12-bit frames use Plane.Pix16. Chroma planes are
// sized by rounding up, matching AV1 ((width+1)>>1 for subsampled axes).
// The frame owns its memory; Release is not needed.
func NewFrame(width, height, bitDepth int, format ChromaFormat) (*Frame, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("gav1n: invalid frame size %dx%d", width, height)
	}
	if bitDepth != 8 && bitDepth != 10 && bitDepth != 12 {
		return nil, fmt.Errorf("%w: bit depth %d", ErrUnsupported, bitDepth)
	}
	subX, subY, planes, err := chromaLayout(format)
	if err != nil {
		return nil, err
	}
	f := &Frame{Width: width, Height: height, BitDepth: bitDepth, Format: format,
		RenderWidth: width, RenderHeight: height}
	for p := 0; p < planes; p++ {
		w, h := width, height
		if p > 0 {
			w, h = (w+subX)>>subX, (h+subY)>>subY
		}
		pl := Plane{Stride: w, Width: w, Height: h}
		if bitDepth == 8 {
			pl.Pix8 = make([]uint8, w*h)
		} else {
			pl.Pix16 = make([]uint16, w*h)
		}
		f.Planes[p] = pl
	}
	return f, nil
}

func chromaLayout(format ChromaFormat) (subX, subY, planes int, err error) {
	switch format {
	case Chroma420:
		return 1, 1, 3, nil
	case Chroma422:
		return 1, 0, 3, nil
	case Chroma444:
		return 0, 0, 3, nil
	case Chroma400:
		return 1, 1, 1, nil
	}
	return 0, 0, 0, fmt.Errorf("%w: chroma format %d", ErrUnsupported, format)
}

// FrameFromImage copies img into a new 8-bit frame suitable as Encoder
// input. *image.YCbCr keeps its subsampling (4:2:0, 4:2:2 or 4:4:4) and
// *image.Gray becomes 4:0:0; every other image is converted to 4:2:0 using
// the BT.601 full-range transform of image/color, with chroma averaged over
// each 2x2 block. Use Frame.Color to signal the matching color description.
func FrameFromImage(img image.Image) (*Frame, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	switch src := img.(type) {
	case *image.YCbCr:
		format, ok := map[image.YCbCrSubsampleRatio]ChromaFormat{
			image.YCbCrSubsampleRatio420: Chroma420,
			image.YCbCrSubsampleRatio422: Chroma422,
			image.YCbCrSubsampleRatio444: Chroma444,
		}[src.SubsampleRatio]
		if ok {
			f, err := NewFrame(w, h, 8, format)
			if err != nil {
				return nil, err
			}
			copyPlane(&f.Planes[0], src.Y, src.YStride, src.YOffset(b.Min.X, b.Min.Y))
			subX, subY, _, _ := chromaLayout(format)
			cb, cr := &f.Planes[1], &f.Planes[2]
			for cy := 0; cy < cb.Height; cy++ {
				for cx := 0; cx < cb.Width; cx++ {
					o := src.COffset(b.Min.X+cx<<subX, b.Min.Y+cy<<subY)
					cb.Pix8[cy*cb.Stride+cx] = src.Cb[o]
					cr.Pix8[cy*cr.Stride+cx] = src.Cr[o]
				}
			}
			return f, nil
		}
	case *image.Gray:
		f, err := NewFrame(w, h, 8, Chroma400)
		if err != nil {
			return nil, err
		}
		copyPlane(&f.Planes[0], src.Pix, src.Stride, src.PixOffset(b.Min.X, b.Min.Y))
		return f, nil
	}
	f, err := NewFrame(w, h, 8, Chroma420)
	if err != nil {
		return nil, err
	}
	yp, up, vp := &f.Planes[0], &f.Planes[1], &f.Planes[2]
	for cy := 0; cy < up.Height; cy++ {
		for cx := 0; cx < up.Width; cx++ {
			var su, sv, n int
			for dy := 0; dy < 2; dy++ {
				y := 2*cy + dy
				if y >= h {
					break
				}
				for dx := 0; dx < 2; dx++ {
					x := 2*cx + dx
					if x >= w {
						break
					}
					r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
					yy, u, v := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(bl>>8))
					yp.Pix8[y*yp.Stride+x] = yy
					su += int(u)
					sv += int(v)
					n++
				}
			}
			up.Pix8[cy*up.Stride+cx] = uint8((su + n/2) / n)
			vp.Pix8[cy*vp.Stride+cx] = uint8((sv + n/2) / n)
		}
	}
	return f, nil
}

func copyPlane(dst *Plane, src []uint8, stride, off int) {
	for y := 0; y < dst.Height; y++ {
		copy(dst.Pix8[y*dst.Stride:y*dst.Stride+dst.Width], src[off+y*stride:])
	}
}
