package encoder

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

func noisyClip(n, w, h, bd int, sigma float64) []*testPic {
	var out []*testPic
	rnd := rand.New(rand.NewPCG(7, 11))
	base := synthPicture(w, h, bd, 1, 1, false, 3)
	maxV := (1 << uint(bd)) - 1
	// flatten the left half so that the noise is measurable
	for p := 0; p < 3; p++ {
		st := base.pic.Stride[p]
		for y := 0; y*st < len(base.pic.Pix8[p])+len(base.pic.Pix16[p]); y++ {
			for x := 0; x < st/2; x++ {
				v := (60 + x/2 + y/3 + 40*p) << uint(bd-8)
				if bd == 8 {
					base.pic.Pix8[p][y*st+x] = uint8(v)
				} else {
					base.pic.Pix16[p][y*st+x] = uint16(v)
				}
			}
		}
	}
	for i := 0; i < n; i++ {
		tp := &testPic{w: w, h: h, bd: bd, subX: 1, subY: 1}
		tp.pic.Stride = base.pic.Stride
		for p := 0; p < 3; p++ {
			sg := sigma * float64(int(1)<<uint(bd-8))
			if p > 0 {
				sg /= 2
			}
			if bd == 8 {
				b := append([]uint8(nil), base.pic.Pix8[p]...)
				for k := range b {
					b[k] = uint8(min(max(int(b[k])+int(rnd.NormFloat64()*sg)+i, 0), maxV))
				}
				tp.pic.Pix8[p] = b
			} else {
				b := append([]uint16(nil), base.pic.Pix16[p]...)
				for k := range b {
					b[k] = uint16(min(max(int(b[k])+int(rnd.NormFloat64()*sg)+i, 0), maxV))
				}
				tp.pic.Pix16[p] = b
			}
		}
		out = append(out, tp)
	}
	return out
}

func frameBytes(f *decoder.Frame, w, h int) []byte {
	var buf bytes.Buffer
	for p := 0; p < 3; p++ {
		pw, ph := w, h
		if p > 0 {
			pw, ph = (w+1)>>1, (h+1)>>1
		}
		for y := 0; y < ph; y++ {
			for x := 0; x < pw; x++ {
				if f.BitDepth == 8 {
					buf.WriteByte(f.Pix8[p][y*f.Stride[p]+x])
				} else {
					v := f.Pix16[p][y*f.Stride[p]+x]
					buf.WriteByte(byte(v))
					buf.WriteByte(byte(v >> 8))
				}
			}
		}
	}
	return buf.Bytes()
}

