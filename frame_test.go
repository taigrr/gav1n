package gav1n

import (
	"errors"
	"image"
	"image/color"
	"testing"
)

// encodeStream returns temporal units of n frames of w x h video whose
// content differs per frame.
func encodeStream(t *testing.T, w, h, n int) [][]byte {
	t.Helper()
	enc, err := NewEncoder(EncoderOptions{Width: w, Height: h, Speed: 9, Quality: 30, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	var tus [][]byte
	for i := 0; i < n; i++ {
		f, err := NewFrame(w, h, 8, Chroma420)
		if err != nil {
			t.Fatal(err)
		}
		for p := 0; p < 3; p++ {
			pl := &f.Planes[p]
			for j := range pl.Pix8 {
				pl.Pix8[j] = uint8(40 + (j*(p+1)+17*i)%160)
			}
		}
		f.PTS = int64(i)
		pk, err := enc.Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pk {
			tus = append(tus, p.Data)
		}
	}
	pk, err := enc.Flush()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pk {
		tus = append(tus, p.Data)
	}
	return tus
}

// decodeAll decodes tus and passes every output frame to use.
func decodeAll(t *testing.T, tus [][]byte, use func(*Frame)) {
	t.Helper()
	dec, err := NewDecoder(DecoderOptions{Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	drain := func() {
		for {
			f, err := dec.NextFrame()
			if errors.Is(err, ErrNeedMoreData) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			use(f)
		}
	}
	for _, tu := range tus {
		if err := dec.Decode(tu); err != nil {
			t.Fatal(err)
		}
		drain()
	}
	if err := dec.Flush(); err != nil {
		t.Fatal(err)
	}
	drain()
}

// TestFrameReleaseTwice checks Release is idempotent.
func TestFrameReleaseTwice(t *testing.T) {
	tus := encodeStream(t, 32, 32, 2)
	var frames []*Frame
	decodeAll(t, tus, func(f *Frame) { frames = append(frames, f) })
	for _, f := range frames {
		f.Release()
		f.Release()
	}
}

func TestNewFrame(t *testing.T) {
	cases := []struct {
		format    ChromaFormat
		depth     int
		planes    int
		cw, ch    int
		highDepth bool
	}{
		{Chroma420, 8, 3, 4, 3, false},
		{Chroma422, 10, 3, 4, 5, true},
		{Chroma444, 12, 3, 7, 5, true},
		{Chroma400, 8, 1, 0, 0, false},
	}
	for _, c := range cases {
		f, err := NewFrame(7, 5, c.depth, c.format)
		if err != nil {
			t.Fatal(err)
		}
		if f.NumPlanes() != c.planes {
			t.Fatalf("%v: %d planes", c.format, f.NumPlanes())
		}
		for p := 0; p < c.planes; p++ {
			pl := f.Planes[p]
			w, h := 7, 5
			if p > 0 {
				w, h = c.cw, c.ch
			}
			if pl.Width != w || pl.Height != h || pl.Stride != w {
				t.Fatalf("%v plane %d: %dx%d stride %d, want %dx%d", c.format, p, pl.Width, pl.Height, pl.Stride, w, h)
			}
			if c.highDepth && len(pl.Pix16) != w*h || !c.highDepth && len(pl.Pix8) != w*h {
				t.Fatalf("%v plane %d: wrong buffer", c.format, p)
			}
		}
	}
	for _, bad := range []struct{ w, h, d int }{{0, 4, 8}, {4, -1, 8}, {4, 4, 9}} {
		if _, err := NewFrame(bad.w, bad.h, bad.d, Chroma420); err == nil {
			t.Fatalf("NewFrame(%v) succeeded", bad)
		}
	}
	if _, err := NewFrame(4, 4, 8, ChromaFormat(99)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("bad format: %v", err)
	}
}

func TestFrameFromImage(t *testing.T) {
	r := image.Rect(4, 1, 13, 8)
	ycc := image.NewYCbCr(r, image.YCbCrSubsampleRatio422)
	for i := range ycc.Y {
		ycc.Y[i] = uint8(i)
	}
	for i := range ycc.Cb {
		ycc.Cb[i], ycc.Cr[i] = uint8(200-i), uint8(i*3)
	}
	f, err := FrameFromImage(ycc)
	if err != nil {
		t.Fatal(err)
	}
	if f.Format != Chroma422 || f.Width != 9 || f.Height != 7 {
		t.Fatalf("got %v %dx%d", f.Format, f.Width, f.Height)
	}
	back := f.Image().(*image.YCbCr)
	for y := 0; y < 7; y++ {
		for x := 0; x < 9; x++ {
			if back.YCbCrAt(x, y) != ycc.YCbCrAt(r.Min.X+x, r.Min.Y+y) {
				t.Fatalf("YCbCr pixel %d,%d differs", x, y)
			}
		}
	}

	gray := image.NewGray(image.Rect(0, 0, 5, 3))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i * 11)
	}
	if f, err = FrameFromImage(gray); err != nil || f.Format != Chroma400 {
		t.Fatalf("gray: %v %v", f.Format, err)
	}
	if string(f.Planes[0].Pix8) != string(gray.Pix) {
		t.Fatal("gray plane differs")
	}

	rgba := image.NewRGBA(image.Rect(0, 0, 5, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			rgba.Set(x, y, color.RGBA{uint8(x * 50), uint8(y * 80), 90, 255})
		}
	}
	if f, err = FrameFromImage(rgba); err != nil || f.Format != Chroma420 {
		t.Fatalf("rgba: %v", err)
	}
	if f.Planes[1].Width != 3 || f.Planes[1].Height != 2 {
		t.Fatalf("chroma %dx%d", f.Planes[1].Width, f.Planes[1].Height)
	}
	for y := 0; y < 3; y++ {
		for x := 0; x < 5; x++ {
			c := rgba.RGBAAt(x, y)
			wy, _, _ := color.RGBToYCbCr(c.R, c.G, c.B)
			if got := f.Planes[0].Pix8[y*f.Planes[0].Stride+x]; got != wy {
				t.Fatalf("luma %d,%d = %d, want %d", x, y, got, wy)
			}
		}
	}
	_, u, _ := color.RGBToYCbCr(200, 160, 90)
	if got := f.Planes[1].Pix8[1*f.Planes[1].Stride+2]; got != u {
		t.Fatalf("edge chroma %d, want %d", got, u)
	}

	if _, err := encodeOne(f); err != nil {
		t.Fatal(err)
	}
}

// encodeOne checks a converted frame is accepted by the encoder.
func encodeOne(f *Frame) ([]Packet, error) {
	enc, err := NewEncoder(EncoderOptions{Width: f.Width, Height: f.Height, Format: f.Format, Speed: 9, Threads: 1})
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	if _, err := enc.Encode(f); err != nil {
		return nil, err
	}
	return enc.Flush()
}
