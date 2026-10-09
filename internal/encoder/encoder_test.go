package encoder

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
	"github.com/taigrr/gav1n/ivf"
)

type testPic struct {
	w, h, bd, subX, subY int
	mono                 bool
	pic                  Picture
}

func synthPicture(w, h, bd, subX, subY int, mono bool, seed uint64) *testPic {
	rnd := rand.New(rand.NewPCG(seed, 99))
	tp := &testPic{w: w, h: h, bd: bd, subX: subX, subY: subY, mono: mono}
	planes := 3
	if mono {
		planes = 1
	}
	maxV := (1 << uint(bd)) - 1
	for p := 0; p < planes; p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = (w+subX)>>uint(subX), (h+subY)>>uint(subY)
		}
		vals := make([]int, pw*ph)
		cx, cy := rnd.Float64()*float64(pw), rnd.Float64()*float64(ph)
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				v := 0.5 + 0.25*math.Sin(float64(x)*0.09+float64(p)) + 0.15*math.Cos(float64(y)*0.13)
				if (x/12+y/9)%5 == 0 {
					v += 0.2
				}
				d := math.Hypot(float64(x)-cx, float64(y)-cy)
				if d < float64(min(pw, ph))/4 {
					v = 0.15 + 0.002*float64(x)
				}
				v += (rnd.Float64() - 0.5) * 0.04
				vals[y*pw+x] = min(max(int(v*float64(maxV)), 0), maxV)
			}
		}
		tp.pic.Stride[p] = pw
		if bd == 8 {
			b := make([]uint8, pw*ph)
			for i, v := range vals {
				b[i] = uint8(v)
			}
			tp.pic.Pix8[p] = b
		} else {
			b := make([]uint16, pw*ph)
			for i, v := range vals {
				b[i] = uint16(v)
			}
			tp.pic.Pix16[p] = b
		}
	}
	return tp
}

func decodeOurs(t *testing.T, tus [][]byte) []*decoder.Frame {
	t.Helper()
	d := decoder.New(decoder.Options{})
	var out []*decoder.Frame
	for i, tu := range tus {
		if err := d.Decode(tu); err != nil {
			t.Fatalf("decode tu %d: %v", i, err)
		}
		for _, o := range d.Outputs() {
			out = append(out, o.Frame)
		}
	}
	if err := d.Drain(); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, o := range d.Outputs() {
		out = append(out, o.Frame)
	}
	return out
}

func comparePlane(t *testing.T, name string, rec []uint16, w, h int, f *decoder.Frame, p int) {
	t.Helper()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var v uint16
			if f.BitDepth == 8 {
				v = uint16(f.Pix8[p][y*f.Stride[p]+x])
			} else {
				v = f.Pix16[p][y*f.Stride[p]+x]
			}
			if v != rec[y*w+x] {
				t.Fatalf("%s plane %d mismatch at (%d,%d): dec %d enc %d", name, p, x, y, v, rec[y*w+x])
			}
		}
	}
}

func psnr(tp *testPic, enc *Encoder) float64 {
	var sse float64
	n := 0
	maxV := float64(int(1)<<uint(tp.bd) - 1)
	planes := 3
	if tp.mono {
		planes = 1
	}
	for p := 0; p < planes; p++ {
		rec, w, h := enc.Recon(p)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				var s float64
				if tp.bd == 8 {
					s = float64(tp.pic.Pix8[p][y*tp.pic.Stride[p]+x])
				} else {
					s = float64(tp.pic.Pix16[p][y*tp.pic.Stride[p]+x])
				}
				d := s - float64(rec[y*w+x])
				sse += d * d
				n++
			}
		}
	}
	if sse == 0 {
		return 99
	}
	return 10 * math.Log10(maxV*maxV*float64(n)/sse)
}

