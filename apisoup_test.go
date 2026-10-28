package gav1n_test

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/taigrr/gav1n"
)

// apiCase is one random public-API configuration.
type apiCase struct {
	o        gav1n.EncoderOptions
	n        int
	meta     map[int]bool // frames carrying per-frame metadata
	resized  bool
	spatial  int // spatial layers
	temporal int // temporal layers
}

func randomAPICase(r *rand.Rand) *apiCase {
	c := &apiCase{meta: map[int]bool{}, spatial: 1, temporal: 1}
	o := &c.o
	pick := func(p float64) bool { return r.Float64() < p }
	o.Width, o.Height = 16+r.IntN(120), 16+r.IntN(90)
	o.BitDepth = []int{8, 8, 10, 12}[r.IntN(4)]
	o.Format = []gav1n.ChromaFormat{gav1n.Chroma420, gav1n.Chroma420, gav1n.Chroma422, gav1n.Chroma444, gav1n.Chroma400}[r.IntN(5)]
	o.Speed = 6 + r.IntN(5)
	o.Quality = 10 + r.IntN(50)
	o.Lossless = pick(0.05)
	o.GopSize = []int{0, 1, 4, 8}[r.IntN(4)]
	o.LowDelay = pick(0.2)
	o.KeyframeInterval = []int{0, 3, 6}[r.IntN(3)]
	o.Threads = 1 + r.IntN(4)
	c.n = 2 + r.IntN(7)
	if pick(0.15) {
		o.RateControl = []gav1n.RateControl{gav1n.RateCBR, gav1n.RateVBR}[r.IntN(2)]
		o.BitrateKbps = 100 + r.IntN(400)
	}
	o.AnnexB = pick(0.25)
	o.ErrorResilient = pick(0.1)
	o.FrameIDs = pick(0.2)
	o.Superblock128 = pick(0.15)
	o.ForwardKeyframes = pick(0.15)
	o.TimingInfo = pick(0.2)
	o.DecoderModel = o.TimingInfo && pick(0.5)
	o.FilmGrain = pick(0.1)
	if pick(0.15) {
		o.TileColsLog2, o.TileRowsLog2 = r.IntN(2), r.IntN(2)
	}
	if pick(0.1) {
		o.TileGroups = 2
	}
	if pick(0.15) {
		o.SuperresMode, o.SuperresDenom = gav1n.SuperresFixed, 9+r.IntN(8)
	}
	if pick(0.15) {
		o.ResizeMode, o.ResizeDenom, o.ResizeKFDenom = gav1n.ResizeFixed, 9+r.IntN(8), 8
		c.resized = true
	}
	if pick(0.2) {
		o.ScalabilityMode = gav1n.ScalabilityMode(1 + r.IntN(5))
		c.spatial = map[gav1n.ScalabilityMode]int{gav1n.ScalabilityL2T1: 2, gav1n.ScalabilityL2T2: 2, gav1n.ScalabilityL3T3: 3}[o.ScalabilityMode]
		c.temporal = map[gav1n.ScalabilityMode]int{gav1n.ScalabilityL1T2: 2, gav1n.ScalabilityL1T3: 3, gav1n.ScalabilityL2T2: 2, gav1n.ScalabilityL3T3: 3}[o.ScalabilityMode]
		c.spatial, c.temporal = max(c.spatial, 1), max(c.temporal, 1)
	}
	if pick(0.3) {
		o.Metadata = []gav1n.Metadata{{Type: gav1n.MetadataHDRCLL, CLL: gav1n.ContentLightLevel{MaxCLL: uint16(100 + r.IntN(900)), MaxFALL: 50}}}
	}
	for i := 0; i < c.n; i++ {
		if pick(0.3) {
			c.meta[i] = true
		}
	}
	if pick(0.04) {
		o.StillPicture = true
		c.n = 1
	}
	return c
}

func (c *apiCase) String() string { return fmt.Sprintf("n=%d %+v", c.n, c.o) }

func t35(i int) gav1n.Metadata {
	return gav1n.Metadata{Type: gav1n.MetadataITUTT35, T35: gav1n.ITUTT35{CountryCode: 0xb5, Payload: []byte{byte(i), 0x42, byte(i * 7)}}}
}

