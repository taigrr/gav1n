package conformance

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestFormatFromPixFmt(t *testing.T) {
	cases := map[string]Format{
		"yuv420p":     {BitDepth: 8, SubX: 1, SubY: 1},
		"yuv422p10le": {BitDepth: 10, SubX: 1},
		"yuv444p12le": {BitDepth: 12},
		"gray10le":    {BitDepth: 10, Mono: true},
		"gray":        {BitDepth: 8, Mono: true},
	}
	for s, want := range cases {
		got, err := formatFromPixFmt(s)
		if err != nil || got != want {
			t.Errorf("%s: %+v %v", s, got, err)
		}
	}
}

func TestDiff(t *testing.T) {
	f := Format{BitDepth: 10, SubX: 1, SubY: 1}
	w, h := 5, 3
	a := make([]byte, f.FrameSize(w, h))
	b := append([]byte(nil), a...)
	if m, err := Diff(f, 0, w, h, a, b); m != nil || err != nil {
		t.Fatal(m, err)
	}
	// plane 1 (3x2), sample (2,1) -> index 5
	off := (w*h + 5) * 2
	b[off+1] = 1
	m, err := Diff(f, 4, w, h, a, b)
	if err != nil || m == nil || *m != (Mismatch{Frame: 4, Plane: 1, X: 2, Y: 1, Got: 0, Want: 256}) {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := Diff(f, 0, w, h, a[:3], b); err == nil {
		t.Fatal("want size error")
	}
}

func TestReferenceAll(t *testing.T) {
	if _, err := exec.LookPath("aomdec"); err != nil {
		t.Skip("aomdec not found")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not found")
	}
	names, err := ListVectors()
	if err != nil || len(names) == 0 {
		t.Skip("no vectors")
	}
	for _, n := range names {
		t.Run(n, func(t *testing.T) {
			ref, err := Reference(n)
			if err != nil {
				t.Fatal(err)
			}
			if len(ref.Frames) == 0 {
				t.Fatal("no frames")
			}
			// cross-check against shipped per-frame md5 files when present
			if p, err := VectorPath(n + ".md5"); err == nil {
				data, _ := os.ReadFile(p)
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				if len(lines) != len(ref.Frames) {
					t.Fatalf("md5 file has %d frames, ref %d", len(lines), len(ref.Frames))
				}
				for i, l := range lines {
					got := ref.Frames[i].MD5
					if ref.Format.Mono {
						got = monoI420MD5(t, ref.Format, ref.Frames[i])
					}
					if f := strings.Fields(l); len(f) > 0 && f[0] != got {
						t.Fatalf("frame %d md5 %s, want %s", i, got, f[0])
					}
				}
			}
			// a decoder that returns the reference itself must pass
			Compare(t, n, func([]byte) ([][]byte, error) {
				var out [][]byte
				for _, rf := range ref.Frames {
					d, err := rf.Data()
					if err != nil {
						return out, err
					}
					sum := md5.Sum(d)
					if hex.EncodeToString(sum[:]) != rf.MD5 {
						t.Fatalf("cached frame corrupted: %s", rf.Path)
					}
					out = append(out, d)
				}
				return out, nil
			})
		})
	}
}

// monoI420MD5 hashes a monochrome reference frame as aomdec's md5 does:
// I420 with neutral chroma planes.
func monoI420MD5(t *testing.T, f Format, rf RefFrame) string {
	d, err := rf.Data()
	if err != nil {
		t.Fatal(err)
	}
	n := ((rf.Width + 1) / 2) * ((rf.Height + 1) / 2) * 2
	mid := 1 << (f.BitDepth - 1)
	for range n {
		if f.BitDepth > 8 {
			d = append(d, byte(mid), byte(mid>>8))
		} else {
			d = append(d, byte(mid))
		}
	}
	sum := md5.Sum(d)
	return hex.EncodeToString(sum[:])
}
