package y4m

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, c := range []Chroma{C420, C422, C444, Mono} {
		for _, bd := range []int{8, 10, 12, 16} {
			h := Header{Width: 7, Height: 5, BitDepth: bd, Chroma: c, FPSNum: 24000, FPSDen: 1001, ParNum: 1, ParDen: 1, ColorRange: "FULL"}
			var buf bytes.Buffer
			w, err := NewWriter(&buf, h)
			if err != nil {
				t.Fatal(err)
			}
			frames := make([][]byte, 3)
			for i := range frames {
				frames[i] = make([]byte, h.FrameSize())
				for j := range frames[i] {
					frames[i][j] = byte(i*31 + j)
				}
				if err := w.WriteFrame(frames[i]); err != nil {
					t.Fatal(err)
				}
			}
			r, err := NewReader(&buf)
			if err != nil {
				t.Fatal(err)
			}
			if r.Header != w.Header {
				t.Fatalf("header %+v want %+v", r.Header, w.Header)
			}
			for i := range frames {
				f, err := r.ReadFrame(nil)
				if err != nil || !bytes.Equal(f, frames[i]) {
					t.Fatalf("c=%d bd=%d frame %d: %v", c, bd, i, err)
				}
			}
			if _, err := r.ReadFrame(nil); err != io.EOF {
				t.Fatalf("want EOF, got %v", err)
			}
		}
	}
}

func TestSizes(t *testing.T) {
	h := Header{Width: 5, Height: 3, BitDepth: 10, Chroma: C420}
	if s := h.PlaneSizes(); s != [3]int{30, 12, 12} {
		t.Fatal(s)
	}
	h.Chroma = C422
	if s := h.PlaneSizes(); s != [3]int{30, 18, 18} {
		t.Fatal(s)
	}
	h.Chroma, h.BitDepth = Mono, 8
	if h.FrameSize() != 15 {
		t.Fatal(h.FrameSize())
	}
	if _, err := NewReader(bytes.NewReader([]byte("YUV4MPEG2 W0 H2\n"))); err != ErrBadHeader {
		t.Fatal(err)
	}
}

func TestFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not found")
	}
	cases := []struct {
		pixfmt string
		chroma Chroma
		bd     int
	}{
		{"yuv420p", C420, 8}, {"yuv422p", C422, 8}, {"yuv444p", C444, 8}, {"gray", Mono, 8},
		{"yuv420p10le", C420, 10}, {"yuv422p12le", C422, 12}, {"yuv444p10le", C444, 10},
	}
	dir := t.TempDir()
	for _, c := range cases {
		p := filepath.Join(dir, c.pixfmt+".y4m")
		out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=34x18",
			"-frames:v", "2", "-pix_fmt", c.pixfmt, "-strict", "-1", p).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", c.pixfmt, err, out)
		}
		data, _ := os.ReadFile(p)
		r, err := NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", c.pixfmt, err)
		}
		if r.Header.Chroma != c.chroma || r.Header.BitDepth != c.bd || r.Header.Width != 34 || r.Header.Height != 18 {
			t.Fatalf("%s: header %+v", c.pixfmt, r.Header)
		}
		n := 0
		for {
			if _, err := r.ReadFrame(nil); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", c.pixfmt, err)
			}
			n++
		}
		if n != 2 {
			t.Fatalf("%s: %d frames", c.pixfmt, n)
		}
	}
}
