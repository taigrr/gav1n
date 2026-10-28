package encoder

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

// soupCase is one random "tool soup" configuration.
type soupCase struct {
	cfg    Config
	n      int
	screen bool
	motion int
}

func (c *soupCase) String() string {
	return fmt.Sprintf("n=%d screen=%v cfg=%+v", c.n, c.screen, c.cfg)
}

// randomSoup draws a random combination of encoder features.
func randomSoup(r *rand.Rand, long bool) *soupCase {
	c := &soupCase{}
	cfg := &c.cfg
	pick := func(p float64) bool { return r.Float64() < p }
	cfg.BitDepth = []int{8, 8, 10, 12}[r.IntN(4)]
	switch r.IntN(5) {
	case 0:
		cfg.SubX, cfg.SubY = 0, 0
	case 1:
		cfg.SubX, cfg.SubY = 1, 0
	case 2:
		cfg.Mono, cfg.SubX, cfg.SubY = true, 1, 1
	default:
		cfg.SubX, cfg.SubY = 1, 1
	}
	cfg.Width, cfg.Height = 24+r.IntN(180), 16+r.IntN(130)
	cfg.Speed = 3 + r.IntN(8)
	c.n = 2 + r.IntN(6)
	if long {
		cfg.Speed = 1 + r.IntN(10)
		c.n = 3 + r.IntN(14)
	}
	cfg.QIndex = 20 + r.IntN(230)
	if pick(0.05) {
		cfg.QIndex = 0
	}
	cfg.GopSize = []int{1, 2, 4, 8, 16}[r.IntN(5)]
	cfg.KeyInt = []int{0, 3, 5, 9}[r.IntN(4)]
	c.screen = pick(0.25)
	c.motion = r.IntN(4)
	if pick(0.3) {
		cfg.TileColsLog2, cfg.TileRowsLog2 = r.IntN(3), r.IntN(3)
	}
	if pick(0.15) {
		cfg.TileWidthsSB = []int{1 + r.IntN(2), 1 + r.IntN(3)}
		if pick(0.5) {
			cfg.TileHeightsSB = []int{1 + r.IntN(2)}
		}
	}
	if pick(0.2) {
		cfg.TileGroups = 2 + r.IntN(3)
	}
	cfg.FrameIDs = pick(0.2)
	cfg.AQMode = []int{0, 0, 0, 1, 2, 3, 4}[r.IntN(7)]
	if cfg.AQMode != 0 && pick(0.5) {
		cfg.DeltaLF = r.IntN(3)
	}
	cfg.QM = pick(0.2)
	if pick(0.15) {
		cfg.Tune = TuneSSIM
	}
	if pick(0.15) {
		cfg.RateControl = []int{RCVBR, RCCBR, RCCRF}[r.IntN(3)]
		cfg.BitrateKbps = 50 + r.IntN(400)
	}
	t := &cfg.ToolConfig
	t.SB128 = pick(0.2)
	if pick(0.15) {
		t.SuperresMode, t.SuperresDenom, t.SuperresQThresh = 1+r.IntN(2), 9+r.IntN(8), 60+r.IntN(150)
	}
	if pick(0.15) {
		t.ResizeMode = 1 + r.IntN(3)
		t.ResizeDenom, t.ResizeKFDenom = 8+r.IntN(9), 8+r.IntN(9)
	}
	t.FwdKF = pick(0.15)
	if pick(0.15) {
		t.IntraOnlyInterval = 2 + r.IntN(4)
	}
	t.ErrorResilient = pick(0.1)
	if pick(0.1) {
		t.SwitchFrameInterval = 2 + r.IntN(3)
	}
	t.ShortRefs = pick(0.15)
	t.NoOrderHint = pick(0.1)
	if c.screen && pick(0.5) {
		t.IntegerMV = 1
	}
	t.NoIntraBC = pick(0.1)
	if pick(0.15) {
		t.FilmGrain = true
		if pick(0.5) {
			t.DenoiseLevel = 10 + r.IntN(30)
		}
	}
	if pick(0.15) {
		t.Scalability = 1 + r.IntN(5)
	}
	t.TimingInfo = pick(0.2)
	t.DecoderModel = t.TimingInfo && pick(0.5)
	t.DisplayDelay = pick(0.15)
	if pick(0.04) {
		t.StillPicture = true
		t.ReducedStillHeader = pick(0.5)
		c.n = 1
	}
	return c
}