// rawRecon serialises the encoder recon like aomdec --rawvideo.
func rawRecon(enc *Encoder, planes, bd int) []byte {
	var buf bytes.Buffer
	for p := 0; p < planes; p++ {
		rec, _, _ := enc.Recon(p)
		for _, v := range rec {
			if bd == 8 {
				buf.WriteByte(byte(v))
			} else {
				buf.WriteByte(byte(v))
				buf.WriteByte(byte(v >> 8))
			}
		}
	}
	return buf.Bytes()
}

func writeIVF(t *testing.T, path string, w, h int, tus [][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	iw, err := ivf.NewWriter(f, ivf.Header{FourCC: ivf.FourCCAV1, Width: uint16(w), Height: uint16(h), TimebaseDen: 30, TimebaseNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i, tu := range tus {
		if err := iw.WriteFrame(int64(i), tu); err != nil {
			t.Fatal(err)
		}
	}
	if err := iw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func checkExternal(t *testing.T, ivfPath string, want []byte, mono bool) {
	t.Helper()
	dir := filepath.Dir(ivfPath)
	if p, err := exec.LookPath("aomdec"); err == nil {
		out := filepath.Join(dir, "aom.yuv")
		cmd := exec.Command(p, "--rawvideo", "-o", out, ivfPath)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("aomdec: %v\n%s", err, b)
		}
		got, _ := os.ReadFile(out)
		if mono {
			got = got[:len(want)]
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("aomdec output differs from encoder recon (%d vs %d bytes)", len(got), len(want))
		}
	}
	if p, err := exec.LookPath("dav1d"); err == nil {
		out := filepath.Join(dir, "dav1d.yuv")
		cmd := exec.Command(p, "-q", "-i", ivfPath, "-o", out)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("dav1d: %v\n%s", err, b)
		}
		got, _ := os.ReadFile(out)
		if mono {
			got = got[:min(len(got), len(want))]
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("dav1d output differs from encoder recon (%d vs %d bytes)", len(got), len(want))
		}
	}
}

func runIntraCase(t *testing.T, w, h, bd, subX, subY int, mono bool, q, speed int) {
	tp := synthPicture(w, h, bd, subX, subY, mono, uint64(w*h+q))
	enc, err := New(Config{Width: w, Height: h, BitDepth: bd, SubX: subX, SubY: subY, Mono: mono, Speed: speed, QIndex: q})
	if err != nil {
		t.Fatal(err)
	}
	tu, err := enc.EncodeFrame(&tp.pic)
	if err != nil {
		t.Fatal(err)
	}
	frames := decodeOurs(t, [][]byte{tu})
	if len(frames) != 1 {
		t.Fatalf("got %d frames", len(frames))
	}
	planes := 3
	if mono {
		planes = 1
	}
	for p := 0; p < planes; p++ {
		rec, pw, ph := enc.Recon(p)
		comparePlane(t, "ours", rec, pw, ph, frames[0], p)
	}
	t.Logf("%dx%d bd%d ss%d%d q%d s%d: %d bytes, psnr %.2f", w, h, bd, subX, subY, q, speed, len(tu), psnr(tp, enc))
	dir := t.TempDir()
	path := filepath.Join(dir, "out.ivf")
	writeIVF(t, path, w, h, [][]byte{tu})
	if !mono {
		checkExternal(t, path, rawRecon(enc, planes, bd), mono)
	}
}

func TestIntraBasic(t *testing.T) {
	cases := []struct {
		w, h, bd, sx, sy int
		mono             bool
		q, speed         int
	}{
		{64, 64, 8, 1, 1, false, 100, 8},
		{96, 80, 8, 1, 1, false, 60, 6},
		{77, 53, 8, 1, 1, false, 140, 4},
		{130, 70, 10, 1, 1, false, 90, 8},
		{64, 48, 8, 0, 0, false, 120, 8},
		{40, 40, 8, 1, 0, false, 120, 8},
		{33, 17, 8, 1, 1, false, 0, 8},
		{64, 64, 12, 1, 1, false, 80, 8},
		{50, 30, 8, 1, 1, true, 100, 8},
		{128, 96, 8, 1, 1, false, 30, 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_bd%d_%d%d_q%d_s%d", c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed), func(t *testing.T) {
			runIntraCase(t, c.w, c.h, c.bd, c.sx, c.sy, c.mono, c.q, c.speed)
		})
	}
}

// shiftedPicture returns tp's content translated by (dx, dy) with edge clamp.
func shiftedPicture(tp *testPic, dx, dy int) *testPic {
	out := *tp
	out.pic = Picture{}
	planes := 3
	if tp.mono {
		planes = 1
	}
	for p := 0; p < planes; p++ {
		pw, ph := tp.w, tp.h
		sdx, sdy := dx, dy
		if p > 0 {
			pw, ph = (tp.w+tp.subX)>>uint(tp.subX), (tp.h+tp.subY)>>uint(tp.subY)
			sdx, sdy = dx>>uint(tp.subX), dy>>uint(tp.subY)
		}
		out.pic.Stride[p] = pw
		get := func(x, y int) int {
			x = min(max(x-sdx, 0), pw-1)
			y = min(max(y-sdy, 0), ph-1)
			if tp.bd == 8 {
				return int(tp.pic.Pix8[p][y*pw+x])
			}
			return int(tp.pic.Pix16[p][y*pw+x])
		}
		if tp.bd == 8 {
			b := make([]uint8, pw*ph)
			for y := 0; y < ph; y++ {
				for x := 0; x < pw; x++ {
					b[y*pw+x] = uint8(get(x, y))
				}
			}
			out.pic.Pix8[p] = b
		} else {
			b := make([]uint16, pw*ph)
			for y := 0; y < ph; y++ {
				for x := 0; x < pw; x++ {
					b[y*pw+x] = uint16(get(x, y))
				}
			}
			out.pic.Pix16[p] = b
		}
	}
	return &out
}

func runInterCase(t *testing.T, w, h, bd, subX, subY int, mono bool, q, speed, frames int) {
	base := synthPicture(w, h, bd, subX, subY, mono, uint64(w+h))
	enc, err := New(Config{Width: w, Height: h, BitDepth: bd, SubX: subX, SubY: subY, Mono: mono, Speed: speed, QIndex: q})
	if err != nil {
		t.Fatal(err)
	}
	planes := 3
	if mono {
		planes = 1
	}
	var tus [][]byte
	var recons [][][]uint16
	var raw bytes.Buffer
	total := 0
	for i := 0; i < frames; i++ {
		tp := shiftedPicture(base, 2*i, i)
		tu, err := enc.EncodeFrame(&tp.pic)
		if err != nil {
			t.Fatal(err)
		}
		tus = append(tus, tu)
		total += len(tu)
		var rp [][]uint16
		for p := 0; p < planes; p++ {
			rec, _, _ := enc.Recon(p)
			rp = append(rp, rec)
		}
		recons = append(recons, rp)
		raw.Write(rawRecon(enc, planes, bd))
	}
	dec := decodeOurs(t, tus)
	if len(dec) != frames {
		t.Fatalf("decoded %d frames, want %d", len(dec), frames)
	}
	for i := range dec {
		for p := 0; p < planes; p++ {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
		}
	}
	t.Logf("%dx%d bd%d q%d s%d frames %d: %d bytes (key %d)", w, h, bd, q, speed, frames, total, len(tus[0]))
	if !mono {
		dir := t.TempDir()
		path := filepath.Join(dir, "out.ivf")
		writeIVF(t, path, w, h, tus)
		checkExternal(t, path, raw.Bytes(), mono)
	}
}

func TestInterBasic(t *testing.T) {
	cases := []struct {
		w, h, bd, sx, sy int
		mono             bool
		q, speed, n      int
	}{
		{64, 64, 8, 1, 1, false, 100, 8, 3},
		{96, 72, 8, 1, 1, false, 60, 6, 4},
		{77, 53, 8, 1, 1, false, 140, 4, 3},
		{80, 48, 10, 1, 1, false, 90, 8, 3},
		{48, 40, 8, 0, 0, false, 120, 8, 3},
		{40, 40, 8, 1, 0, false, 120, 8, 3},
		{33, 17, 8, 1, 1, false, 0, 8, 2},
		{50, 30, 8, 1, 1, true, 100, 8, 3},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_bd%d_%d%d_q%d_s%d", c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed), func(t *testing.T) {
			runInterCase(t, c.w, c.h, c.bd, c.sx, c.sy, c.mono, c.q, c.speed, c.n)
		})
	}
}

