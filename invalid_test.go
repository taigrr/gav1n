package gav1n_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/taigrr/gav1n"
	"github.com/taigrr/gav1n/ivf"
)

// TestRejectInvalidStreams checks streams that libaom and dav1d reject
// (testdata/invalid) are reported as ErrInvalidBitstream.
//
// dec_lenient.ivf: tile data with garbage after the last symbol (the
// trailing bit / zero padding requirement of exit_symbol, spec 8.2.4).
func TestRejectInvalidStreams(t *testing.T) {
	paths, _ := filepath.Glob("testdata/invalid/*.ivf")
	if len(paths) == 0 {
		t.Skip("no invalid streams")
	}
	for _, p := range paths {
		for _, threads := range []int{1, 4} {
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			r, err := ivf.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			frames, _ := r.ReadAll()
			f.Close()
			d, _ := gav1n.NewDecoder(gav1n.DecoderOptions{Threads: threads})
			var got error
			for _, fr := range frames {
				if err := d.Decode(fr.Data); err != nil {
					got = err
					break
				}
				for {
					fo, err := d.NextFrame()
					if err != nil {
						if !errors.Is(err, gav1n.ErrNeedMoreData) {
							got = err
						}
						break
					}
					fo.Release()
				}
				if got != nil {
					break
				}
			}
			if got == nil {
				if err := d.Flush(); err != nil {
					got = err
				}
				for {
					fo, err := d.NextFrame()
					if err != nil {
						if !errors.Is(err, gav1n.ErrNeedMoreData) && got == nil {
							got = err
						}
						break
					}
					fo.Release()
				}
			}
			d.Close()
			if !errors.Is(got, gav1n.ErrInvalidBitstream) {
				t.Errorf("%s threads %d: got %v, want ErrInvalidBitstream", filepath.Base(p), threads, got)
			}
		}
	}
}
