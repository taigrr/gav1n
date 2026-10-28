package encoder

import (
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
)

func TestSoupBisect(t *testing.T) {
	seed, err := strconv.ParseUint(os.Getenv("GAV1N_BISECT"), 10, 64)
	if err != nil {
		t.Skip()
	}
	base := randomSoup(rand.New(rand.NewPCG(seed, 0x50)), os.Getenv("GAV1N_SOUP_LONG") != "")
	muts := map[string]func(c *soupCase){
		"grain":   func(c *soupCase) { c.cfg.FilmGrain, c.cfg.DenoiseLevel = false, 0 },
		"denoise": func(c *soupCase) { c.cfg.DenoiseLevel = 0 },
		"rc":      func(c *soupCase) { c.cfg.RateControl, c.cfg.BitrateKbps = 0, 0 },
		"tiles": func(c *soupCase) {
			c.cfg.TileColsLog2, c.cfg.TileRowsLog2, c.cfg.TileGroups, c.cfg.TileWidthsSB, c.cfg.TileHeightsSB = 0, 0, 0, nil, nil
		},
		"tune":        func(c *soupCase) { c.cfg.Tune = 0 },
		"qm":          func(c *soupCase) { c.cfg.QM = false },
		"aq":          func(c *soupCase) { c.cfg.AQMode, c.cfg.DeltaLF = 0, 0 },
		"errres":      func(c *soupCase) { c.cfg.ErrorResilient = false },
		"svc":         func(c *soupCase) { c.cfg.Scalability = 0 },
		"timing":      func(c *soupCase) { c.cfg.TimingInfo, c.cfg.DecoderModel = false, false },
		"sb128":       func(c *soupCase) { c.cfg.SB128 = false },
		"intmv":       func(c *soupCase) { c.cfg.IntegerMV = 0 },
		"gop1":        func(c *soupCase) { c.cfg.GopSize = 1 },
		"lossy":       func(c *soupCase) { c.cfg.QIndex = 100 },
		"mono":        func(c *soupCase) { c.cfg.Mono = false },
		"superres":    func(c *soupCase) { c.cfg.SuperresMode = 0 },
		"screen":      func(c *soupCase) { c.screen = false },
		"intraonly":   func(c *soupCase) { c.cfg.IntraOnlyInterval = 0 },
		"rc+superres": func(c *soupCase) { c.cfg.SuperresMode, c.cfg.RateControl = 0, 0 },
		"one":         func(c *soupCase) { c.n = 1 },
		"resize":      func(c *soupCase) { c.cfg.ResizeMode = 0 },
		"tg":          func(c *soupCase) { c.cfg.TileGroups = 0 },
	}
	for name, m := range muts {
		c := *base
		m(&c)
		t.Run(name, func(t *testing.T) { runSoup(t, &c, seed) })
	}
}
