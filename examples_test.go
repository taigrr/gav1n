package gav1n_test

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"log"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
	"github.com/taigrr/gav1n/obu"
)

// grayFrame returns a small 8-bit 4:2:0 frame with a gradient whose
// position depends on i.
func grayFrame(w, h, i int) *gav1n.Frame {
	f := &gav1n.Frame{Width: w, Height: h, BitDepth: 8, Format: gav1n.Chroma420, PTS: int64(i)}
	for p := 0; p < 3; p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = (w+1)/2, (h+1)/2
		}
		pl := &f.Planes[p]
		pl.Width, pl.Height, pl.Stride = pw, ph, pw
		pl.Pix8 = make([]uint8, pw*ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				pl.Pix8[y*pw+x] = uint8(64 + (x+y+2*i)%128)
			}
		}
	}
	return f
}

// ExampleNewEncoder encodes a few frames at constant quality and collects
// the temporal units.
func ExampleNewEncoder() {
	enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{
		Width: 64, Height: 48, Speed: 9, Quality: 30, Threads: 1,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer enc.Close()
	var packets []gav1n.Packet
	for i := 0; i < 5; i++ {
		pks, err := enc.Encode(grayFrame(64, 48, i))
		if err != nil {
			log.Fatal(err)
		}
		packets = append(packets, pks...)
	}
	pks, err := enc.Flush() // frames are delayed by the mini-GOP
	if err != nil {
		log.Fatal(err)
	}
	packets = append(packets, pks...)
	fmt.Println("packets:", len(packets), "first is key:", packets[0].Keyframe)
	// Output: packets: 5 first is key: true
}

// ExampleNewDecoder decodes temporal units (here produced by the encoder)
// and reads the frames.
func ExampleNewDecoder() {
	enc, _ := gav1n.NewEncoder(gav1n.EncoderOptions{Width: 64, Height: 48, Speed: 9, LowDelay: true})
	dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{})
	if err != nil {
		log.Fatal(err)
	}
	defer dec.Close()
	show := func() {
		for {
			f, err := dec.NextFrame()
			if errors.Is(err, gav1n.ErrNeedMoreData) {
				return // decoding may still be in flight: feed more data or Flush
			}
			if err != nil {
				log.Fatal(err)
			}
			fmt.Printf("frame pts %d: %dx%d %d-bit %v\n", f.PTS, f.Width, f.Height, f.BitDepth, f.Format)
			f.Release() // frames are pooled
		}
	}
	for i := 0; i < 3; i++ {
		pks, _ := enc.Encode(grayFrame(64, 48, i))
		for _, pk := range pks {
			if err := dec.DecodePTS(pk.Data, pk.PTS); err != nil {
				log.Fatal(err)
			}
			show()
		}
	}
	if err := dec.Flush(); err != nil { // wait for the remaining frames
		log.Fatal(err)
	}
	show()
	// Output:
	// frame pts 0: 64x48 8-bit 4:2:0
	// frame pts 1: 64x48 8-bit 4:2:0
	// frame pts 2: 64x48 8-bit 4:2:0
}

// Example_ivf writes encoder packets to an IVF container and reads them
// back.
func Example_ivf() {
	enc, _ := gav1n.NewEncoder(gav1n.EncoderOptions{Width: 32, Height: 32, Speed: 10, LowDelay: true})
	var buf bytes.Buffer
	w, err := ivf.NewWriter(&buf, ivf.Header{FourCC: [4]byte{'A', 'V', '0', '1'}, Width: 32, Height: 32,
		TimebaseDen: 30, TimebaseNum: 1})
	if err != nil {
		log.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		pks, _ := enc.Encode(grayFrame(32, 32, i))
		for _, pk := range pks {
			if err := w.WriteFrame(pk.PTS, pk.Data); err != nil {
				log.Fatal(err)
			}
		}
	}
	w.Close()
	r, err := ivf.NewReader(&buf)
	if err != nil {
		log.Fatal(err)
	}
	frames, _ := r.ReadAll()
	fmt.Println(string(r.Header.FourCC[:]), len(frames), "frames")
	// Output: AV01 2 frames
}

// Example_obu splits a temporal unit into OBUs and converts it to Annex B.
func Example_obu() {
	enc, _ := gav1n.NewEncoder(gav1n.EncoderOptions{Width: 32, Height: 32, Speed: 10, LowDelay: true})
	pks, _ := enc.Encode(grayFrame(32, 32, 0))
	obus, err := obu.Split(pks[0].Data)
	if err != nil {
		log.Fatal(err)
	}
	for _, o := range obus {
		fmt.Println(o.Header.Type)
	}
	annexB, _ := obu.LowOverheadToAnnexB([][]byte{pks[0].Data})
	fmt.Println(obu.Detect(annexB))
	// Output:
	// TEMPORAL_DELIMITER
	// SEQUENCE_HEADER
	// FRAME
	// annexb
}

// ExampleFrameFromImage converts a standard library image to an encoder
// input frame.
func ExampleFrameFromImage() {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), 128, 255})
		}
	}
	f, err := gav1n.FrameFromImage(img)
	if err != nil {
		log.Fatal(err)
	}
	enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{Width: f.Width, Height: f.Height, Speed: 9, Threads: 1})
	if err != nil {
		log.Fatal(err)
	}
	defer enc.Close()
	if _, err := enc.Encode(f); err != nil {
		log.Fatal(err)
	}
	pk, err := enc.Flush()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(f.Format, f.Planes[1].Width, f.Planes[1].Height, len(pk) > 0)
	// Output: 4:2:0 32 24 true
}

// ExampleNewFrame allocates a 10-bit frame and fills its luma plane.
func ExampleNewFrame() {
	f, err := gav1n.NewFrame(1920, 1080, 10, gav1n.Chroma420)
	if err != nil {
		log.Fatal(err)
	}
	y := f.Planes[0]
	for row := 0; row < y.Height; row++ {
		for x := 0; x < y.Width; x++ {
			y.Pix16[row*y.Stride+x] = 512
		}
	}
	fmt.Println(len(f.Planes[1].Pix16), f.Planes[2].Width)
	// Output: 518400 960
}

// ExampleDecodeIVF ranges over every frame of an IVF file.
func ExampleDecodeIVF() {
	enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{Width: 64, Height: 48, Speed: 9, Threads: 1})
	if err != nil {
		log.Fatal(err)
	}
	var file bytes.Buffer
	w, err := ivf.NewWriter(&file, ivf.Header{Width: 64, Height: 48})
	if err != nil {
		log.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		pks, err := enc.Encode(grayFrame(64, 48, i))
		if err != nil {
			log.Fatal(err)
		}
		for _, pk := range pks {
			w.WriteFrame(pk.PTS, pk.Data)
		}
	}
	pks, err := enc.Flush()
	if err != nil {
		log.Fatal(err)
	}
	for _, pk := range pks {
		w.WriteFrame(pk.PTS, pk.Data)
	}
	enc.Close()

	for f, err := range gav1n.DecodeIVF(&file, gav1n.DecoderOptions{}) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(f.PTS, f.Width, f.Height)
		f.Release()
	}
	// Output:
	// 0 64 48
	// 1 64 48
	// 2 64 48
	// 3 64 48
	// 4 64 48
}
