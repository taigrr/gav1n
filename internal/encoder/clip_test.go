package encoder

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/taigrr/gav1n/internal/y4m"
)

// TestClip encodes a y4m clip given by GAV1N_Y4M (frames GAV1N_FRAMES,
// qindex GAV1N_Q, speed GAV1N_SPEED) and reports size / PSNR / speed. With
// aomdec available the output is verified against the recon.
func TestClip(t *testing.T) {
	path := os.Getenv("GAV1N_Y4M")
	if path == "" {
		t.Skip("GAV1N_Y4M not set")
	}
	envInt := func(k string, d int) int {
		if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return v
		}
		return d
	}
	nFrames := envInt("GAV1N_FRAMES", 5)
	q := envInt("GAV1N_Q", 120)
	speed := envInt("GAV1N_SPEED", 6)
	// tool ablation: GAV1N_GM=0, GAV1N_OBMC=0, GAV1N_LOCALWARP=0
	off := func(k string) bool { return os.Getenv(k) == "0" }
	if off("GAV1N_GM") || off("GAV1N_OBMC") || off("GAV1N_LOCALWARP") {
		speedTweak = func(s *speedCfg) {
			if off("GAV1N_GM") {
				s.gmSearch = 0
			}
			if off("GAV1N_OBMC") {
				s.obmc = false
			}
			if off("GAV1N_LOCALWARP") {
				s.localWarp = false
			}
		}
		defer func() { speedTweak = nil }()
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := y4m.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Header
	if h.BitDepth != 8 || h.Chroma != y4m.C420 {
		t.Skip("only 8-bit 420 here")
	}
	enc, err := New(Config{Width: h.Width, Height: h.Height, BitDepth: 8, SubX: 1, SubY: 1, Speed: speed, QIndex: q,
		KeyInt: envInt("GAV1N_KEYINT", 0), GopSize: envInt("GAV1N_GOP", 0), KeepRecon: true, Threads: envInt("GAV1N_THREADS", 0),
		AQMode: envInt("GAV1N_AQ", 0), DeltaLF: envInt("GAV1N_DELTALF", 0), QM: envInt("GAV1N_QM", 0) != 0})
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	var rawRec bytes.Buffer
	var totSSE float64
	var totN int
	total := 0
	start := time.Now()
	var buf []byte
	var srcs [][3][]byte
	addPk := func(pks []Packet) {
		for _, pk := range pks {
			tus = append(tus, pk.Data)
			total += len(pk.Data)
		}
	}
	cw, _ := h.ChromaSize()
	for i := 0; i < nFrames; i++ {
		buf, err = r.ReadFrame(buf)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		pl := h.Planes(buf)
		srcs = append(srcs, [3][]byte{append([]byte(nil), pl[0]...), append([]byte(nil), pl[1]...), append([]byte(nil), pl[2]...)})
		pic := Picture{Pix8: pl, Stride: [3]int{h.Width, cw, cw}}
		pks, err := enc.Encode(&pic, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		addPk(pks)
	}
	pks, err := enc.Flush()
	if err != nil {
		t.Fatal(err)
	}
	addPk(pks)
	for i, rf := range enc.ReconFrames() {
		for p := 0; p < 3; p++ {
			for k, v := range rf[p] {
				d := float64(srcs[i][p][k]) - float64(v)
				totSSE += d * d
				totN++
				rawRec.WriteByte(byte(v))
			}
		}
	}
	el := time.Since(start)
	if debugTiming {
		st := StageTimes()
		fmt.Printf("stages: search %v lf %v cdef %v pack %v tf/tpl %v\n", st[0], st[1], st[2], st[3], st[4])
	}
	n := len(tus)
	ps := 10 * math.Log10(255*255*float64(totN)/totSSE)
	fmt.Printf("gav1n q=%d speed=%d frames=%d bytes=%d kbps@30=%.1f psnr=%.3f fps=%.2f\n", q, speed, n, total,
		float64(total)*8*30/float64(n)/1000, ps, float64(n)/el.Seconds())
	dir := t.TempDir()
	out := filepath.Join(dir, "o.ivf")
	writeIVF(t, out, h.Width, h.Height, tus)
	if keep := os.Getenv("GAV1N_OUT"); keep != "" {
		b, _ := os.ReadFile(out)
		os.WriteFile(keep, b, 0o644)
	}
	if p, err := exec.LookPath("aomdec"); err == nil {
		yuv := filepath.Join(dir, "o.yuv")
		if b, err := exec.Command(p, "--rawvideo", "-o", yuv, out).CombinedOutput(); err != nil {
			t.Fatalf("aomdec: %v %s", err, b)
		}
		got, _ := os.ReadFile(yuv)
		if !bytes.Equal(got, rawRec.Bytes()) {
			t.Fatalf("aomdec mismatch")
		}
	}
}