// runTools encodes pics with cfg and checks the encoder recon against our
// decoder and aomdec, and (with grain) the grain output against aomdec.
// It returns the decoded outputs.
func runTools(t *testing.T, cfg Config, pics []*testPic) []decoder.Output {
	t.Helper()
	tp0 := pics[0]
	cfg.Width, cfg.Height, cfg.BitDepth, cfg.SubX, cfg.SubY = tp0.w, tp0.h, tp0.bd, 1, 1
	cfg.KeepRecon = true
	enc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var tus [][]byte
	for i, tp := range pics {
		pk, err := enc.Encode(&tp.pic, int64(i))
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
	recon := enc.ReconFrames()
	d := decoder.New(decoder.Options{})
	var outs []decoder.Output
	for _, tu := range tus {
		if err := d.Decode(tu); err != nil {
			t.Fatal(err)
		}
		outs = append(outs, d.Outputs()...)
	}
	if err := d.Drain(); err != nil {
		t.Fatal(err)
	}
	outs = append(outs, d.Outputs()...)
	if len(outs) != len(pics) || len(recon) != len(pics) {
		t.Fatalf("got %d outputs %d recons, want %d", len(outs), len(recon), len(pics))
	}
	var raw, grain bytes.Buffer
	for i, o := range outs {
		fw, fh := o.Frame.Width, o.Frame.Height
		for p := 0; p < 3; p++ {
			pw, ph := fw, fh
			if p > 0 {
				pw, ph = (pw+1)>>1, (ph+1)>>1
			}
			if len(recon[i][p]) != pw*ph {
				t.Fatalf("frame %d plane %d: recon has %d samples, decoder frame %dx%d", i, p, len(recon[i][p]), fw, fh)
			}
			comparePlane(t, fmt.Sprintf("frame %d", i), recon[i][p], pw, ph, o.Frame, p)
		}
		raw.Write(frameBytes(o.Frame, fw, fh))
		g := o.Frame
		if o.ApplyGrain {
			if g, err = decoder.ApplyFilmGrain(o); err != nil {
				t.Fatal(err)
			}
		}
		grain.Write(frameBytes(g, fw, fh))
	}
	aom, err := exec.LookPath("aomdec")
	if err != nil {
		return outs
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "out.ivf")
	writeIVF(t, path, tp0.w, tp0.h, tus)
	for _, mode := range []string{"--skip-film-grain", ""} {
		yuv := filepath.Join(dir, "aom.yuv")
		args := []string{"--rawvideo", "-o", yuv, path}
		want := raw.Bytes()
		if mode != "" {
			args = append([]string{mode}, args...)
		} else {
			want = grain.Bytes()
		}
		if b, err := exec.Command(aom, args...).CombinedOutput(); err != nil {
			t.Fatalf("aomdec %s: %v\n%s", mode, err, b)
		}
		got, _ := os.ReadFile(yuv)
		if !bytes.Equal(got, want) {
			t.Fatalf("aomdec %q output differs (%d vs %d bytes)", mode, len(got), len(want))
		}
	}
	return outs
}

func TestFilmGrainEstimate(t *testing.T) {
	for _, bd := range []int{8, 10} {
		for _, th := range []int{1, 4} {
			pics := noisyClip(6, 160, 96, bd, 6)
			outs := runTools(t, Config{Speed: 8, QIndex: 120, Threads: th, GopSize: 4,
				ToolConfig: ToolConfig{FilmGrain: true}}, pics)
			n := 0
			for _, o := range outs {
				if o.ApplyGrain {
					n++
				}
			}
			if n == 0 {
				t.Fatalf("bd %d: no frame carries film grain", bd)
			}
			g := outs[0].FilmGrain
			if g.NumYPoints == 0 {
				t.Fatalf("bd %d: no luma scaling points", bd)
			}
		}
	}
}

func TestFilmGrainTable(t *testing.T) {
	tab := `filmgrn1
E 0 9223372036854775807 1 1234 1
	p 3 7 0 11 0 1 128 192 256 128 192 256
	sY 2  0 20 255 40
	sCb 1 128 10
	sCr 1 100 12
	cY 4 -2 1 0 3 -1 2 0 1 0 -3 4 -5 8 9 1 2 -9 3 0 1 2 5 9
	cCb 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 20
	cCr 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0
`
	path := filepath.Join(t.TempDir(), "grain.tbl")
	os.WriteFile(path, []byte(tab), 0o644)
	pics := noisyClip(4, 128, 64, 8, 2)
	outs := runTools(t, Config{Speed: 9, QIndex: 100, Threads: 1, ToolConfig: ToolConfig{FilmGrainTable: path}}, pics)
	for i, o := range outs {
		if !o.ApplyGrain || o.FilmGrain.NumYPoints != 2 || o.FilmGrain.NumCbPoints != 1 || o.FilmGrain.NumCrPoints != 1 {
			t.Fatalf("frame %d: grain %+v", i, o.FilmGrain)
		}
	}
}

func TestDenoiseOnly(t *testing.T) {
	pics := noisyClip(3, 128, 64, 8, 8)
	outs := runTools(t, Config{Speed: 9, QIndex: 100, Threads: 1, ToolConfig: ToolConfig{DenoiseLevel: 25}}, pics)
	for _, o := range outs {
		if o.ApplyGrain {
			t.Fatal("unexpected grain")
		}
	}
}

func TestResilienceTools(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"errres", Config{GopSize: 4, ToolConfig: ToolConfig{ErrorResilient: true}}},
		{"sframe", Config{ToolConfig: ToolConfig{SwitchFrameInterval: 3}}},
		{"shortrefs", Config{GopSize: 4, ToolConfig: ToolConfig{ShortRefs: true}}},
		{"shortrefs-ld", Config{ToolConfig: ToolConfig{ShortRefs: true, ErrorResilient: true}}},
	}
	for _, c := range cases {
		for _, bd := range []int{8, 10} {
			for _, th := range []int{1, 4} {
				t.Run(c.name, func(t *testing.T) {
					cfg := c.cfg
					cfg.Speed, cfg.QIndex, cfg.Threads = 8, 90, th
					runTools(t, cfg, noisyClip(8, 128, 80, bd, 1))
				})
			}
		}
	}
}

