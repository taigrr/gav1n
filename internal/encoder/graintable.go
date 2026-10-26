package encoder

import (
	"bufio"
	"fmt"
	"os"
	"strconv"

	"github.com/taigrr/gav1n/internal/dsp/fg"
)

// grainEntry is one entry of a libaom film grain table; times are in
// 1/10000000 s units.
type grainEntry struct {
	start, end int64
	apply      bool
	p          fg.Params
}

// loadGrainTable parses a libaom "filmgrn1" film grain table.
func loadGrainTable(path string) ([]grainEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Split(bufio.ScanWords)
	next := func() (string, error) {
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return "", err
			}
			return "", fmt.Errorf("unexpected end of table")
		}
		return sc.Text(), nil
	}
	num := func() (int64, error) {
		t, err := next()
		if err != nil {
			return 0, err
		}
		return strconv.ParseInt(t, 10, 64)
	}
	ints := func(n int) ([]int, error) {
		out := make([]int, n)
		for i := range out {
			v, err := num()
			if err != nil {
				return nil, err
			}
			out[i] = int(v)
		}
		return out, nil
	}
	expect := func(tok string) error {
		t, err := next()
		if err != nil {
			return err
		}
		if t != tok {
			return fmt.Errorf("expected %q, got %q", tok, t)
		}
		return nil
	}
	if err := expect("filmgrn1"); err != nil {
		return nil, err
	}
	var out []grainEntry
	var prev fg.Params
	for sc.Scan() {
		if sc.Text() != "E" {
			return nil, fmt.Errorf("expected entry, got %q", sc.Text())
		}
		h, err := ints(5)
		if err != nil {
			return nil, err
		}
		e := grainEntry{start: int64(h[0]), end: int64(h[1]), apply: h[2] != 0, p: prev}
		if h[4] != 0 {
			if err := expect("p"); err != nil {
				return nil, err
			}
			pv, err := ints(12)
			if err != nil {
				return nil, err
			}
			p := &e.p
			*p = fg.Params{}
			if pv[0] < 0 || pv[0] > 3 || pv[1] < 6 || pv[1] > 9 || pv[2] < 0 || pv[2] > 3 || pv[3] < 8 || pv[3] > 11 {
				return nil, fmt.Errorf("invalid grain parameters %v", pv)
			}
			p.ArCoeffLag, p.ArCoeffShiftMinus6, p.GrainScaleShift, p.GrainScalingMinus8 = pv[0], pv[1]-6, pv[2], pv[3]-8
			p.ChromaScalingFromLuma, p.OverlapFlag = pv[4] != 0, pv[5] != 0
			p.CbMult, p.CbLumaMult, p.CbOffset = pv[6]&255, pv[7]&255, pv[8]&511
			p.CrMult, p.CrLumaMult, p.CrOffset = pv[9]&255, pv[10]&255, pv[11]&511
			points := func(tag string, maxN int, vals, scal []uint8) (int, error) {
				if err := expect(tag); err != nil {
					return 0, err
				}
				n, err := num()
				if err != nil {
					return 0, err
				}
				if n < 0 || int(n) > maxN {
					return 0, fmt.Errorf("%s: %d points", tag, n)
				}
				v, err := ints(2 * int(n))
				if err != nil {
					return 0, err
				}
				for i := 0; i < int(n); i++ {
					vals[i], scal[i] = uint8(v[2*i]), uint8(v[2*i+1])
				}
				return int(n), nil
			}
			if p.NumYPoints, err = points("sY", 14, p.PointYValue[:], p.PointYScaling[:]); err != nil {
				return nil, err
			}
			if p.NumCbPoints, err = points("sCb", 10, p.PointCbValue[:], p.PointCbScaling[:]); err != nil {
				return nil, err
			}
			if p.NumCrPoints, err = points("sCr", 10, p.PointCrValue[:], p.PointCrScaling[:]); err != nil {
				return nil, err
			}
			n := 2 * p.ArCoeffLag * (p.ArCoeffLag + 1)
			coeffs := func(tag string, n int, dst []uint8) error {
				if err := expect(tag); err != nil {
					return err
				}
				v, err := ints(n)
				if err != nil {
					return err
				}
				for i, c := range v {
					dst[i] = uint8(min(max(c, -128), 127) + 128)
				}
				return nil
			}
			if err := coeffs("cY", n, p.ArCoeffsYPlus128[:]); err != nil {
				return nil, err
			}
			if err := coeffs("cCb", n+1, p.ArCoeffsCbPlus128[:]); err != nil {
				return nil, err
			}
			if err := coeffs("cCr", n+1, p.ArCoeffsCrPlus128[:]); err != nil {
				return nil, err
			}
		}
		e.p.GrainSeed = uint16(h[3])
		prev = e.p
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// lookup returns the table parameters at time t (nil: no grain).
func (g *grainState) lookup(t int64) *fg.Params {
	for i := range g.table {
		e := &g.table[i]
		if t >= e.start && t < e.end {
			if !e.apply {
				return nil
			}
			p := e.p
			return &p
		}
	}
	return nil
}