func runGopCase(t *testing.T, w, h, bd, subX, subY int, q, speed, frames, gop, keyInt int) {
	base := synthPicture(w, h, bd, subX, subY, false, uint64(w*3+h))
	enc, err := New(Config{Width: w, Height: h, BitDepth: bd, SubX: subX, SubY: subY, Speed: speed, QIndex: q,
		GopSize: gop, KeyInt: keyInt, KeepRecon: true})
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	total := 0
	for i := 0; i < frames; i++ {
		tp := shiftedPicture(base, 2*i, i)
		pks, err := enc.Encode(&tp.pic, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		for _, pk := range pks {
			tus = append(tus, pk.Data)
			total += len(pk.Data)
		}
	}
	pks, err := enc.Flush()
	if err != nil {
		t.Fatal(err)
	}
	for _, pk := range pks {
		tus = append(tus, pk.Data)
		total += len(pk.Data)
	}
	if len(tus) != frames {
		t.Fatalf("got %d packets, want %d", len(tus), frames)
	}
	recons := enc.ReconFrames()
	dec := decodeOurs(t, tus)
	if len(dec) != frames {
		t.Fatalf("decoded %d frames, want %d", len(dec), frames)
	}
	var raw bytes.Buffer
	for i := range dec {
		for p := 0; p < 3; p++ {
			_, pw, ph := enc.Recon(p)
			comparePlane(t, fmt.Sprintf("frame %d", i), recons[i][p], pw, ph, dec[i], p)
			for _, v := range recons[i][p] {
				raw.WriteByte(byte(v))
				if bd > 8 {
					raw.WriteByte(byte(v >> 8))
				}
			}
		}
	}
	t.Logf("%dx%d q%d s%d gop%d frames %d: %d bytes", w, h, q, speed, gop, frames, total)
	dir := t.TempDir()
	path := filepath.Join(dir, "out.ivf")
	writeIVF(t, path, w, h, tus)
	checkExternal(t, path, raw.Bytes(), false)
}

func TestGop(t *testing.T) {
	cases := []struct{ w, h, bd, sx, sy, q, speed, n, gop, key int }{
		{64, 64, 8, 1, 1, 100, 8, 9, 4, 0},
		{96, 72, 8, 1, 1, 80, 6, 17, 8, 0},
		{77, 53, 10, 1, 1, 120, 8, 12, 16, 0},
		{48, 40, 8, 0, 0, 120, 8, 10, 4, 6},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d_gop%d_n%d", c.w, c.h, c.gop, c.n), func(t *testing.T) {
			runGopCase(t, c.w, c.h, c.bd, c.sx, c.sy, c.q, c.speed, c.n, c.gop, c.key)
		})
	}
}