func (c *soupCase) pictures(seed uint64) []*testPic {
	cfg := &c.cfg
	var base *testPic
	if c.screen && !cfg.Mono {
		base = screenPicture(cfg.Width, cfg.Height, cfg.BitDepth, cfg.SubX, cfg.SubY, seed, 0)
	} else {
		base = synthPicture(cfg.Width, cfg.Height, cfg.BitDepth, cfg.SubX, cfg.SubY, cfg.Mono, seed)
	}
	pics := make([]*testPic, c.n)
	for i := range pics {
		pics[i] = shiftedPicture(base, i*c.motion, i*(c.motion/2))
	}
	return pics
}

// encodeSoup encodes the case at the given thread count.
func encodeSoup(c *soupCase, pics []*testPic, threads int) ([][]byte, *Encoder, error) {
	cfg := c.cfg
	cfg.Threads = threads
	cfg.KeepRecon = true
	enc, err := New(cfg)
	if err != nil {
		return nil, nil, err
	}
	var tus [][]byte
	for i, tp := range pics {
		pk, err := enc.Encode(&tp.pic, int64(i))
		if err != nil {
			return nil, nil, fmt.Errorf("encode frame %d: %w", i, err)
		}
		for _, p := range pk {
			tus = append(tus, p.Data)
		}
	}
	pk, err := enc.Flush()
	if err != nil {
		return nil, nil, fmt.Errorf("flush: %w", err)
	}
	for _, p := range pk {
		tus = append(tus, p.Data)
	}
	return tus, enc, nil
}