func TestStillPicture(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		for _, bd := range []int{8, 10} {
			cfg := Config{Speed: 8, QIndex: 60, Threads: 1, ToolConfig: ToolConfig{StillPicture: true, ReducedStillHeader: reduced}}
			runTools(t, cfg, noisyClip(1, 96, 64, bd, 1))
		}
	}
	enc, _ := New(Config{Width: 64, Height: 64, BitDepth: 8, SubX: 1, SubY: 1, ToolConfig: ToolConfig{StillPicture: true}})
	pics := noisyClip(2, 64, 64, 8, 0)
	if _, err := enc.Encode(&pics[0].pic, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := enc.Encode(&pics[1].pic, 1); err == nil {
		t.Fatal("second still picture accepted")
	}
}

func TestSuperres(t *testing.T) {
	for _, bd := range []int{8, 10, 12} {
		for _, th := range []int{1, 4} {
			for _, mode := range []int{1, 2} {
				cfg := Config{Speed: 8, QIndex: 180, Threads: th, GopSize: 4, KeyInt: 4,
					ToolConfig: ToolConfig{SuperresMode: mode, SuperresDenom: 12, SuperresQThresh: 100}}
				runTools(t, cfg, noisyClip(6, 200, 72, bd, 1))
			}
		}
	}
}

func TestSuperresInter(t *testing.T) {
	for _, bd := range []int{8, 10, 12} {
		for _, th := range []int{1, 4} {
			for _, mode := range []int{1, 2} {
				cfg := Config{Speed: 8, QIndex: 180, Threads: th, GopSize: 4, KeyInt: 9,
					ToolConfig: ToolConfig{SuperresMode: mode, SuperresDenom: 13, SuperresQThresh: 100}}
				before := superresInterFrames.Load()
				runTools(t, cfg, noisyClip(9, 200, 72, bd, 1))
				if superresInterFrames.Load() == before {
					t.Fatal("no superres inter frames coded")
				}
			}
		}
	}
}

func TestResize(t *testing.T) {
	for _, bd := range []int{8, 10, 12} {
		for _, th := range []int{1, 4} {
			for _, tc := range []ToolConfig{
				{ResizeMode: 1, ResizeDenom: 12, ResizeKFDenom: 8},
				{ResizeMode: 1, ResizeDenom: 16, ResizeKFDenom: 10},
				{ResizeMode: 2},
				{ResizeMode: 2, SuperresMode: 1, SuperresDenom: 11},
			} {
				for _, gop := range []int{1, 4} {
					cfg := Config{Speed: 8, QIndex: 150, Threads: th, GopSize: gop, KeyInt: 12, ToolConfig: tc}
					outs := runTools(t, cfg, noisyClip(10, 200, 104, bd, 1))
					sizes := map[[2]int]bool{}
					for _, o := range outs {
						sizes[[2]int{o.Frame.Width, o.Frame.Height}] = true
					}
					if len(sizes) < 2 {
						t.Fatalf("%+v: frame sizes %v, want a size change", tc, sizes)
					}
				}
			}
		}
	}
}

func TestResizeDynamic(t *testing.T) {
	cfg := Config{Speed: 9, Threads: 2, GopSize: 1, RateControl: RCCBR, BitrateKbps: 20,
		ToolConfig: ToolConfig{ResizeMode: 3}}
	outs := runTools(t, cfg, noisyClip(30, 200, 104, 8, 2))
	sizes := map[[2]int]bool{}
	for _, o := range outs {
		sizes[[2]int{o.Frame.Width, o.Frame.Height}] = true
	}
	if len(sizes) < 2 {
		t.Fatalf("frame sizes %v, want a size change", sizes)
	}
}