func TestTilesThreads(t *testing.T) {
	w, h := 200, 150
	base := synthPicture(w, h, 8, 1, 1, false, 5)
	for _, threads := range []int{1, 4} {
		enc, err := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 100,
			GopSize: 4, KeepRecon: true, TileColsLog2: 1, TileRowsLog2: 1, Threads: threads})
		if err != nil {
			t.Fatal(err)
		}
		var tus [][]byte
		for i := 0; i < 5; i++ {
			tp := shiftedPicture(base, i, i)
			pks, err := enc.Encode(&tp.pic, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, pk := range pks {
				tus = append(tus, pk.Data)
			}
		}
		pks, _ := enc.Flush()
		for _, pk := range pks {
			tus = append(tus, pk.Data)
		}
		recons := enc.ReconFrames()
		dec := decodeOurs(t, tus)
		if len(dec) != 5 {
			t.Fatalf("decoded %d", len(dec))
		}
		var raw bytes.Buffer
		for i := range dec {
			for p := 0; p < 3; p++ {
				_, pw, ph := enc.Recon(p)
				comparePlane(t, fmt.Sprintf("threads %d frame %d", threads, i), recons[i][p], pw, ph, dec[i], p)
				for _, v := range recons[i][p] {
					raw.WriteByte(byte(v))
				}
			}
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "out.ivf")
		writeIVF(t, path, w, h, tus)
		checkExternal(t, path, raw.Bytes(), false)
	}
}

