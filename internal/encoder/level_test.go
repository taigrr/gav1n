package encoder

import (
	"testing"

	"github.com/taigrr/gav1n/internal/decoder"
)

func TestPickLevel(t *testing.T) {
	for _, c := range []struct {
		w, h       int
		fps        float64
		cols, rows int
		kbps       int
		lossless   bool
		idx, tier  int
	}{
		{352, 288, 30, 1, 1, 0, false, 0, 0},
		{640, 360, 30, 1, 1, 0, false, 1, 0},
		{1280, 720, 30, 1, 1, 0, false, 5, 0},
		{1920, 1080, 30, 1, 1, 0, false, 8, 0},
		{1920, 1080, 60, 1, 1, 0, false, 9, 0},
		{1920, 1080, 30, 1, 1, 25000, false, 8, 1},
		{1920, 1080, 30, 1, 1, 40000, false, 9, 1},
		{1920, 1080, 30, 8, 8, 0, false, 12, 0},
		{3840, 2160, 30, 1, 1, 0, false, 12, 0},
		{3840, 2160, 60, 1, 1, 0, false, 13, 0},
		{7680, 4320, 120, 1, 1, 0, false, 18, 0},
		{16384, 16384, 30, 1, 1, 0, false, 31, 0},
		{352, 288, 30, 1, 1, 0, true, 31, 0},
		{352, 288, 30, 16, 1, 0, false, 16, 0},
		{352, 288, 30, 8, 1, 0, false, 8, 0},
	} {
		idx, tier := pickLevel(c.w, c.h, c.fps, c.cols, c.rows, c.kbps, c.lossless)
		if idx != c.idx || tier != c.tier {
			t.Errorf("%dx%d@%v tiles %dx%d %d kbps: level %d tier %d, want %d %d", c.w, c.h, c.fps, c.cols, c.rows, c.kbps, idx, tier, c.idx, c.tier)
		}
	}
}

func TestTimingDecoderModel(t *testing.T) {
	const w, h, n = 96, 64, 9
	for _, c := range []struct {
		gop          int
		timing, dm   bool
		delay        bool
		fpsN, fpsD   int
		level        int
		wantLevel    int
		wantDelayIdx int
		scal         int
	}{
		{1, true, false, false, 30000, 1001, 0, 0, 0, 0},
		{4, true, true, true, 25, 1, 0, 0, 4, 0},
		{1, false, false, true, 0, 0, 0, 0, 1, 0},
		{16, false, true, false, 60, 1, 13, 12, 0, 0},
		{1, true, true, true, 30, 1, 0, 0, 1, ScalabilityL1T3},
	} {
		cfg := Config{Width: w, Height: h, BitDepth: 8, SubX: 1, SubY: 1, Speed: 9, QIndex: 120, Threads: 1, GopSize: c.gop,
			FPSNum: c.fpsN, FPSDen: c.fpsD, KeepRecon: true}
		cfg.Scalability = c.scal
		cfg.TimingInfo, cfg.DecoderModel, cfg.DisplayDelay, cfg.Level = c.timing, c.dm, c.delay, c.level
		enc, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var tus [][]byte
		for i := 0; i < n; i++ {
			pk, err := enc.Encode(rcTestPicture(w, h, i), int64(i))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range pk {
				tus = append(tus, p.Data)
			}
		}
		pk, _ := enc.Flush()
		for _, p := range pk {
			tus = append(tus, p.Data)
		}
		d := decoder.New(decoder.Options{})
		var outs []decoder.Output
		for _, tu := range tus {
			if err := d.Decode(tu); err != nil {
				t.Fatal(err)
			}
			outs = append(outs, d.Outputs()...)
		}
		d.Drain()
		outs = append(outs, d.Outputs()...)
		if len(outs) != n {
			t.Fatalf("%d outputs", len(outs))
		}
		rec := enc.ReconFrames()
		for i, o := range outs {
			for p := 0; p < 3; p++ {
				pw, ph := w, h
				if p > 0 {
					pw, ph = w/2, h/2
				}
				comparePlane(t, "frame", rec[i][p], pw, ph, o.Frame, p)
			}
		}
		s := outs[0].Seq
		if c.scal != 0 && len(s.OperatingPoints) != 3 {
			t.Fatalf("%d operating points", len(s.OperatingPoints))
		}
		for _, op := range s.OperatingPoints[1:] {
			if op.DecoderModelPresent != c.dm || op.InitialDisplayDelayPres != c.delay || op.SeqLevelIdx != c.wantLevel {
				t.Errorf("%+v: op %+v", c, op)
			}
		}
		op := s.OperatingPoints[0]
		if s.TimingInfoPresent != (c.timing || c.dm) || s.DecoderModelInfoPresent != c.dm || s.InitialDisplayDelayPresent != c.delay {
			t.Errorf("%+v: timing %v model %v delay %v", c, s.TimingInfoPresent, s.DecoderModelInfoPresent, s.InitialDisplayDelayPresent)
		}
		if s.TimingInfoPresent {
			fn, fd := c.fpsN, c.fpsD
			if fn == 0 {
				fn, fd = 30, 1
			}
			if int(s.TimeScale)*fd != fn*int(s.NumUnitsInDisplayTick) || !s.EqualPictureInterval {
				t.Errorf("%+v: time scale %d / %d", c, s.TimeScale, s.NumUnitsInDisplayTick)
			}
		}
		if op.SeqLevelIdx != c.wantLevel {
			t.Errorf("%+v: level %d, want %d", c, op.SeqLevelIdx, c.wantLevel)
		}
		if c.dm && (!op.DecoderModelPresent || op.DecoderBufferDelay != decBufferDelay) {
			t.Errorf("%+v: decoder model op %+v", c, op)
		}
		if c.delay && (!op.InitialDisplayDelayPres || op.InitialDisplayDelay != c.wantDelayIdx) {
			t.Errorf("%+v: initial display delay %+v", c, op)
		}
	}
}

func TestLevelExplicitTiles(t *testing.T) {
	for _, c := range []struct {
		ws   []int
		want int
	}{{nil, 5}, {[]int{4, 3}, 5}, {[]int{3}, 8}, {[]int{2}, 16}, {[]int{1}, 31}} {
		enc, err := New(Config{Width: 1280, Height: 720, BitDepth: 8, SubX: 1, SubY: 1, Speed: 9, QIndex: 100, Threads: 1, TileWidthsSB: c.ws})
		if err != nil {
			t.Fatal(err)
		}
		if enc.seq.levelIdx != c.want {
			t.Errorf("widths %v: level %d, want %d", c.ws, enc.seq.levelIdx, c.want)
		}
	}
}
