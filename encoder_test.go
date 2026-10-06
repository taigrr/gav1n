package gav1n_test

import (
	"bytes"
	"crypto/md5"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
)

func synthFrame(w, h, bd int, format gav1n.ChromaFormat, idx int) *gav1n.Frame {
	f := &gav1n.Frame{Width: w, Height: h, BitDepth: bd, Format: format, PTS: int64(idx)}
	sx, sy := 0, 0
	switch format {
	case gav1n.Chroma420, gav1n.Chroma400:
		sx, sy = 1, 1
	case gav1n.Chroma422:
		sx = 1
	}
	maxV := (1 << bd) - 1
	for p := 0; p < f.NumPlanes(); p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = (w+sx)>>sx, (h+sy)>>sy
		}
		pl := &f.Planes[p]
		pl.Width, pl.Height, pl.Stride = pw, ph, pw+3
		n := pl.Stride * ph
		if bd == 8 {
			pl.Pix8 = make([]uint8, n)
		} else {
			pl.Pix16 = make([]uint16, n)
		}
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				v := 0.5 + 0.3*math.Sin(float64(x+2*idx)/9+float64(p)) + 0.2*math.Cos(float64(y)/7)
				s := int(v * float64(maxV) * 0.9)
				s = max(0, min(maxV, s))
				if bd == 8 {
					pl.Pix8[y*pl.Stride+x] = uint8(s)
				} else {
					pl.Pix16[y*pl.Stride+x] = uint16(s)
				}
			}
		}
	}
	return f
}

func psnr(a, b *gav1n.Frame) float64 {
	var sse, cnt float64
	for p := 0; p < a.NumPlanes(); p++ {
		pa, pb := &a.Planes[p], &b.Planes[p]
		for y := 0; y < pa.Height; y++ {
			for x := 0; x < pa.Width; x++ {
				var d float64
				if a.BitDepth == 8 {
					d = float64(int(pa.Pix8[y*pa.Stride+x]) - int(pb.Pix8[y*pb.Stride+x]))
				} else {
					d = float64(int(pa.Pix16[y*pa.Stride+x]) - int(pb.Pix16[y*pb.Stride+x]))
				}
				sse += d * d
				cnt++
			}
		}
	}
	if sse == 0 {
		return 100
	}
	m := float64(int(1)<<a.BitDepth - 1)
	return 10 * math.Log10(m*m*cnt/sse)
}

func rawFrame(f *gav1n.Frame) []byte {
	var out []byte
	for p := 0; p < f.NumPlanes(); p++ {
		pl := &f.Planes[p]
		for y := 0; y < pl.Height; y++ {
			if f.BitDepth == 8 {
				out = append(out, pl.Pix8[y*pl.Stride:y*pl.Stride+pl.Width]...)
			} else {
				for _, v := range pl.Pix16[y*pl.Stride : y*pl.Stride+pl.Width] {
					out = append(out, byte(v), byte(v>>8))
				}
			}
		}
	}
	return out
}

func TestEncoderRoundTrip(t *testing.T) {
	cases := []struct {
		w, h, bd int
		format   gav1n.ChromaFormat
	}{
		{64, 48, 8, gav1n.Chroma420},
		{40, 36, 10, gav1n.Chroma444},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dbit_%v", c.bd, c.format), func(t *testing.T) {
			enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{
				Width: c.w, Height: c.h, BitDepth: c.bd, Format: c.format, Quality: 20,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(enc.SequenceHeader()) == 0 {
				t.Fatal("empty sequence header")
			}
			dec, err := gav1n.NewDecoder(gav1n.DecoderOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer dec.Close()
			var ivfBuf bytes.Buffer
			iw, err := ivf.NewWriter(&ivfBuf, ivf.Header{FourCC: [4]byte{'A', 'V', '0', '1'},
				Width: uint16(c.w), Height: uint16(c.h), TimebaseDen: 30, TimebaseNum: 1})
			if err != nil {
				t.Fatal(err)
			}
			const nFrames = 3
			var src []*gav1n.Frame
			got := 0
			hash := md5.New()
			handle := func(pkts []gav1n.Packet) {
				for _, p := range pkts {
					if len(p.Data) > 0 {
						if err := iw.WriteFrame(p.PTS, p.Data); err != nil {
							t.Fatal(err)
						}
					}
					if err := dec.Decode(p.Data); err != nil {
						t.Fatalf("decode: %v", err)
					}
					for {
						f, err := dec.NextFrame()
						if errors.Is(err, gav1n.ErrNeedMoreData) {
							break
						}
						if err != nil {
							t.Fatal(err)
						}
						if f.Width != c.w || f.Height != c.h || f.BitDepth != c.bd || f.Format != c.format {
							t.Fatalf("decoded %dx%d %d %v", f.Width, f.Height, f.BitDepth, f.Format)
						}
						ps := psnr(src[got], f)
						t.Logf("frame %d: %d bytes, PSNR %.2f", got, len(p.Data), ps)
						if ps < 30 {
							t.Errorf("frame %d PSNR %.2f < 30", got, ps)
						}
						hash.Write(rawFrame(f))
						got++
						f.Release()
					}
				}
			}
			for i := 0; i < nFrames; i++ {
				f := synthFrame(c.w, c.h, c.bd, c.format, i)
				src = append(src, f)
				pkts, err := enc.Encode(f)
				if err != nil {
					t.Fatal(err)
				}
				handle(pkts)
			}
			pkts, err := enc.Flush()
			if err != nil {
				t.Fatal(err)
			}
			handle(pkts)
			// Frames decode asynchronously; Flush makes the rest available.
			if err := dec.Flush(); err != nil {
				t.Fatal(err)
			}
			handle([]gav1n.Packet{{}})
			if got != nFrames {
				t.Fatalf("decoded %d frames, want %d", got, nFrames)
			}
			if err := iw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := enc.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := enc.Encode(src[0]); !errors.Is(err, gav1n.ErrClosed) {
				t.Errorf("Encode after Close: %v", err)
			}
			checkAomdec(t, ivfBuf.Bytes(), fmt.Sprintf("%x", hash.Sum(nil)))
		})
	}
}

func checkAomdec(t *testing.T, stream []byte, want string) {
	aomdec, err := exec.LookPath("aomdec")
	if err != nil {
		t.Log("aomdec not found; skipping oracle check")
		return
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "s.ivf")
	if err := os.WriteFile(in, stream, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(aomdec, "--rawvideo", "--md5", "-o", "-", in).CombinedOutput()
	if err != nil {
		t.Fatalf("aomdec: %v\n%s", err, out)
	}
	got := string(bytes.Fields(out)[0])
	if got != want {
		t.Errorf("aomdec md5 %s, ours %s", got, want)
	}
}

func TestEncoderRejectsMismatch(t *testing.T) {
	enc, err := gav1n.NewEncoder(gav1n.EncoderOptions{Width: 32, Height: 32})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enc.Encode(synthFrame(32, 32, 10, gav1n.Chroma420, 0)); err == nil {
		t.Error("expected error for bit depth mismatch")
	}
	if _, err := enc.Encode(synthFrame(16, 32, 8, gav1n.Chroma420, 0)); err == nil {
		t.Error("expected error for size mismatch")
	}
}