func TestRowMTDeterministic(t *testing.T) {
	w, h := 200, 200
	base := synthPicture(w, h, 8, 1, 1, false, 9)
	var outs [][]byte
	for _, threads := range []int{1, 6} {
		enc, err := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 90,
			GopSize: 4, Threads: threads, TileColsLog2: 0, TileRowsLog2: 0})
		if err != nil {
			t.Fatal(err)
		}
		enc.cfg.TileColsLog2, enc.cfg.TileRowsLog2 = 0, 0
		var all []byte
		var tus [][]byte
		for i := 0; i < 5; i++ {
			tp := shiftedPicture(base, i, 2*i)
			pks, err := enc.Encode(&tp.pic, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, pk := range pks {
				all = append(all, pk.Data...)
				tus = append(tus, pk.Data)
			}
		}
		pks, _ := enc.Flush()
		for _, pk := range pks {
			all = append(all, pk.Data...)
			tus = append(tus, pk.Data)
		}
		if dec := decodeOurs(t, tus); len(dec) != 5 {
			t.Fatalf("decoded %d", len(dec))
		}
		outs = append(outs, all)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatalf("row-MT output differs from single-threaded (%d vs %d bytes)", len(outs[0]), len(outs[1]))
	}
}

func TestFrameParallelDeterministic(t *testing.T) {
	w, h := 160, 128
	base := synthPicture(w, h, 8, 1, 1, false, 13)
	var outs [][]byte
	for _, ft := range []string{"1", "3"} {
		t.Setenv("GAV1N_FRAMETHREADS", ft)
		enc, err := New(Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 100,
			GopSize: 8, Threads: 6, KeepRecon: true})
		if err != nil {
			t.Fatal(err)
		}
		var all []byte
		var tus [][]byte
		for i := 0; i < 12; i++ {
			tp := shiftedPicture(base, i, i)
			pks, err := enc.Encode(&tp.pic, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, pk := range pks {
				all = append(all, pk.Data...)
				tus = append(tus, pk.Data)
			}
		}
		pks, _ := enc.Flush()
		for _, pk := range pks {
			all = append(all, pk.Data...)
			tus = append(tus, pk.Data)
		}
		recons := enc.ReconFrames()
		dec := decodeOurs(t, tus)
		if len(dec) != 12 || len(recons) != 12 {
			t.Fatalf("decoded %d recons %d", len(dec), len(recons))
		}
		for i := range dec {
			for p := 0; p < 3; p++ {
				_, pw, ph := enc.Recon(p)
				comparePlane(t, fmt.Sprintf("ft %s frame %d", ft, i), recons[i][p], pw, ph, dec[i], p)
			}
		}
		outs = append(outs, all)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatalf("frame-parallel output differs (%d vs %d bytes)", len(outs[0]), len(outs[1]))
	}
}