// TestResizeThreadsDeterministic checks byte equality across thread counts
// with resized and superres frames in the GOP pipeline.
func TestResizeThreadsDeterministic(t *testing.T) {
	pics := noisyClip(10, 200, 104, 8, 1)
	var outs [][]byte
	for _, th := range []int{1, 4, 8} {
		cfg := Config{Width: 200, Height: 104, BitDepth: 8, SubX: 1, SubY: 1, Speed: 8, QIndex: 150, Threads: th,
			GopSize: 4, ToolConfig: ToolConfig{ResizeMode: 2, SuperresMode: 2, SuperresQThresh: 100}}
		enc, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var all []byte
		for i, tp := range pics {
			pk, err := enc.Encode(&tp.pic, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range pk {
				all = append(all, p.Data...)
			}
		}
		pk, err := enc.Flush()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pk {
			all = append(all, p.Data...)
		}
		outs = append(outs, all)
	}
	for i := 1; i < len(outs); i++ {
		if !bytes.Equal(outs[0], outs[i]) {
			t.Fatalf("threads differ: %d vs %d bytes", len(outs[0]), len(outs[i]))
		}
	}
}

func TestSB128(t *testing.T) {
	for _, bd := range []int{8, 10} {
		for _, th := range []int{1, 4} {
			for _, sp := range []int{2, 6, 9} {
				cfg := Config{Speed: sp, QIndex: 120, Threads: th, GopSize: 4, KeyInt: 8, AQMode: 3, DeltaLF: 2,
					ToolConfig: ToolConfig{SB128: true}}
				runTools(t, cfg, noisyClip(5, 280, 200, bd, 1))
			}
		}
	}
}

func TestDualFilter(t *testing.T) {
	speedTweak = func(s *speedCfg) { s.dualFilterSearch = true }
	defer func() { speedTweak = nil }()
	for _, bd := range []int{8, 10} {
		for _, th := range []int{1, 4} {
			for _, sp := range []int{3, 6} {
				cfg := Config{Speed: sp, QIndex: 120, Threads: th, GopSize: 4, KeyInt: 8}
				runTools(t, cfg, noisyClip(6, 160, 96, bd, 1))
			}
		}
	}
}

func TestTxModeLargestReducedSet(t *testing.T) {
	speedTweak = func(s *speedCfg) { s.txModeLargest, s.reducedTxSet = true, true }
	defer func() { speedTweak = nil }()
	for _, sp := range []int{1, 6, 9} {
		cfg := Config{Speed: sp, QIndex: 120, Threads: 2, GopSize: 4, KeyInt: 8}
		runTools(t, cfg, noisyClip(6, 160, 96, 8, 1))
	}
}

func TestFwdKFIntraOnly(t *testing.T) {
	for _, th := range []int{1, 4} {
		for _, tc := range []ToolConfig{{FwdKF: true}, {IntraOnlyInterval: 3}, {FwdKF: true, IntraOnlyInterval: 5}} {
			for _, gop := range []int{4, 8} {
				f0, i0 := fwdKFShown.Load(), intraOnlyCoded.Load()
				cfg := Config{Speed: 8, QIndex: 140, Threads: th, GopSize: gop, KeyInt: 7, ToolConfig: tc}
				runTools(t, cfg, noisyClip(17, 160, 96, 8, 1))
				if tc.FwdKF && fwdKFShown.Load() == f0 || tc.IntraOnlyInterval > 0 && intraOnlyCoded.Load() == i0 {
					t.Fatalf("%+v gop %d: tool not exercised", tc, gop)
				}
			}
			cfg := Config{Speed: 8, QIndex: 140, Threads: th, GopSize: 1, KeyInt: 7, ToolConfig: tc}
			runTools(t, cfg, noisyClip(10, 160, 96, 10, 1))
		}
	}
}

func TestForceIntegerMV(t *testing.T) {
	withScreenMode(1, func() {
		for _, bd := range []int{8, 10} {
			for _, th := range []int{1, 4} {
				var pics []*testPic
				for i := 0; i < 6; i++ {
					pics = append(pics, screenPicture(160, 96, bd, 1, 1, 5, 3*i))
				}
				cfg := Config{Speed: 6, QIndex: 120, Threads: th, GopSize: 4, KeyInt: 8,
					ToolConfig: ToolConfig{IntegerMV: 1}}
				runTools(t, cfg, pics)
			}
		}
	})
}

func TestNoOrderHint(t *testing.T) {
	for _, th := range []int{1, 4} {
		for _, gop := range []int{1, 4} {
			for _, sp := range []int{3, 8} {
				cfg := Config{Speed: sp, QIndex: 120, Threads: th, GopSize: gop, KeyInt: 9,
					ToolConfig: ToolConfig{NoOrderHint: true}}
				runTools(t, cfg, noisyClip(10, 160, 96, 8, 1))
			}
		}
	}
	cfg := Config{Speed: 8, QIndex: 120, Threads: 2, GopSize: 1, ToolConfig: ToolConfig{NoOrderHint: true, ErrorResilient: true, SwitchFrameInterval: 3}}
	runTools(t, cfg, noisyClip(8, 160, 96, 10, 1))
}

func TestFwdKFFrameIDs(t *testing.T) {
	for _, gop := range []int{4, 8} {
		cfg := Config{Speed: 8, QIndex: 130, Threads: 2, GopSize: gop, KeyInt: 6, FrameIDs: true,
			ToolConfig: ToolConfig{FwdKF: true, IntraOnlyInterval: 4, TimingInfo: true, DecoderModel: true}}
		runTools(t, cfg, noisyClip(13, 160, 96, 8, 1))
	}
}