func runAPICase(t *testing.T, c *apiCase) {
	t.Helper()
	enc, err := gav1n.NewEncoder(c.o)
	if errors.Is(err, gav1n.ErrUnsupported) || errors.Is(err, gav1n.ErrInvalidOption) {
		t.Skipf("unsupported: %v", err)
	}
	if err != nil {
		t.Fatalf("NewEncoder: %v\n%s", err, c)
	}
	bd := max(c.o.BitDepth, 8)
	var pks []gav1n.Packet
	pts := map[int64]int{}
	for i := 0; i < c.n; i++ {
		f := synthFrame(c.o.Width, c.o.Height, bd, c.o.Format, i)
		f.PTS = int64(100 + 3*i)
		pts[f.PTS] = i
		if c.meta[i] {
			f.Metadata = []gav1n.Metadata{t35(i)}
		}
		p, err := enc.Encode(f)
		if err != nil {
			t.Fatalf("Encode %d: %v\n%s", i, err, c)
		}
		pks = append(pks, p...)
	}
	p, err := enc.Flush()
	if err != nil {
		t.Fatalf("Flush: %v\n%s", err, c)
	}
	pks = append(pks, p...)
	enc.Close()
	if len(pks) != c.n {
		t.Fatalf("%d packets for %d frames\n%s", len(pks), c.n, c)
	}
	for i, pk := range pks {
		if pk.PTS != int64(100+3*i) {
			t.Fatalf("packet %d PTS %d\n%s", i, pk.PTS, c)
		}
		if i == 0 && !pk.Keyframe {
			t.Fatalf("first packet not a keyframe\n%s", c)
		}
	}
	// decode every operating point (op 0 = everything)
	ops := 1
	if c.spatial*c.temporal > 1 {
		ops = c.spatial * c.temporal
	}
	for op := 0; op < ops; op++ {
		d, err := gav1n.NewDecoder(gav1n.DecoderOptions{OperatingPoint: op, Threads: 1 + op%3})
		if err != nil {
			t.Fatal(err)
		}
		var frames []*gav1n.Frame
		for _, pk := range pks {
			if err := d.DecodePTS(pk.Data, pk.PTS); err != nil {
				t.Fatalf("op %d decode: %v\n%s", op, err, c)
			}
			for {
				f, err := d.NextFrame()
				if errors.Is(err, gav1n.ErrNeedMoreData) {
					break
				}
				if err != nil {
					t.Fatalf("op %d NextFrame: %v\n%s", op, err, c)
				}
				frames = append(frames, f)
			}
		}
		if err := d.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}
		for {
			f, err := d.NextFrame()
			if err != nil {
				break
			}
			frames = append(frames, f)
		}
		if op == 0 && len(frames) != c.n {
			t.Fatalf("op 0: %d frames for %d packets\n%s", len(frames), c.n, c)
		}
		if len(frames) == 0 || len(frames) > c.n {
			t.Fatalf("op %d: %d frames\n%s", op, len(frames), c)
		}
		last := int64(-1)
		for _, f := range frames {
			i, ok := pts[f.PTS]
			if !ok || f.PTS <= last {
				t.Fatalf("op %d: frame PTS %d (prev %d)\n%s", op, f.PTS, last, c)
			}
			last = f.PTS
			if f.BitDepth != bd || f.Format != c.o.Format {
				t.Fatalf("op %d frame %d: bit depth %d format %v\n%s", op, i, f.BitDepth, f.Format, c)
			}
			if op == 0 && !c.resized && (f.Width != c.o.Width || f.Height != c.o.Height) {
				t.Fatalf("frame %d: %dx%d, want %dx%d\n%s", i, f.Width, f.Height, c.o.Width, c.o.Height, c)
			}
			if f.Width > c.o.Width || f.Height > c.o.Height || f.Width <= 0 || f.Height <= 0 {
				t.Fatalf("op %d frame %d: size %dx%d\n%s", op, i, f.Width, f.Height, c)
			}
			for p := 0; p < f.NumPlanes(); p++ {
				pl := f.Planes[p]
				if pl.Width <= 0 || pl.Height <= 0 || pl.Stride < pl.Width {
					t.Fatalf("plane %d: %+v", p, pl)
				}
			}
			if op == 0 {
				var gotT35 bool
				for _, m := range f.Metadata {
					if m.Type == gav1n.MetadataITUTT35 {
						if !bytes.Equal(m.T35.Payload, t35(i).T35.Payload) {
							t.Fatalf("frame %d: T35 payload %v\n%s", i, m.T35.Payload, c)
						}
						gotT35 = true
					}
				}
				if gotT35 != c.meta[i] {
					t.Fatalf("frame %d: T35 metadata present %v, want %v\n%s", i, gotT35, c.meta[i], c)
				}
			}
			f.Release()
		}
		d.Close()
	}
}

// TestAPISoup runs random EncoderOptions through the public encoder and
// decoder (low overhead and Annex B, every operating point), checking the
// frame fields end to end. GAV1N_APISOUP=n / GAV1N_APISOUP_SEED select the
// cases (default 16, 6 with -short).
func TestAPISoup(t *testing.T) {
	n := 16
	if testing.Short() {
		n = 6
	}
	if v, err := strconv.Atoi(os.Getenv("GAV1N_APISOUP")); err == nil {
		n = v
	}
	seed0 := uint64(1)
	if v, err := strconv.ParseUint(os.Getenv("GAV1N_APISOUP_SEED"), 10, 64); err == nil {
		seed0 = v
	}
	for i := 0; i < n; i++ {
		seed := seed0 + uint64(i)
		c := randomAPICase(rand.New(rand.NewPCG(seed, 0xa91)))
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { runAPICase(t, c) })
	}
}