func runSoup(t *testing.T, c *soupCase, seed uint64) {
	t.Helper()
	pics := c.pictures(seed)
	tus1, enc, err := encodeSoup(c, pics, 1)
	if errors.Is(err, ErrConfig) {
		t.Skipf("unsupported combination: %v", err)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, c)
	}
	tus4, _, err := encodeSoup(c, pics, 4)
	if err != nil {
		t.Fatalf("threads 4: %v\n%s", err, c)
	}
	if !bytes.Equal(bytes.Join(tus1, nil), bytes.Join(tus4, nil)) {
		t.Fatalf("threads 1 and 4 differ\n%s", c)
	}
	if p := os.Getenv("GAV1N_SOUP_DUMP"); p != "" {
		writeIVF(t, p, c.cfg.Width, c.cfg.Height, tus1)
	}
	recon := enc.ReconFrames()
	d := decoder.New(decoder.Options{AllLayers: true})
	var outs []*decoder.Frame
	for i, tu := range tus1 {
		if err := d.Decode(tu); err != nil {
			t.Fatalf("decode tu %d: %v\n%s", i, err, c)
		}
		for _, o := range d.Outputs() {
			outs = append(outs, o.Frame)
		}
	}
	if err := d.Drain(); err != nil {
		t.Fatalf("drain: %v\n%s", err, c)
	}
	for _, o := range d.Outputs() {
		outs = append(outs, o.Frame)
	}
	if len(outs) != len(recon) {
		t.Fatalf("%d decoded frames, %d recon frames\n%s", len(outs), len(recon), c)
	}
	planes := 3
	if c.cfg.Mono {
		planes = 1
	}
	var raw bytes.Buffer
	for i, f := range outs {
		for p := 0; p < planes; p++ {
			pw, ph := f.Width, f.Height
			if p > 0 {
				pw, ph = (pw+c.cfg.SubX)>>uint(c.cfg.SubX), (ph+c.cfg.SubY)>>uint(c.cfg.SubY)
			}
			if len(recon[i][p]) != pw*ph {
				t.Fatalf("frame %d plane %d: recon %d samples, decoded %dx%d\n%s", i, p, len(recon[i][p]), f.Width, f.Height, c)
			}
			for y := 0; y < ph; y++ {
				for x := 0; x < pw; x++ {
					var v uint16
					if f.BitDepth == 8 {
						v = uint16(f.Pix8[p][y*f.Stride[p]+x])
					} else {
						v = f.Pix16[p][y*f.Stride[p]+x]
					}
					if v != recon[i][p][y*pw+x] {
						if os.Getenv("GAV1N_SOUP_ALL") != "" {
							t.Errorf("frame %d plane %d mismatch at (%d,%d): dec %d enc %d", i, p, x, y, v, recon[i][p][y*pw+x])
							y, x = ph, pw
							break
						}
						t.Fatalf("frame %d plane %d mismatch at (%d,%d): dec %d enc %d\n%s", i, p, x, y, v, recon[i][p][y*pw+x], c)
					}
					if f.BitDepth == 8 {
						raw.WriteByte(byte(v))
					} else {
						raw.WriteByte(byte(v))
						raw.WriteByte(byte(v >> 8))
					}
				}
			}
		}
	}
	aom, err := exec.LookPath("aomdec")
	if err != nil || c.cfg.Scalability != 0 {
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "soup.ivf")
	writeIVF(t, path, c.cfg.Width, c.cfg.Height, tus1)
	yuv := filepath.Join(dir, "aom.yuv")
	if out, err := exec.Command(aom, "--rawvideo", "--skip-film-grain", "-o", yuv, path).CombinedOutput(); err != nil {
		t.Fatalf("aomdec: %v %s\n%s", err, out, c)
	}
	got, err := os.ReadFile(yuv)
	if err != nil {
		t.Fatal(err)
	}
	if !c.cfg.Mono && !bytes.Equal(got, raw.Bytes()) {
		t.Fatalf("aomdec output differs (%d vs %d bytes)\n%s", len(got), raw.Len(), c)
	}
}

// TestToolSoup encodes random combinations of encoder features and checks
// that the reconstruction equals our decoder's (and aomdec's when
// installed) and that threads 1 and 4 produce identical bitstreams.
// GAV1N_SOUP=n runs n cases (default 12, 4 with -short), GAV1N_SOUP_SEED
// selects the first seed, GAV1N_SOUP_LONG=1 uses longer and slower cases.
func TestToolSoup(t *testing.T) {
	n := 12
	if testing.Short() {
		n = 4
	}
	if v, err := strconv.Atoi(os.Getenv("GAV1N_SOUP")); err == nil {
		n = v
	}
	seed0 := uint64(1)
	if v, err := strconv.ParseUint(os.Getenv("GAV1N_SOUP_SEED"), 10, 64); err == nil {
		seed0 = v
	}
	long := os.Getenv("GAV1N_SOUP_LONG") != ""
	for i := 0; i < n; i++ {
		seed := seed0 + uint64(i)
		c := randomSoup(rand.New(rand.NewPCG(seed, 0x50)), long)
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { runSoup(t, c, seed) })
	}
}

// TestRCRecodeTwice is a tool soup find: a referenced superres altref
// recoded twice by rate control left the DPB pointing at the first recode.
func TestRCRecodeTwice(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	c := soupCase{n: 8, motion: 2, cfg: Config{Width: 79, Height: 79, BitDepth: 8, SubX: 1, SubY: 1, Mono: true, Speed: 3, QIndex: 230, KeyInt: 9, GopSize: 4,
		RateControl: RCCBR, BitrateKbps: 100, ToolConfig: ToolConfig{SuperresMode: 1, SuperresDenom: 11}}}
	runSoup(t, &c, 5001)
}
